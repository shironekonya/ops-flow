package executor_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
)

// cancelAndFailTool cancels the caller's context before returning a business
// error, so cancellation and on_failure=skip can be tested deterministically.
type cancelAndFailTool struct {
	name   string
	cancel context.CancelFunc
	calls  atomic.Int32
}

func (t *cancelAndFailTool) Name() string        { return t.name }
func (t *cancelAndFailTool) Description() string { return "cancels and fails" }
func (t *cancelAndFailTool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	t.calls.Add(1)
	t.cancel()
	return nil, &tools.ToolError{
		Category: tools.CategoryExecution,
		Tool:     t.name,
		Err:      errors.New("boom"),
	}
}

func TestOnFailureSkipContinuesButFailsRun(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&flakyTool{name: "mock.fail", failures: 99, category: tools.CategoryExecution}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	var order []string
	if err := registry.Register(&recordingTool{name: "mock.ok", order: &order, prefix: "ok"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runStore, stepStore := &memoryRunStore{}, &memoryStepStore{}
	exec := newTestExecutor(t, registry, runStore, stepStore)

	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		Input:      map[string]any{"value": 0},
		Steps: []model.Step{
			{ID: "s1", Type: "mock.fail", OnFailure: model.FailurePolicySkip, Timeout: model.Duration(time.Second)},
			{ID: "s2", Type: "mock.ok", Timeout: model.Duration(time.Second)},
		},
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want recorded step failure")
	}
	if status, _ := runStore.finalStatus("run-1"); status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", status)
	}

	first, ok := stepStore.finalStepRun("run-1/s1")
	if !ok || first.Status != model.StatusFailed || first.Error == nil {
		t.Errorf("step run s1 = %#v (found=%v), want FAILED with error", first, ok)
	}
	second, ok := stepStore.finalStepRun("run-1/s2")
	if !ok || second.Status != model.StatusSuccess {
		t.Errorf("step run s2 = %#v (found=%v), want SUCCESS", second, ok)
	}
	// currentInput must not advance past a skipped failure.
	if second.Input["value"] != 0 || second.Output["value"] != 1 {
		t.Errorf("s2 input/output = %v / %v, want input 0 and output 1", second.Input, second.Output)
	}
	if len(order) != 1 || order[0] != "mock.ok" {
		t.Errorf("executed tools = %v, want [mock.ok]", order)
	}
}

func TestOnFailureFailStopsWorkflow(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&flakyTool{name: "mock.fail", failures: 99, category: tools.CategoryExecution}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	var order []string
	if err := registry.Register(&recordingTool{name: "mock.ok", order: &order, prefix: "ok"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runStore, stepStore := &memoryRunStore{}, &memoryStepStore{}
	exec := newTestExecutor(t, registry, runStore, stepStore)

	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		Steps: []model.Step{
			{ID: "s1", Type: "mock.fail", Timeout: model.Duration(time.Second)},
			{ID: "s2", Type: "mock.ok", Timeout: model.Duration(time.Second)},
		},
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want step failure")
	}
	if status, _ := runStore.finalStatus("run-1"); status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", status)
	}
	if _, ok := stepStore.finalStepRun("run-1/s2"); ok {
		t.Error("step run s2 exists, want workflow terminated before s2")
	}
	if len(order) != 0 {
		t.Errorf("executed tools = %v, want none", order)
	}
}

func TestMaxExecutionTimeBoundsWholeRun(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.slow", Delay: 500 * time.Millisecond})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runStore, stepStore := &memoryRunStore{}, &memoryStepStore{}
	exec := newTestExecutor(t, registry, runStore, stepStore)

	start := time.Now()
	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:            "run-1",
		WorkflowID:       "wf-1",
		MaxExecutionTime: model.Duration(30 * time.Millisecond),
		Steps: []model.Step{
			{ID: "s1", Type: "mock.slow", Timeout: model.Duration(2 * time.Second)},
		},
	})
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Errorf("Execute took %v, want bounded by max_execution_time", elapsed)
	}
	if err == nil {
		t.Fatal("Execute: got nil error, want timeout")
	}
	if status, _ := runStore.finalStatus("run-1"); status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", status)
	}
	sr, ok := stepStore.finalStepRun("run-1/s1")
	if !ok || sr.Status != model.StatusFailed || sr.Error == nil {
		t.Errorf("step run s1 = %#v (found=%v), want FAILED with error", sr, ok)
	}
}

func TestStepRunRecordsAttempts(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&flakyTool{name: "mock.flaky", failures: 99, category: tools.CategoryTimeout}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runStore, stepStore := &memoryRunStore{}, &memoryStepStore{}
	exec := newTestExecutor(t, registry, runStore, stepStore)

	err := exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		Steps: []model.Step{
			{ID: "s1", Type: "mock.flaky", Retry: 2, Timeout: model.Duration(time.Second)},
		},
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want exhausted retries")
	}
	sr, ok := stepStore.finalStepRun("run-1/s1")
	if !ok {
		t.Fatal("missing step run s1")
	}
	if sr.Attempts != 3 {
		t.Errorf("attempts = %d, want 3", sr.Attempts)
	}
	if sr.Status != model.StatusFailed || sr.Error == nil {
		t.Errorf("step run s1 = %#v, want FAILED with error", sr)
	}
}

func TestCancellationOverridesSkip(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	registry := tools.NewToolRegistry(0)
	tool := &cancelAndFailTool{name: "mock.cancel", cancel: cancel}
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	var order []string
	if err := registry.Register(&recordingTool{name: "mock.ok", order: &order, prefix: "ok"}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runStore, stepStore := &memoryRunStore{}, &memoryStepStore{}
	exec := newTestExecutor(t, registry, runStore, stepStore)

	err := exec.Execute(ctx, executor.ExecuteRequest{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		Steps: []model.Step{
			{ID: "s1", Type: "mock.cancel", OnFailure: model.FailurePolicySkip, Timeout: model.Duration(time.Second)},
			{ID: "s2", Type: "mock.ok", Timeout: model.Duration(time.Second)},
		},
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want cancellation failure")
	}
	if status, _ := runStore.finalStatus("run-1"); status != model.StatusCancelled {
		t.Errorf("run status = %q, want CANCELLED", status)
	}
	if len(order) != 0 {
		t.Errorf("executed tools after cancellation = %v, want none", order)
	}
}
