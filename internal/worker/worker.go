// Package worker submits and consumes asynchronous workflow runs.
package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/repository"
)

var (
	ErrDuplicateRun      = errors.New("workflow run already exists")
	ErrWorkerStopped     = errors.New("worker is stopped")
	ErrNotStarted        = errors.New("worker is not started")
	ErrRunNotCancellable = errors.New("workflow run is not cancellable")
)

// RunStore is the persistence contract Worker needs.
// *repository.WorkflowRunRepository satisfies it.
type RunStore interface {
	Create(ctx context.Context, run *model.WorkflowRun) error
	GetByID(ctx context.Context, id string) (*model.WorkflowRun, error)
	Update(ctx context.Context, run *model.WorkflowRun) error
	ListByStatus(ctx context.Context, status model.Status) ([]model.WorkflowRun, error)
}

// Config configures Worker concurrency and queue capacity.
type Config struct {
	Concurrency int
	QueueSize   int
	Logger      *slog.Logger
	// Observer is notified after a run reaches a terminal state. It is optional.
	Observer RunObserver
}

// RunObserver receives terminal run IDs. Implementations are expected to bound
// their own work with ctx and must not assume the run context is still alive.
type RunObserver interface {
	RunFinished(ctx context.Context, runID string)
}

// observerTimeout bounds synchronous work done by the observer callback; it is
// detached from the run context so terminal reports can still be recorded
// during shutdown.
const observerTimeout = 10 * time.Second

func (c Config) withDefaults() Config {
	if c.Concurrency <= 0 {
		c.Concurrency = 1
	}
	if c.QueueSize <= 0 {
		c.QueueSize = c.Concurrency * 16
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return c
}

// SubmitRequest carries the payload for a new workflow run.
type SubmitRequest struct {
	RunID            string // optional; generated when empty
	WorkflowID       string
	Steps            []model.Step
	Input            model.JSONObject
	MaxExecutionTime model.Duration
}

// Worker submits workflow runs to a persistent store and executes them in the
// background. The channel is only an in-process notification; all run state is
// stored in RunStore so runs survive restarts.
type Worker struct {
	cfg      Config
	store    RunStore
	executor *executor.WorkflowExecutor

	queue  chan string
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	started  bool
	stopped  bool
	inflight map[string]struct{}
	running  map[string]context.CancelFunc
	wg       sync.WaitGroup
}

// New creates a Worker. Call Start before submitting runs.
func New(cfg Config, store RunStore, exec *executor.WorkflowExecutor) (*Worker, error) {
	if store == nil {
		return nil, errors.New("run store is nil")
	}
	if exec == nil {
		return nil, errors.New("workflow executor is nil")
	}
	cfg = cfg.withDefaults()
	ctx, cancel := context.WithCancel(context.Background())
	return &Worker{
		cfg:      cfg,
		store:    store,
		executor: exec,
		queue:    make(chan string, cfg.QueueSize),
		ctx:      ctx,
		cancel:   cancel,
		inflight: make(map[string]struct{}),
		running:  make(map[string]context.CancelFunc),
	}, nil
}

// Start recovers unfinished runs from the store and launches consumer goroutines.
func (w *Worker) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return ErrWorkerStopped
	}
	if w.started {
		w.mu.Unlock()
		return errors.New("worker already started")
	}
	w.started = true
	w.mu.Unlock()

	if err := w.recover(ctx); err != nil {
		return err
	}

	for i := 0; i < w.cfg.Concurrency; i++ {
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.consume()
		}()
	}
	w.cfg.Logger.Info("worker started", "concurrency", w.cfg.Concurrency, "queue_size", w.cfg.QueueSize)
	return nil
}

// recover re-enqueues PENDING runs and marks interrupted RUNNING runs as FAILED.
func (w *Worker) recover(ctx context.Context) error {
	pending, err := w.store.ListByStatus(ctx, model.StatusPending)
	if err != nil {
		return fmt.Errorf("recover pending runs: %w", err)
	}
	for _, run := range pending {
		if err := w.enqueue(ctx, run.ID); err != nil {
			return fmt.Errorf("recover run %q: %w", run.ID, err)
		}
	}
	w.cfg.Logger.Info("recovered pending runs", "count", len(pending))

	running, err := w.store.ListByStatus(ctx, model.StatusRunning)
	if err != nil {
		return fmt.Errorf("recover running runs: %w", err)
	}
	now := time.Now().UTC()
	for i := range running {
		running[i].Status = model.StatusFailed
		running[i].FinishedAt = &now
		if err := w.store.Update(ctx, &running[i]); err != nil {
			return fmt.Errorf("mark interrupted run %q failed: %w", running[i].ID, err)
		}
	}
	if len(running) > 0 {
		w.cfg.Logger.Warn("marked interrupted runs as failed", "count", len(running))
	}
	return nil
}

