// Package worker runs queued tasks with a fixed-size goroutine pool.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/store"
	"ops-platform/internal/task"
)

// finishTimeout bounds the write-back of a terminal state, including during shutdown.
const finishTimeout = 5 * time.Second

// Pool takes task IDs from a buffered channel and executes them with N workers.
type Pool struct {
	store    store.Store
	registry *executor.Registry
	log      *slog.Logger
	size     int

	jobs chan string

	// base is the execution context for running tasks. It is detached from the
	// shutdown signal so in-flight tasks can finish; Cancel kills them on demand.
	base   context.Context
	cancel context.CancelFunc

	mu     sync.RWMutex
	closed bool

	wg sync.WaitGroup
}

// New builds a pool. size is the worker count, queueSize the channel buffer.
func New(st store.Store, registry *executor.Registry, size, queueSize int, log *slog.Logger) (*Pool, error) {
	if st == nil {
		return nil, errors.New("create worker pool: store is nil")
	}
	if registry == nil {
		return nil, errors.New("create worker pool: registry is nil")
	}
	if size < 1 {
		return nil, fmt.Errorf("create worker pool: workers must be at least 1, got %d", size)
	}
	if queueSize < 1 {
		return nil, fmt.Errorf("create worker pool: queue size must be at least 1, got %d", queueSize)
	}
	if log == nil {
		log = slog.Default()
	}

	base, cancel := context.WithCancel(context.Background())
	return &Pool{
		store:    st,
		registry: registry,
		log:      log,
		size:     size,
		jobs:     make(chan string, queueSize),
		base:     base,
		cancel:   cancel,
	}, nil
}

// Start launches the workers. Calling Start more than once is a no-op.
func (p *Pool) Start() {
	for i := 0; i < p.size; i++ {
		p.wg.Add(1)
		go p.loop()
	}
}

// Submit enqueues a task ID without blocking and reports whether it was accepted.
// A full queue returns false so the caller can reject the request instead of
// silently dropping a task.
func (p *Pool) Submit(id string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return false
	}
	select {
	case p.jobs <- id:
		return true
	default:
		return false
	}
}

// Close stops accepting new tasks and lets the workers drain the queue.
func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	close(p.jobs)
}

// Wait blocks until every worker has exited.
func (p *Pool) Wait() {
	p.wg.Wait()
}

// Cancel aborts the tasks still running, used when the shutdown grace period expires.
func (p *Pool) Cancel() {
	p.cancel()
}

func (p *Pool) loop() {
	defer p.wg.Done()
	for id := range p.jobs {
		p.run(id)
	}
}

func (p *Pool) run(id string) {
	t, ok, err := p.store.Claim(p.base, id, time.Now().UTC())
	if err != nil {
		p.log.Error("claim task failed", "task_id", id, "error", err)
		return
	}
	if !ok {
		p.log.Warn("task skipped, not pending anymore", "task_id", id)
		return
	}

	startedAt := time.Now()
	out := p.execute(t)
	finishedAt := time.Now().UTC()

	fin := store.Finish{
		ID:         t.ID,
		Status:     task.StatusSuccess,
		ExitCode:   out.ExitCode,
		Log:        out.Log,
		Result:     out.Data,
		FinishedAt: finishedAt,
	}
	if out.Error != "" {
		fin.Status = task.StatusFailed
		fin.Error = out.Error
	}

	// Write the result even if shutdown cancelled the execution context.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(p.base), finishTimeout)
	defer cancel()
	if err := p.store.Finish(ctx, fin); err != nil {
		p.log.Error("finish task failed", "task_id", t.ID, "error", err)
		return
	}

	p.log.Info("task finished",
		"task_id", t.ID,
		"type", t.Type,
		"status", fin.Status,
		"exit_code", fin.ExitCode,
		"duration_ms", finishedAt.Sub(startedAt).Milliseconds(),
	)
}

func (p *Pool) execute(t *task.Task) (out executor.Outcome) {
	handler, ok := p.registry.Lookup(t.Type)
	if !ok {
		return executor.Outcome{ExitCode: -1, Error: fmt.Sprintf("unknown task type %q", t.Type)}
	}

	defer func() {
		if r := recover(); r != nil {
			p.log.Error("handler panicked", "task_id", t.ID, "type", t.Type, "panic", r, "stack", string(debug.Stack()))
			out = executor.Outcome{ExitCode: -1, Error: fmt.Sprintf("handler panicked: %v", r)}
		}
	}()
	return handler.Execute(p.base, t)
}
