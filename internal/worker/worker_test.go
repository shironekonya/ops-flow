package worker_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/repository"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
	"opsflow/internal/worker"
)

// Compile-time check that the real repository satisfies the worker's store contract.
var _ worker.RunStore = (*repository.WorkflowRunRepository)(nil)

type memoryRunStore struct {
	mu       sync.Mutex
	runs     map[string]model.WorkflowRun
	createFn func(*model.WorkflowRun) error
}

func newMemoryRunStore() *memoryRunStore {
	return &memoryRunStore{runs: make(map[string]model.WorkflowRun)}
}

func (s *memoryRunStore) Create(ctx context.Context, run *model.WorkflowRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createFn != nil {
		if err := s.createFn(run); err != nil {
			return err
		}
	}
	if _, exists := s.runs[run.ID]; exists {
		return errors.New("primary key violation")
	}
	s.runs[run.ID] = *run
	return nil
}

func (s *memoryRunStore) GetByID(ctx context.Context, id string) (*model.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return &run, nil
}

func (s *memoryRunStore) Update(ctx context.Context, run *model.WorkflowRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[run.ID] = *run
	return nil
}

func (s *memoryRunStore) ListByStatus(ctx context.Context, status model.Status) ([]model.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []model.WorkflowRun
	for _, run := range s.runs {
		if run.Status == status {
			result = append(result, run)
		}
	}
	return result, nil
}

type memoryStepStore struct {
	mu      sync.Mutex
	stepRun map[string]model.StepRun
}

func newMemoryStepStore() *memoryStepStore {
	return &memoryStepStore{stepRun: make(map[string]model.StepRun)}
}

func (s *memoryStepStore) Create(ctx context.Context, sr *model.StepRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stepRun[sr.ID] = *sr
	return nil
}

func (s *memoryStepStore) Update(ctx context.Context, sr *model.StepRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stepRun[sr.ID] = *sr
	return nil
}

func (s *memoryStepStore) countByRun(runID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, sr := range s.stepRun {
		if sr.RunID == runID {
			n++
		}
	}
	return n
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestWorker(t *testing.T, cfg worker.Config, registry *tools.ToolRegistry, runStore *memoryRunStore, stepStore *memoryStepStore) *worker.Worker {
	t.Helper()
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	wfExec, err := executor.NewWorkflowExecutor(stepExec, runStore, stepStore)
	if err != nil {
		t.Fatalf("NewWorkflowExecutor: %v", err)
	}
	cfg.Logger = quietLogger()
	w, err := worker.New(cfg, runStore, wfExec)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return w
}

func waitForStatus(t *testing.T, w *worker.Worker, runID string, want model.Status) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		status, err := w.Status(context.Background(), runID)
		if err == nil && status == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	status, err := w.Status(context.Background(), runID)
	t.Fatalf("run %q status = %q (err=%v), want %q", runID, status, err, want)
}

func sampleSteps(toolName string) []model.Step {
	return []model.Step{{ID: "s1", Type: toolName, Timeout: model.Duration(5 * time.Second)}}
}

func TestNewRejectsNilDeps(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	stepExec, _ := executor.NewStepExecutor(registry)
	wfExec, _ := executor.NewWorkflowExecutor(stepExec, newMemoryRunStore(), newMemoryStepStore())

	if _, err := worker.New(worker.Config{}, nil, wfExec); err == nil {
		t.Error("nil store: got nil error")
	}
	if _, err := worker.New(worker.Config{}, newMemoryRunStore(), nil); err == nil {
		t.Error("nil executor: got nil error")
	}
}

func TestSubmitValidation(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	w := newTestWorker(t, worker.Config{}, registry, newMemoryRunStore(), newMemoryStepStore())
	ctx := context.Background()

	if _, err := w.Submit(ctx, worker.SubmitRequest{Steps: sampleSteps("mock.ok")}); !errors.Is(err, worker.ErrNotStarted) {
		t.Errorf("Submit before Start error = %v, want ErrNotStarted", err)
	}
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	if _, err := w.Submit(ctx, worker.SubmitRequest{Steps: sampleSteps("mock.ok")}); err == nil {
		t.Error("empty WorkflowID: got nil error")
	}
	if _, err := w.Submit(ctx, worker.SubmitRequest{WorkflowID: "wf-1"}); err == nil {
		t.Error("empty Steps: got nil error")
	}
}