// Submit persists a PENDING run and enqueues it, returning the Run ID
// immediately without waiting for execution.
func (w *Worker) Submit(ctx context.Context, req SubmitRequest) (string, error) {
	w.mu.Lock()
	stopped := w.stopped
	started := w.started
	w.mu.Unlock()
	if stopped {
		return "", ErrWorkerStopped
	}
	if !started {
		return "", ErrNotStarted
	}
	if req.WorkflowID == "" {
		return "", errors.New("WorkflowID is required")
	}
	if len(req.Steps) == 0 {
		return "", errors.New("Steps must not be empty")
	}

	runID := req.RunID
	if runID == "" {
		var err error
		runID, err = newRunID()
		if err != nil {
			return "", err
		}
	}

	if _, err := w.store.GetByID(ctx, runID); err == nil {
		return "", fmt.Errorf("submit run %q: %w", runID, ErrDuplicateRun)
	} else if !errors.Is(err, repository.ErrNotFound) {
		return "", fmt.Errorf("check duplicate run %q: %w", runID, err)
	}

	now := time.Now().UTC()
	run := &model.WorkflowRun{
		ID:               runID,
		WorkflowID:       req.WorkflowID,
		Status:           model.StatusPending,
		Steps:            req.Steps,
		Input:            req.Input,
		MaxExecutionTime: req.MaxExecutionTime,
		CreatedAt:        now,
	}
	if err := w.store.Create(ctx, run); err != nil {
		return "", fmt.Errorf("create workflow run %q: %w", runID, err)
	}

	if err := w.enqueue(ctx, runID); err != nil {
		return "", err
	}
	return runID, nil
}

// Status returns the persisted status of a run.
func (w *Worker) Status(ctx context.Context, runID string) (model.Status, error) {
	if runID == "" {
		return "", errors.New("run ID is required")
	}
	run, err := w.store.GetByID(ctx, runID)
	if err != nil {
		return "", err
	}
	return run.Status, nil
}

// Cancel stops one PENDING or RUNNING run. A run already being executed is
// canceled through its context (the executor persists CANCELLED); a queued run
// is marked CANCELLED so the consumer skips it.
func (w *Worker) Cancel(ctx context.Context, runID string) error {
	if runID == "" {
		return errors.New("run ID is required")
	}
	run, err := w.store.GetByID(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status != model.StatusPending && run.Status != model.StatusRunning {
		return fmt.Errorf("cancel run %q (status %s): %w", runID, run.Status, ErrRunNotCancellable)
	}

	w.mu.Lock()
	cancel, executing := w.running[runID]
	w.mu.Unlock()
	if executing {
		cancel()
		return nil
	}

	now := time.Now().UTC()
	run.Status = model.StatusCancelled
	run.FinishedAt = &now
	if err := w.store.Update(ctx, run); err != nil {
		return fmt.Errorf("cancel queued run %q: %w", runID, err)
	}

	// Close the race where a consumer started between GetByID and Update.
	w.mu.Lock()
	cancel, executing = w.running[runID]
	w.mu.Unlock()
	if executing {
		// The consumer will observe the terminal state after its execution
		// context is canceled, so the observer is notified there.
		cancel()
		return nil
	}
	w.notifyFinished(runID)
	return nil
}

// Stop cancels in-flight work and waits for consumers to exit, bounded by ctx.
func (w *Worker) Stop(ctx context.Context) error {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return nil
	}
	w.stopped = true
	w.mu.Unlock()

	w.cancel()
	done := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		w.cfg.Logger.Info("worker stopped")
		return nil
	case <-ctx.Done():
		return fmt.Errorf("stop worker: %w", ctx.Err())
	}
}

func (w *Worker) enqueue(ctx context.Context, runID string) error {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return ErrWorkerStopped
	}
	if _, exists := w.inflight[runID]; exists {
		w.mu.Unlock()
		return fmt.Errorf("enqueue run %q: %w", runID, ErrDuplicateRun)
	}
	w.inflight[runID] = struct{}{}
	w.mu.Unlock()

	select {
	case w.queue <- runID:
		return nil
	case <-w.ctx.Done():
		w.removeInflight(runID)
		return ErrWorkerStopped
	case <-ctx.Done():
		w.removeInflight(runID)
		return ctx.Err()
	}
}

func (w *Worker) consume() {
	for {
		select {
		case <-w.ctx.Done():
			return
		case runID := <-w.queue:
			w.process(runID)
		}
	}
}

func (w *Worker) process(runID string) {
	defer w.removeInflight(runID)
	if w.ctx.Err() != nil {
		return
	}

	run, err := w.store.GetByID(w.ctx, runID)
	if err != nil {
		w.cfg.Logger.Error("load queued run", "run_id", runID, "error", err)
		return
	}
	// Duplicate protection: only PENDING runs are executed.
	if run.Status != model.StatusPending {
		return
	}
	if len(run.Steps) == 0 {
		w.cfg.Logger.Error("queued run has no steps", "run_id", runID)
		return
	}

	runCtx, cancel := context.WithCancel(w.ctx)
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		cancel()
		return
	}
	w.running[runID] = cancel
	w.mu.Unlock()
	defer func() {
		cancel()
		w.mu.Lock()
		delete(w.running, runID)
		w.mu.Unlock()
	}()

	if err := w.executor.ExecuteExisting(runCtx, run, run.Steps); err != nil {
		w.cfg.Logger.Error("execute workflow run", "run_id", runID, "error", err)
	}
	w.notifyFinished(runID)
}

// notifyFinished invokes the optional run observer with a fresh bounded
// context so a canceled run context never prevents report persistence.
func (w *Worker) notifyFinished(runID string) {
	if w.cfg.Observer == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), observerTimeout)
	defer cancel()
	w.cfg.Observer.RunFinished(ctx, runID)
}

func (w *Worker) removeInflight(runID string) {
	w.mu.Lock()
	delete(w.inflight, runID)
	w.mu.Unlock()
}

func newRunID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate run id: %w", err)
	}
	return "run-" + hex.EncodeToString(b[:]), nil
}
