package integration_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"opsflow/internal/api/handler"
	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/release"
	"opsflow/internal/repository"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
	"opsflow/internal/worker"
)

// releaseIntegrationStore is a thread-safe in-memory store for workflows, runs,
// steps and release events, used to drive the full webhook-to-run pipeline.
type releaseIntegrationStore struct {
	store  *integrationStore
	events map[string]model.ReleaseEvent
	mutex  sync.Mutex
}

func (s *releaseIntegrationStore) Claim(ctx context.Context, event *model.ReleaseEvent) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.events[event.DedupKey]; exists {
		return repository.ErrDuplicateEvent
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	s.events[event.DedupKey] = *event
	return nil
}

func (s *releaseIntegrationStore) Update(ctx context.Context, event *model.ReleaseEvent) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, exists := s.events[event.DedupKey]; !exists {
		return repository.ErrNotFound
	}
	s.events[event.DedupKey] = *event
	return nil
}

func (s *releaseIntegrationStore) Delete(ctx context.Context, key string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.events, key)
	return nil
}

func (s *releaseIntegrationStore) GetByID(ctx context.Context, id string) (*model.Workflow, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if id == "wf-release" {
		return &model.Workflow{
			ID: "wf-release", Enabled: true,
			Steps: []model.Step{{ID: "check", Type: "mock.ok", Timeout: model.Duration(time.Second)}},
		}, nil
	}
	return nil, repository.ErrNotFound
}

// workerRunStore adapts integrationStore to worker.RunStore.
type workerRunStore struct{ state *integrationStore }

func (s workerRunStore) Create(ctx context.Context, run *model.WorkflowRun) error {
	return runStore{s.state}.Create(ctx, run)
}
func (s workerRunStore) Update(ctx context.Context, run *model.WorkflowRun) error {
	return runStore{s.state}.Update(ctx, run)
}
func (s workerRunStore) GetByID(ctx context.Context, id string) (*model.WorkflowRun, error) {
	run, ok := s.state.run(id)
	if !ok {
		return nil, repository.ErrNotFound
	}
	return &run, nil
}
func (s workerRunStore) ListByStatus(ctx context.Context, status model.Status) ([]model.WorkflowRun, error) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	var out []model.WorkflowRun
	for _, run := range s.state.runs {
		if run.Status == status {
			out = append(out, run)
		}
	}
	return out, nil
}

func signWebhook(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookTriggersWorkflowEndToEnd(t *testing.T) {
	state := newIntegrationStore()
	store := &releaseIntegrationStore{store: state, events: make(map[string]model.ReleaseEvent)}
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.ok"})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	wfExec, err := executor.NewWorkflowExecutor(stepExec, runStore{state}, stepStore{state})
	if err != nil {
		t.Fatalf("NewWorkflowExecutor: %v", err)
	}
	w, err := worker.New(worker.Config{}, workerRunStore{state}, wfExec)
	if err != nil {
		t.Fatalf("worker.New: %v", err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("worker.Start: %v", err)
	}
	defer w.Stop(context.Background())

	trigger, err := release.NewTrigger(release.Config{WorkflowID: "wf-release"}, store, w, store)
	if err != nil {
		t.Fatalf("NewTrigger: %v", err)
	}
	webhook := handler.NewJenkinsWebhookHandler(nil, "hook-secret").WithTrigger(trigger)

	body := []byte(`{
		"name": "deploy-app",
		"application": "orders",
		"environment": "prod",
		"build": {"number": 42, "status": "SUCCESS", "url": "http://jenkins/job/deploy-app/42/"}
	}`)
	post := func() map[string]any {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
		req.Header.Set(handler.JenkinsWebhookSignatureHeader, signWebhook(body, "hook-secret"))
		rec := httptest.NewRecorder()
		webhook.Handle(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("webhook status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return out
	}

	first := post()
	if first["triggered"] != true || first["duplicate"] != false {
		t.Fatalf("first webhook = %+v, want triggered", first)
	}
	runID, _ := first["run_id"].(string)
	if runID == "" {
		t.Fatal("first webhook did not return run_id")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		run, ok := state.run(runID)
		if ok && (run.Status == model.StatusSuccess || run.Status == model.StatusFailed) {
			if run.Status != model.StatusSuccess {
				t.Fatalf("run status = %q, want SUCCESS", run.Status)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	run, ok := state.run(runID)
	if !ok || run.Status != model.StatusSuccess {
		t.Fatalf("run = %+v (found=%v), want SUCCESS", run, ok)
	}
	if run.Input["application"] != "orders" || run.Input["environment"] != "prod" || run.Input["build_number"] != 42 {
		t.Errorf("run input = %+v", run.Input)
	}
	step, ok := state.step(runID + "/check")
	if !ok || step.Status != model.StatusSuccess {
		t.Errorf("step run = %+v (found=%v), want SUCCESS", step, ok)
	}

	// Duplicate webhook must not create a second run.
	second := post()
	if second["triggered"] != false || second["duplicate"] != true || second["run_id"] != nil {
		t.Errorf("duplicate webhook = %+v, want duplicate without run_id", second)
	}
	stored, ok := store.events["jenkins:deploy-app:42"]
	if !ok || stored.RunID != runID {
		t.Errorf("stored event = %+v (found=%v), want run_id %q", stored, ok, runID)
	}
}
