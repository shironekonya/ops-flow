package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"opsflow/internal/api/handler"
	"opsflow/internal/api/router"
	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/repository"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
	"opsflow/internal/worker"
)

// Compile-time checks that memory stores satisfy the handler and worker contracts.
var (
	_ handler.WorkflowStore     = (*memoryWorkflowStore)(nil)
	_ handler.RunStore          = (*memoryRunStore)(nil)
	_ handler.StepRunStore      = (*memoryStepRunStore)(nil)
	_ worker.RunStore           = (*memoryRunStore)(nil)
	_ executor.WorkflowRunStore = (*memoryRunStore)(nil)
	_ executor.StepRunStore     = (*memoryStepRunStore)(nil)
)

type memoryWorkflowStore struct {
	mu    sync.Mutex
	items map[string]model.Workflow
}

func newMemoryWorkflowStore() *memoryWorkflowStore {
	return &memoryWorkflowStore{items: make(map[string]model.Workflow)}
}

func (s *memoryWorkflowStore) Create(ctx context.Context, wf *model.Workflow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[wf.ID]; exists {
		return errors.New("duplicate workflow id")
	}
	s.items[wf.ID] = *wf
	return nil
}

func (s *memoryWorkflowStore) GetByID(ctx context.Context, id string) (*model.Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wf, ok := s.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return &wf, nil
}

func (s *memoryWorkflowStore) List(ctx context.Context) ([]model.Workflow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]model.Workflow, 0, len(s.items))
	for _, wf := range s.items {
		result = append(result, wf)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.After(result[j].CreatedAt) })
	return result, nil
}

type memoryRunStore struct {
	mu    sync.Mutex
	items map[string]model.WorkflowRun
}

func newMemoryRunStore() *memoryRunStore {
	return &memoryRunStore{items: make(map[string]model.WorkflowRun)}
}

func (s *memoryRunStore) Create(ctx context.Context, run *model.WorkflowRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[run.ID]; exists {
		return errors.New("duplicate run id")
	}
	s.items[run.ID] = *run
	return nil
}

func (s *memoryRunStore) GetByID(ctx context.Context, id string) (*model.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return &run, nil
}

func (s *memoryRunStore) Update(ctx context.Context, run *model.WorkflowRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[run.ID] = *run
	return nil
}

func (s *memoryRunStore) ListByStatus(ctx context.Context, status model.Status) ([]model.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []model.WorkflowRun
	for _, run := range s.items {
		if run.Status == status {
			result = append(result, run)
		}
	}
	return result, nil
}

type memoryStepRunStore struct {
	mu    sync.Mutex
	items map[string]model.StepRun
}

func newMemoryStepRunStore() *memoryStepRunStore {
	return &memoryStepRunStore{items: make(map[string]model.StepRun)}
}

func (s *memoryStepRunStore) Create(ctx context.Context, sr *model.StepRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[sr.ID] = *sr
	return nil
}

func (s *memoryStepRunStore) Update(ctx context.Context, sr *model.StepRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[sr.ID] = *sr
	return nil
}

