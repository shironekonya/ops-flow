package executor_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/repository"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
)

// Compile-time checks that the real repositories satisfy the executor's store contracts.
var (
	_ executor.WorkflowRunStore = (*repository.WorkflowRunRepository)(nil)
	_ executor.StepRunStore     = (*repository.StepRunRepository)(nil)
)

type runRecord struct {
	op  string
	run model.WorkflowRun
}

type stepRecord struct {
	op      string
	stepRun model.StepRun
}

type memoryRunStore struct {
	records []runRecord
	failOn  map[string]error
}

func (s *memoryRunStore) Create(ctx context.Context, run *model.WorkflowRun) error {
	if err := s.failOn["create"]; err != nil {
		return err
	}
	s.records = append(s.records, runRecord{op: "create", run: *run})
	return nil
}

func (s *memoryRunStore) Update(ctx context.Context, run *model.WorkflowRun) error {
	if err := s.failOn["update"]; err != nil {
		return err
	}
	s.records = append(s.records, runRecord{op: "update", run: *run})
	return nil
}

type memoryStepStore struct {
	records []stepRecord
}

func (s *memoryStepStore) Create(ctx context.Context, stepRun *model.StepRun) error {
	s.records = append(s.records, stepRecord{op: "create", stepRun: *stepRun})
	return nil
}

func (s *memoryStepStore) Update(ctx context.Context, stepRun *model.StepRun) error {
	s.records = append(s.records, stepRecord{op: "update", stepRun: *stepRun})
	return nil
}

// finalStatus returns the last recorded status for a run ID.
func (s *memoryRunStore) finalStatus(id string) (model.Status, bool) {
	var status model.Status
	found := false
	for _, rec := range s.records {
		if rec.run.ID == id {
			status = rec.run.Status
			found = true
		}
	}
	return status, found
}

// finalStepRun returns the last recorded state for a step run ID.
func (s *memoryStepStore) finalStepRun(id string) (model.StepRun, bool) {
	var result model.StepRun
	found := false
	for _, rec := range s.records {
		if rec.stepRun.ID == id {
			result = rec.stepRun
			found = true
		}
	}
	return result, found
}

type recordingTool struct {
	name   string
	order  *[]string
	prefix string
}

func (t *recordingTool) Name() string        { return t.name }
func (t *recordingTool) Description() string { return "test tool" }
func (t *recordingTool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	*t.order = append(*t.order, t.name)
	value, _ := input["value"].(int)
	return map[string]any{"value": value + 1, "from": t.prefix}, nil
}

func newTestExecutor(t *testing.T, registry *tools.ToolRegistry, runStore *memoryRunStore, stepStore *memoryStepStore) *executor.WorkflowExecutor {
	t.Helper()
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	exec, err := executor.NewWorkflowExecutor(stepExec, runStore, stepStore)
	if err != nil {
		t.Fatalf("NewWorkflowExecutor: %v", err)
	}
	return exec
}

func TestNewWorkflowExecutorRejectsNilDeps(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	runs := &memoryRunStore{}
	steps := &memoryStepStore{}

	if _, err := executor.NewWorkflowExecutor(nil, runs, steps); err == nil {
		t.Error("nil step executor: got nil error")
	}
	if _, err := executor.NewWorkflowExecutor(stepExec, nil, steps); err == nil {
		t.Error("nil run store: got nil error")
	}
	if _, err := executor.NewWorkflowExecutor(stepExec, runs, nil); err == nil {
		t.Error("nil step store: got nil error")
	}
}

func TestExecuteRequestValidation(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	exec := newTestExecutor(t, registry, &memoryRunStore{}, &memoryStepStore{})
	ctx := context.Background()

	if err := exec.Execute(ctx, executor.ExecuteRequest{WorkflowID: "wf-1", Steps: []model.Step{{ID: "s1"}}}); err == nil {
		t.Error("empty RunID: got nil error")
	}
	if err := exec.Execute(ctx, executor.ExecuteRequest{RunID: "r-1", Steps: []model.Step{{ID: "s1"}}}); err == nil {
		t.Error("empty WorkflowID: got nil error")
	}
	if err := exec.Execute(ctx, executor.ExecuteRequest{RunID: "r-1", WorkflowID: "wf-1"}); err == nil {
		t.Error("empty Steps: got nil error")
	}
}