func TestSubmitReturnsImmediatelyAndRunsInBackground(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	// Blocking tool that waits for release before completing.
	if err := registry.Register(&releaseTool{name: "mock.release", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	runStore := newMemoryRunStore()
	stepStore := newMemoryStepStore()
	w := newTestWorker(t, worker.Config{Concurrency: 1}, registry, runStore, stepStore)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	start := time.Now()
	runID, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.release"),
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if runID == "" {
		t.Fatal("Submit returned empty RunID")
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("Submit took %v, expected immediate return", elapsed)
	}

	// While blocked, the run must exist in the store as RUNNING (or PENDING).
	status, err := w.Status(context.Background(), runID)
	if err != nil || (status != model.StatusPending && status != model.StatusRunning) {
		t.Fatalf("status while blocked = %q (err=%v)", status, err)
	}

	close(release)
	waitForStatus(t, w, runID, model.StatusSuccess)
	if got := stepStore.countByRun(runID); got != 1 {
		t.Errorf("step run count = %d, want 1", got)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	var current, max atomic.Int32
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&countingTool{name: "mock.count", current: &current, max: &max}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	runStore := newMemoryRunStore()
	stepStore := newMemoryStepStore()
	w := newTestWorker(t, worker.Config{Concurrency: 2, QueueSize: 16}, registry, runStore, stepStore)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	const total = 6
	ids := make([]string, 0, total)
	for i := 0; i < total; i++ {
		id, err := w.Submit(context.Background(), worker.SubmitRequest{
			RunID:      "run-" + string(rune('a'+i)),
			WorkflowID: "wf-1",
			Steps:      sampleSteps("mock.count"),
		})
		if err != nil {
			t.Fatalf("Submit %d: %v", i, err)
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		waitForStatus(t, w, id, model.StatusSuccess)
	}
	if got := max.Load(); got > 2 || got < 1 {
		t.Errorf("max concurrent executions = %d, want 1..2", got)
	}
}

func TestDuplicateProtection(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.ok"})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	w := newTestWorker(t, worker.Config{Concurrency: 1}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	req := worker.SubmitRequest{
		RunID:      "fixed-id",
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.ok"),
	}
	if _, err := w.Submit(context.Background(), req); err != nil {
		t.Fatalf("first Submit: %v", err)
	}
	if _, err := w.Submit(context.Background(), req); !errors.Is(err, worker.ErrDuplicateRun) {
		t.Fatalf("duplicate Submit error = %v, want ErrDuplicateRun", err)
	}
}

func TestStatusQuery(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	w := newTestWorker(t, worker.Config{}, registry, newMemoryRunStore(), newMemoryStepStore())
	if _, err := w.Status(context.Background(), "missing"); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("Status(missing) error = %v, want ErrNotFound", err)
	}
	if _, err := w.Status(context.Background(), ""); err == nil {
		t.Error("Status(empty): got nil error")
	}
}

func TestStartupRecovery(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.ok", Output: map[string]any{"ok": true}})); err != nil {
		t.Fatalf("Register: %v", err)
	}

	runStore := newMemoryRunStore()
	stepStore := newMemoryStepStore()
	now := time.Now().UTC()
	runStore.runs["pending-run"] = model.WorkflowRun{
		ID: "pending-run", WorkflowID: "wf-1", Status: model.StatusPending,
		Steps: sampleSteps("mock.ok"), CreatedAt: now,
	}
	runStore.runs["running-run"] = model.WorkflowRun{
		ID: "running-run", WorkflowID: "wf-1", Status: model.StatusRunning,
		Steps: sampleSteps("mock.ok"), CreatedAt: now,
	}

	w := newTestWorker(t, worker.Config{Concurrency: 2}, registry, runStore, stepStore)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	waitForStatus(t, w, "pending-run", model.StatusSuccess)
	waitForStatus(t, w, "running-run", model.StatusFailed)
	if stepStore.countByRun("running-run") != 0 {
		t.Error("interrupted RUNNING run should not be re-executed")
	}
	if stepStore.countByRun("pending-run") != 1 {
		t.Error("recovered PENDING run should have one step run")
	}
}

func TestGracefulStop(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&releaseTool{name: "mock.release", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	runStore := newMemoryRunStore()
	w := newTestWorker(t, worker.Config{Concurrency: 1}, registry, runStore, newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	runID, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.release"),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	// Wait until the run is actually executing before stopping.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := runStore.GetByID(context.Background(), runID)
		if err == nil && cur.Status == model.StatusRunning {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Stop cancels the in-flight execution and waits for consumers to exit.
	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := w.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	close(release)

	status, err := runStore.GetByID(context.Background(), runID)
	if err != nil {
		t.Fatalf("GetByID after Stop: %v", err)
	}
	if status.Status != model.StatusCancelled {
		t.Errorf("run status after Stop = %q, want CANCELLED", status.Status)
	}
	if _, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.release"),
	}); !errors.Is(err, worker.ErrWorkerStopped) {
		t.Errorf("Submit after Stop error = %v, want ErrWorkerStopped", err)
	}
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

type countingTool struct {
	name    string
	current *atomic.Int32
	max     *atomic.Int32
}

func (t *countingTool) Name() string        { return t.name }
func (t *countingTool) Description() string { return "tracks concurrency" }
func (t *countingTool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	cur := t.current.Add(1)
	for {
		old := t.max.Load()
		if cur <= old || t.max.CompareAndSwap(old, cur) {
			break
		}
	}
	time.Sleep(25 * time.Millisecond)
	t.current.Add(-1)
	return map[string]any{"ok": true}, nil
}

func TestCancelRunningRun(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&releaseTool{name: "mock.release", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	w := newTestWorker(t, worker.Config{Concurrency: 1}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	runID, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.release"),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitForStatus(t, w, runID, model.StatusRunning)
	if err := w.Cancel(context.Background(), runID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	waitForStatus(t, w, runID, model.StatusCancelled)
	close(release)
}

func TestCancelQueuedRun(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&releaseTool{name: "mock.release", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	stepStore := newMemoryStepStore()
	w := newTestWorker(t, worker.Config{Concurrency: 1}, registry, newMemoryRunStore(), stepStore)
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	first, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.release"),
	})
	if err != nil {
		t.Fatalf("Submit first: %v", err)
	}
	waitForStatus(t, w, first, model.StatusRunning)

	queued, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.release"),
	})
	if err != nil {
		t.Fatalf("Submit queued: %v", err)
	}
	if err := w.Cancel(context.Background(), queued); err != nil {
		t.Fatalf("Cancel queued: %v", err)
	}
	waitForStatus(t, w, queued, model.StatusCancelled)

	close(release)
	waitForStatus(t, w, first, model.StatusSuccess)
	if status, _ := w.Status(context.Background(), queued); status != model.StatusCancelled {
		t.Errorf("queued run status = %q, want CANCELLED", status)
	}
	if got := stepStore.countByRun(queued); got != 0 {
		t.Errorf("cancelled queued run produced %d step runs, want 0", got)
	}
}

func TestCancelValidation(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.ok"})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	w := newTestWorker(t, worker.Config{}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	if err := w.Cancel(context.Background(), ""); err == nil {
		t.Error("Cancel with empty ID: got nil error")
	}
	if err := w.Cancel(context.Background(), "missing"); !errors.Is(err, repository.ErrNotFound) {
		t.Errorf("Cancel missing error = %v, want ErrNotFound", err)
	}

	runID, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID: "wf-1",
		Steps:      sampleSteps("mock.ok"),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitForStatus(t, w, runID, model.StatusSuccess)
	if err := w.Cancel(context.Background(), runID); !errors.Is(err, worker.ErrRunNotCancellable) {
		t.Errorf("Cancel terminal run error = %v, want ErrRunNotCancellable", err)
	}
}

func TestSubmitCarriesMaxExecutionTime(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.slow", Delay: 500 * time.Millisecond})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	w := newTestWorker(t, worker.Config{}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	runID, err := w.Submit(context.Background(), worker.SubmitRequest{
		WorkflowID:       "wf-1",
		Steps:            sampleSteps("mock.slow"),
		MaxExecutionTime: model.Duration(30 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitForStatus(t, w, runID, model.StatusFailed)
}
