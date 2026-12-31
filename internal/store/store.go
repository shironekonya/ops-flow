// Package store persists tasks.
package store

import (
	"context"
	"errors"
	"time"

	"ops-platform/internal/task"
)

// ErrNotFound is returned when a task ID does not exist.
var ErrNotFound = errors.New("task not found")

// ErrNotClaimed is returned when a conditional update matched no row, e.g. a task
// that is no longer running.
var ErrNotClaimed = errors.New("task is not in the expected status")

// Filter narrows the result of List.
type Filter struct {
	Status task.Status
	Limit  int
}

// Finish carries the terminal state a worker writes back.
type Finish struct {
	ID         string
	Status     task.Status
	ExitCode   int
	Log        string
	Error      string
	FinishedAt time.Time
}

// Store is the persistence contract used by the API and the worker pool.
type Store interface {
	Create(ctx context.Context, t *task.Task) error
	Get(ctx context.Context, id string) (*task.Task, error)
	List(ctx context.Context, f Filter) ([]*task.Task, error)
	// Claim atomically moves a pending task to running and returns it.
	// ok is false when the task was already claimed or is not pending, which is
	// what keeps a task from being executed twice.
	Claim(ctx context.Context, id string, startedAt time.Time) (t *task.Task, ok bool, err error)
	// Finish writes the terminal state of a running task.
	Finish(ctx context.Context, f Finish) error
	// Fail marks a pending task as failed without executing it.
	Fail(ctx context.Context, id, msg string, at time.Time) error
}
