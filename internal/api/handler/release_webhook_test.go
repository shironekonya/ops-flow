package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"opsflow/internal/api/handler"
	"opsflow/internal/model"
	"opsflow/internal/release"
	"opsflow/internal/repository"
	"opsflow/internal/worker"
)

type webhookWorkflowStore struct {
	wf *model.Workflow
}

func (s webhookWorkflowStore) GetByID(ctx context.Context, id string) (*model.Workflow, error) {
	if s.wf != nil && s.wf.ID == id {
		return s.wf, nil
	}
	return nil, repository.ErrNotFound
}

type webhookRunner struct {
	mu    sync.Mutex
	calls int
}

func (r *webhookRunner) Submit(ctx context.Context, req worker.SubmitRequest) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return "run-" + string(rune('0'+r.calls)), nil
}

type webhookEventStore struct {
	mu    sync.Mutex
	items map[string]model.ReleaseEvent
}

func (s *webhookEventStore) Claim(ctx context.Context, event *model.ReleaseEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[event.DedupKey]; exists {
		return repository.ErrDuplicateEvent
	}
	s.items[event.DedupKey] = *event
	return nil
}

func (s *webhookEventStore) Update(ctx context.Context, event *model.ReleaseEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[event.DedupKey] = *event
	return nil
}

func (s *webhookEventStore) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, key)
	return nil
}

func newReleaseWebhookHandler() (*handler.JenkinsWebhookHandler, *webhookRunner, *webhookEventStore) {
	wf := &model.Workflow{
		ID: "wf-release", Enabled: true,
		Steps: []model.Step{{ID: "s1", Type: "mock.ok", Timeout: model.Duration(time.Second)}},
	}
	runner := &webhookRunner{}
	events := &webhookEventStore{items: make(map[string]model.ReleaseEvent)}
	trigger, err := release.NewTrigger(release.Config{WorkflowID: "wf-release"}, webhookWorkflowStore{wf: wf}, runner, events)
	if err != nil {
		panic(err)
	}
	return handler.NewJenkinsWebhookHandler(nil, "top-secret").WithTrigger(trigger), runner, events
}

func signedWebhookRequest(body []byte, secret string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
	req.Header.Set(handler.JenkinsWebhookSignatureHeader, sign(body, secret))
	return req
}

const successWebhookBody = `{
	"name": "deploy-app",
	"application": "orders",
	"environment": "prod",
	"build": {"number": 42, "status": "SUCCESS", "url": "http://jenkins/job/deploy-app/42/"}
}`

func TestWebhookTriggersWorkflow(t *testing.T) {
	h, runner, events := newReleaseWebhookHandler()
	rec := httptest.NewRecorder()
	h.Handle(rec, signedWebhookRequest([]byte(successWebhookBody), "top-secret"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out["triggered"] != true || out["duplicate"] != false || out["run_id"] != "run-1" || out["workflow_id"] != "wf-release" {
		t.Errorf("response = %+v", out)
	}
	if out["application"] != "orders" || out["environment"] != "prod" || out["dedup_key"] != "jenkins:deploy-app:42" {
		t.Errorf("event fields = %+v", out)
	}
	if runner.calls != 1 || len(events.items) != 1 {
		t.Errorf("runner calls = %d, events = %d", runner.calls, len(events.items))
	}
}

func TestWebhookRejectsInvalidSignatureNoTrigger(t *testing.T) {
	h, runner, events := newReleaseWebhookHandler()
	body := []byte(successWebhookBody)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
	req.Header.Set(handler.JenkinsWebhookSignatureHeader, sign(body, "wrong-secret"))
	rec := httptest.NewRecorder()
	h.Handle(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if runner.calls != 0 || len(events.items) != 0 {
		t.Errorf("invalid signature must not trigger: calls=%d events=%d", runner.calls, len(events.items))
	}
}

func TestWebhookDuplicateEventDedup(t *testing.T) {
	h, runner, _ := newReleaseWebhookHandler()
	body := []byte(successWebhookBody)
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.Handle(rec, signedWebhookRequest(body, "top-secret"))
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d", i, rec.Code)
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if i == 0 && (out["triggered"] != true || out["duplicate"] != false) {
			t.Errorf("first attempt = %+v, want triggered", out)
		}
		if i > 0 && (out["triggered"] != false || out["duplicate"] != true) {
			t.Errorf("attempt %d = %+v, want duplicate", i, out)
		}
	}
	if runner.calls != 1 {
		t.Errorf("runner calls = %d, want 1", runner.calls)
	}
}

func TestWebhookNonSuccessStatusDoesNotTrigger(t *testing.T) {
	h, runner, events := newReleaseWebhookHandler()
	body := []byte(`{"name":"deploy-app","build":{"number":43,"status":"FAILURE"}}`)
	rec := httptest.NewRecorder()
	h.Handle(rec, signedWebhookRequest(body, "top-secret"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["triggered"] != false || out["reason"] == "" {
		t.Errorf("response = %+v, want triggered=false with reason", out)
	}
	if runner.calls != 0 || len(events.items) != 0 {
		t.Errorf("failed build must not trigger: calls=%d events=%d", runner.calls, len(events.items))
	}
}
