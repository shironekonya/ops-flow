package executor_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/tools"
)

// flakyTool fails a configurable number of times with a chosen error category,
// then succeeds. It records call times so retry intervals can be verified.
type flakyTool struct {
	name      string
	failures  int32
	category  tools.ErrorCategory
	calls     atomic.Int32
	mu        sync.Mutex
	callTimes []time.Time
}

func (t *flakyTool) Name() string        { return t.name }
func (t *flakyTool) Description() string { return "fails a configured number of times" }
func (t *flakyTool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	n := t.calls.Add(1)
	t.mu.Lock()
	t.callTimes = append(t.callTimes, time.Now())
	t.mu.Unlock()
	if n <= t.failures {
		return nil, &tools.ToolError{
			Category: t.category,
			Tool:     t.name,
			Message:  "temporary failure",
			Err:      errors.New("flaky"),
		}
	}
	return map[string]any{"ok": true}, nil
}

func (t *flakyTool) times() []time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]time.Time(nil), t.callTimes...)
}

func newRetryExecutor(t *testing.T, tool *flakyTool) *executor.StepExecutor {
	t.Helper()
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	se, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	return se
}

func TestRetrySystemFailureEventuallySucceeds(t *testing.T) {
	tool := &flakyTool{name: "mock.flaky", failures: 2, category: tools.CategoryTimeout}
	se := newRetryExecutor(t, tool)
	interval := 30 * time.Millisecond

	output, attempts, err := se.Execute(context.Background(), model.Step{
		ID:            "s1",
		Type:          "mock.flaky",
		Retry:         2,
		RetryInterval: model.Duration(interval),
		Timeout:       model.Duration(time.Second),
	}, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if output["ok"] != true {
		t.Errorf("output = %#v, want ok=true", output)
	}
	if attempts != 3 || tool.calls.Load() != 3 {
		t.Errorf("attempts = %d, calls = %d, want 3", attempts, tool.calls.Load())
	}
	times := tool.times()
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap < interval {
			t.Errorf("gap between attempt %d and %d = %v, want >= %v", i, i+1, gap, interval)
		}
	}
}

func TestRetryExhaustedIsSystemFailure(t *testing.T) {
	tool := &flakyTool{name: "mock.flaky", failures: 99, category: tools.CategoryInternal}
	se := newRetryExecutor(t, tool)

	_, attempts, err := se.Execute(context.Background(), model.Step{
		ID:      "s1",
		Type:    "mock.flaky",
		Retry:   2,
		Timeout: model.Duration(time.Second),
	}, nil)
	if err == nil {
		t.Fatal("Execute: got nil error, want exhausted retries")
	}
	if attempts != 3 || tool.calls.Load() != 3 {
		t.Errorf("attempts = %d, calls = %d, want 3", attempts, tool.calls.Load())
	}
	if !errors.Is(err, executor.ErrSystemFailure) {
		t.Errorf("error = %v, want ErrSystemFailure", err)
	}
	var failure *executor.StepFailure
	if !errors.As(err, &failure) || failure.Attempts != 3 {
		t.Errorf("error = %v, want StepFailure with 3 attempts", err)
	}
}

func TestBusinessFailureIsNotRetried(t *testing.T) {
	tool := &flakyTool{name: "mock.flaky", failures: 99, category: tools.CategoryExecution}
	se := newRetryExecutor(t, tool)

	_, attempts, err := se.Execute(context.Background(), model.Step{
		ID:      "s1",
		Type:    "mock.flaky",
		Retry:   3,
		Timeout: model.Duration(time.Second),
	}, nil)
	if !errors.Is(err, executor.ErrBusinessFailure) {
		t.Errorf("error = %v, want ErrBusinessFailure", err)
	}
	if attempts != 1 || tool.calls.Load() != 1 {
		t.Errorf("attempts = %d, calls = %d, want 1 (no retry)", attempts, tool.calls.Load())
	}
}

func TestCancellationInterruptsRetryInterval(t *testing.T) {
	tool := &flakyTool{name: "mock.flaky", failures: 99, category: tools.CategoryTimeout}
	se := newRetryExecutor(t, tool)
	ctx, cancel := context.WithCancel(context.Background())

	// Cancel shortly after the first failure, while waiting for the retry.
	go func() {
		for tool.calls.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()

	start := time.Now()
	_, attempts, err := se.Execute(ctx, model.Step{
		ID:            "s1",
		Type:          "mock.flaky",
		Retry:         5,
		RetryInterval: model.Duration(5 * time.Second),
		Timeout:       model.Duration(time.Second),
	}, nil)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Execute took %v, want prompt cancellation", elapsed)
	}
	if !errors.Is(err, executor.ErrCancelledFailure) {
		t.Errorf("error = %v, want ErrCancelledFailure", err)
	}
	if attempts != 1 || tool.calls.Load() != 1 {
		t.Errorf("attempts = %d, calls = %d, want 1", attempts, tool.calls.Load())
	}
}