func TestExecuteThreeToolsInOrder(t *testing.T) {
	var order []string
	registry := tools.NewToolRegistry(time.Second)
	for _, name := range []string{"mock.step1", "mock.step2", "mock.step3"} {
		if err := registry.Register(&recordingTool{name: name, order: &order, prefix: name}); err != nil {
			t.Fatalf("Register(%q): %v", name, err)
		}
	}
	runs := &memoryRunStore{}
	stepStore := &memoryStepStore{}
	exec := newTestExecutor(t, registry, runs, stepStore)

	req := executor.ExecuteRequest{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		Input:      map[string]any{"value": 0},
		Steps: []model.Step{
			{ID: "s1", Type: "mock.step1", Timeout: model.Duration(5 * time.Second)},
			{ID: "s2", Type: "mock.step2", Timeout: model.Duration(5 * time.Second), Config: model.JSONObject{"config_key": "from_s2"}},
			{ID: "s3", Type: "mock.step3", Timeout: model.Duration(5 * time.Second)},
		},
	}
	if err := exec.Execute(context.Background(), req); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	wantOrder := []string{"mock.step1", "mock.step2", "mock.step3"}
	if len(order) != 3 {
		t.Fatalf("execution order = %v, want %v", order, wantOrder)
	}
	for i, name := range wantOrder {
		if order[i] != name {
			t.Errorf("order[%d] = %q, want %q", i, order[i], name)
		}
	}

	status, found := runs.finalStatus("run-1")
	if !found || status != model.StatusSuccess {
		t.Fatalf("run status = %q (found=%v), want SUCCESS", status, found)
	}
	lastRun := runs.records[len(runs.records)-1].run
	if lastRun.StartedAt == nil || lastRun.FinishedAt == nil {
		t.Error("run StartedAt/FinishedAt should be set")
	}

	// Each step has an independent StepRun record with create + running + success updates.
	if len(stepStore.records) != 9 {
		t.Fatalf("step records = %d, want 9 (3 steps x 3 operations)", len(stepStore.records))
	}
	wantInputs := []int{0, 1, 2}
	wantOutputs := []int{1, 2, 3}
	for i, step := range req.Steps {
		id := "run-1/" + step.ID
		sr, ok := stepStore.finalStepRun(id)
		if !ok {
			t.Fatalf("missing step run %q", id)
		}
		if sr.Status != model.StatusSuccess || sr.RunID != "run-1" || sr.StepID != step.ID {
			t.Errorf("step run %q = %#v", id, sr)
		}
		if sr.Input["value"] != wantInputs[i] {
			t.Errorf("step run %q input value = %v, want %d", id, sr.Input["value"], wantInputs[i])
		}
		if sr.Output["value"] != wantOutputs[i] {
			t.Errorf("step run %q output value = %v, want %d", id, sr.Output["value"], wantOutputs[i])
		}
		if sr.StartedAt == nil || sr.FinishedAt == nil {
			t.Errorf("step run %q timestamps should be set", id)
		}
	}
	s2, _ := stepStore.finalStepRun("run-1/s2")
	if s2.Input["config_key"] != "from_s2" {
		t.Errorf("step config was not merged into input: %#v", s2.Input)
	}
}

func TestExecuteFailureStopsSubsequentSteps(t *testing.T) {
	var order []string
	registry := tools.NewToolRegistry(time.Second)
	if err := registry.Register(&recordingTool{name: "mock.step1", order: &order, prefix: "s1"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := registry.Register(mock.New(mock.Config{Name: "mock.fail", Err: errors.New("boom")})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := registry.Register(&recordingTool{name: "mock.step3", order: &order, prefix: "s3"}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	runs := &memoryRunStore{}
	stepStore := &memoryStepStore{}
	exec := newTestExecutor(t, registry, runs, stepStore)

	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      "run-fail",
		WorkflowID: "wf-1",
		Steps: []model.Step{
			{ID: "s1", Type: "mock.step1"},
			{ID: "s2", Type: "mock.fail"},
			{ID: "s3", Type: "mock.step3"},
		},
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want failure")
	}
	if len(order) != 1 || order[0] != "mock.step1" {
		t.Errorf("execution order = %v, want only [mock.step1]", order)
	}

	status, _ := runs.finalStatus("run-fail")
	if status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", status)
	}
	s2, ok := stepStore.finalStepRun("run-fail/s2")
	if !ok || s2.Status != model.StatusFailed || s2.Error == nil || !strings.Contains(*s2.Error, "boom") {
		t.Errorf("failed step run = %#v (found=%v)", s2, ok)
	}
	if _, ok := stepStore.finalStepRun("run-fail/s3"); ok {
		t.Error("step s3 should not have a record after earlier failure")
	}
}

func TestExecuteContextCancellation(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.slow", Delay: 500 * time.Millisecond})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runs := &memoryRunStore{}
	stepStore := &memoryStepStore{}
	exec := newTestExecutor(t, registry, runs, stepStore)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	err := exec.Execute(ctx, executor.ExecuteRequest{
		RunID:      "run-cancel",
		WorkflowID: "wf-1",
		Steps:      []model.Step{{ID: "s1", Type: "mock.slow"}},
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want cancellation error")
	}

	status, _ := runs.finalStatus("run-cancel")
	if status != model.StatusCancelled {
		t.Errorf("run status = %q, want CANCELLED", status)
	}
	sr, ok := stepStore.finalStepRun("run-cancel/s1")
	if !ok || sr.Status != model.StatusCancelled {
		t.Errorf("step run status = %q (found=%v), want CANCELLED", sr.Status, ok)
	}
}

func TestExecuteStepTimeoutMarksRunFailed(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.slow", Delay: 500 * time.Millisecond})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runs := &memoryRunStore{}
	stepStore := &memoryStepStore{}
	exec := newTestExecutor(t, registry, runs, stepStore)

	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      "run-timeout",
		WorkflowID: "wf-1",
		Steps:      []model.Step{{ID: "s1", Type: "mock.slow", Timeout: model.Duration(20 * time.Millisecond)}},
	})
	if !errors.Is(err, tools.ErrTimeout) {
		t.Fatalf("Execute error = %v, want ErrTimeout", err)
	}
	status, _ := runs.finalStatus("run-timeout")
	if status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", status)
	}
	sr, _ := stepStore.finalStepRun("run-timeout/s1")
	if sr.Status != model.StatusFailed {
		t.Errorf("step status = %q, want FAILED", sr.Status)
	}
}

func TestExecuteRunStoreCreateError(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	runs := &memoryRunStore{failOn: map[string]error{"create": errors.New("db down")}}
	exec := newTestExecutor(t, registry, runs, &memoryStepStore{})

	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		Steps:      []model.Step{{ID: "s1", Type: "mock.step1"}},
	})
	if err == nil || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("Execute error = %v, want create failure", err)
	}
}