func (s *memoryStepRunStore) ListByRunID(ctx context.Context, runID string) ([]model.StepRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []model.StepRun
	for _, sr := range s.items {
		if sr.RunID == runID {
			result = append(result, sr)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

type valueTool struct{ name string }

func (t *valueTool) Name() string        { return t.name }
func (t *valueTool) Description() string { return "increments value" }
func (t *valueTool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	value, _ := input["value"].(int)
	return map[string]any{"value": value + 1, "from": t.name}, nil
}

type releaseTool struct {
	name    string
	release chan struct{}
}

func (t *releaseTool) Name() string        { return t.name }
func (t *releaseTool) Description() string { return "blocks until released" }
func (t *releaseTool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	select {
	case <-t.release:
		return map[string]any{"done": true}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type apiEnv struct {
	server http.Handler
	worker *worker.Worker
	wf     *memoryWorkflowStore
	runs   *memoryRunStore
	steps  *memoryStepRunStore
}

func newAPIEnv(t *testing.T, registry *tools.ToolRegistry) *apiEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wfStore := newMemoryWorkflowStore()
	runStore := newMemoryRunStore()
	stepStore := newMemoryStepRunStore()

	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	wfExec, err := executor.NewWorkflowExecutor(stepExec, runStore, stepStore)
	if err != nil {
		t.Fatalf("NewWorkflowExecutor: %v", err)
	}
	w, err := worker.New(worker.Config{Logger: logger}, runStore, wfExec)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(context.Background()) })

	api := handler.NewWorkflowHandler(logger, wfStore, runStore, stepStore, w)
	return &apiEnv{
		server: router.New(logger, api, nil),
		worker: w,
		wf:     wfStore,
		runs:   runStore,
		steps:  stepStore,
	}
}

func doRequest(t *testing.T, srv http.Handler, method, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
}

func waitRunStatus(t *testing.T, env *apiEnv, runID string, want model.Status) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		rec := doRequest(t, env.server, http.MethodGet, "/api/v1/runs/"+runID, "")
		if rec.Code == http.StatusOK {
			var run model.WorkflowRun
			decodeBody(t, rec, &run)
			if run.Status == want {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	rec := doRequest(t, env.server, http.MethodGet, "/api/v1/runs/"+runID, "")
	t.Fatalf("run %q status = %s, want %q", runID, rec.Body.String(), want)
}

func TestWorkflowLifecycleOverHTTP(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	for _, name := range []string{"mock.step1", "mock.step2", "mock.step3"} {
		if err := registry.Register(&valueTool{name: name}); err != nil {
			t.Fatalf("Register %q: %v", name, err)
		}
	}
	env := newAPIEnv(t, registry)

	createBody := `{
		"name": "three-step",
		"description": "end-to-end test",
		"version": 1,
		"max_execution_time": "1m",
		"steps": [
			{"id": "s1", "tool": "mock.step1", "timeout": "5s", "retry": 1, "retry_interval": "10ms"},
			{"id": "s2", "tool": "mock.step2", "timeout": "5s"},
			{"id": "s3", "tool": "mock.step3", "timeout": "5s"}
		]
	}`
	rec := doRequest(t, env.server, http.MethodPost, "/api/v1/workflows", createBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST workflows = %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var created model.Workflow
	decodeBody(t, rec, &created)
	if created.ID == "" || len(created.ID) < 3 || created.Name != "three-step" || !created.Enabled {
		t.Fatalf("unexpected created workflow: %#v", created)
	}
	if time.Duration(created.MaxExecutionTime) != time.Minute {
		t.Errorf("MaxExecutionTime = %v, want 1m", time.Duration(created.MaxExecutionTime))
	}
	if len(created.Steps) != 3 || created.Steps[0].Retry != 1 || time.Duration(created.Steps[0].RetryInterval) != 10*time.Millisecond {
		t.Errorf("unexpected steps: %#v", created.Steps)
	}

	// List and get.
	rec = doRequest(t, env.server, http.MethodGet, "/api/v1/workflows", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET workflows = %d, want 200", rec.Code)
	}
	var list []model.Workflow
	decodeBody(t, rec, &list)
	if len(list) != 1 || list[0].ID != created.ID {
		t.Errorf("list = %#v, want 1 workflow with id %q", list, created.ID)
	}
	rec = doRequest(t, env.server, http.MethodGet, "/api/v1/workflows/"+created.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET workflow = %d, want 200", rec.Code)
	}
	var fetched model.Workflow
	decodeBody(t, rec, &fetched)
	if fetched.ID != created.ID || fetched.Description != "end-to-end test" {
		t.Errorf("fetched = %#v", fetched)
	}

	// Submit a run.
	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/workflows/"+created.ID+"/runs", `{"input":{"value":0}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST runs = %d (%s), want 201", rec.Code, rec.Body.String())
	}
	var submitted struct {
		RunID string `json:"run_id"`
	}
	decodeBody(t, rec, &submitted)
	if submitted.RunID == "" {
		t.Fatal("empty run_id")
	}

	waitRunStatus(t, env, submitted.RunID, model.StatusSuccess)

	rec = doRequest(t, env.server, http.MethodGet, "/api/v1/runs/"+submitted.RunID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET run = %d, want 200", rec.Code)
	}
	var run model.WorkflowRun
	decodeBody(t, rec, &run)
	if run.Status != model.StatusSuccess || time.Duration(run.MaxExecutionTime) != time.Minute || run.StartedAt == nil || run.FinishedAt == nil {
		t.Errorf("unexpected run: %#v", run)
	}

	rec = doRequest(t, env.server, http.MethodGet, "/api/v1/runs/"+submitted.RunID+"/steps", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET steps = %d, want 200", rec.Code)
	}
	var steps []model.StepRun
	decodeBody(t, rec, &steps)
	if len(steps) != 3 {
		t.Fatalf("len(steps) = %d, want 3", len(steps))
	}
	wantValues := []int{1, 2, 3}
	for i, sr := range steps {
		if sr.Status != model.StatusSuccess || sr.Attempts != 1 {
			t.Errorf("step %d = %#v, want SUCCESS with 1 attempt", i, sr)
		}
		// JSON numbers decode as float64.
		inVal, _ := sr.Input["value"].(float64)
		outVal, _ := sr.Output["value"].(float64)
		if inVal != float64(wantValues[i]-1) || outVal != float64(wantValues[i]) {
			t.Errorf("step %d input/output = %v / %v, want %d / %d", i, sr.Input, sr.Output, wantValues[i]-1, wantValues[i])
		}
	}
}

func TestCancelRunOverHTTP(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&releaseTool{name: "mock.block", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	env := newAPIEnv(t, registry)

	rec := doRequest(t, env.server, http.MethodPost, "/api/v1/workflows", `{
		"name": "cancel-check",
		"steps": [{"id": "s1", "tool": "mock.block", "timeout": "10s"}]
	}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST workflows = %d (%s)", rec.Code, rec.Body.String())
	}
	var created model.Workflow
	decodeBody(t, rec, &created)

	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/workflows/"+created.ID+"/runs", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST runs = %d (%s)", rec.Code, rec.Body.String())
	}
	var submitted struct {
		RunID string `json:"run_id"`
	}
	decodeBody(t, rec, &submitted)
	waitRunStatus(t, env, submitted.RunID, model.StatusRunning)

	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/runs/"+submitted.RunID+"/cancel", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST cancel = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	waitRunStatus(t, env, submitted.RunID, model.StatusCancelled)
	close(release)

	// Cancelling a terminal run again returns 409.
	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/runs/"+submitted.RunID+"/cancel", "")
	if rec.Code != http.StatusConflict {
		t.Errorf("second cancel = %d (%s), want 409", rec.Code, rec.Body.String())
	}
}

func TestAPIValidationAndErrors(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.ok"})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	env := newAPIEnv(t, registry)

	createBody := `{"name": "smoke", "steps": [{"id": "s1", "tool": "mock.ok", "timeout": "5s"}]}`
	rec := doRequest(t, env.server, http.MethodPost, "/api/v1/workflows", createBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST workflows = %d (%s)", rec.Code, rec.Body.String())
	}
	var created model.Workflow
	decodeBody(t, rec, &created)

	// Invalid workflow bodies.
	for _, body := range []string{
		`{`,
		`{"steps": [{"id": "s1", "tool": "mock.ok", "timeout": "5s"}]}`,
		`{"name": "x", "unknown": true, "steps": [{"id": "s1", "tool": "mock.ok", "timeout": "5s"}]}`,
		`{"name": "x", "steps": [{"id": "s1", "tool": "BAD", "timeout": "5s"}]}`,
		`{"name": "x", "steps": [{"id": "s1", "tool": "mock.ok", "timeout": "0s"}]}`,
	} {
		rec = doRequest(t, env.server, http.MethodPost, "/api/v1/workflows", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("POST workflows %q = %d, want 400", body, rec.Code)
		}
	}

	// Not found.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/workflows/missing"},
		{http.MethodGet, "/api/v1/runs/missing"},
		{http.MethodGet, "/api/v1/runs/missing/steps"},
		{http.MethodPost, "/api/v1/workflows/missing/runs"},
		{http.MethodPost, "/api/v1/runs/missing/cancel"},
	} {
		rec = doRequest(t, env.server, tc.method, tc.path, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d (%s), want 404", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Invalid run submission body.
	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/workflows/"+created.ID+"/runs", `{"unknown": 1}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST runs invalid body = %d, want 400", rec.Code)
	}

	// Duplicate run_id -> 409.
	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/workflows/"+created.ID+"/runs", `{"run_id": "fixed-run"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST runs first = %d (%s), want 201", rec.Code, rec.Body.String())
	}
	waitRunStatus(t, env, "fixed-run", model.StatusSuccess)
	rec = doRequest(t, env.server, http.MethodPost, "/api/v1/workflows/"+created.ID+"/runs", `{"run_id": "fixed-run"}`)
	if rec.Code != http.StatusConflict {
		t.Errorf("duplicate run = %d (%s), want 409", rec.Code, rec.Body.String())
	}

	// Method not allowed (Go 1.22 ServeMux handles this).
	for _, tc := range []struct{ method, path, allow string }{
		{http.MethodDelete, "/api/v1/workflows", "GET, POST"},
		{http.MethodPut, "/api/v1/runs/fixed-run", "GET"},
	} {
		rec = doRequest(t, env.server, tc.method, tc.path, "")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 405", tc.method, tc.path, rec.Code)
		}
	}

	// Error responses must be JSON with an "error" key.
	rec = doRequest(t, env.server, http.MethodGet, "/api/v1/runs/missing", "")
	var errBody map[string]string
	decodeBody(t, rec, &errBody)
	if errBody["error"] == "" {
		t.Errorf("error body = %#v, want error message", errBody)
	}
}

func TestAPIWithoutDatabaseReturns503(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := router.New(logger, nil, nil)

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/workflows"},
		{http.MethodGet, "/api/v1/workflows"},
		{http.MethodGet, "/api/v1/workflows/wf-1"},
		{http.MethodPost, "/api/v1/workflows/wf-1/runs"},
		{http.MethodGet, "/api/v1/runs/run-1"},
		{http.MethodGet, "/api/v1/runs/run-1/steps"},
		{http.MethodPost, "/api/v1/runs/run-1/cancel"},
	} {
		rec := doRequest(t, srv, tc.method, tc.path, "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, want 503", tc.method, tc.path, rec.Code)
		}
	}

	// Health probes remain unaffected.
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := doRequest(t, srv, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, rec.Code)
		}
	}
}
