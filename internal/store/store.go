// Package store persists tasks and releases.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"ops-platform/internal/task"
)

// ErrNotFound is returned when a task or release ID does not exist.
var ErrNotFound = errors.New("not found")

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
	Result     map[string]string
	FinishedAt time.Time
}

// ReleaseRecord is the persisted form of a release. Step specs stay raw JSON so the
// store does not depend on the release domain package.
type ReleaseRecord struct {
	ID         string
	Name       string
	Status     string
	Steps      json.RawMessage
	Rollback   json.RawMessage
	Error      string
	CreatedAt  time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// ReleaseUpdate is the mutable part of a release.
type ReleaseUpdate struct {
	ID         string
	Status     string
	Error      string
	StartedAt  *time.Time
	FinishedAt *time.Time
}

// ReleaseFilter narrows the result of ListReleases.
type ReleaseFilter struct {
	Status string
	Limit  int
}

// Store is the persistence contract used by the API, workers and the release service.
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

	CreateRelease(ctx context.Context, r ReleaseRecord) error
	GetRelease(ctx context.Context, id string) (ReleaseRecord, error)
	// ListReleases returns releases newest first, optionally filtered by status.
	ListReleases(ctx context.Context, f ReleaseFilter) ([]ReleaseRecord, error)
	UpdateRelease(ctx context.Context, u ReleaseUpdate) error
	// ListReleaseTasks returns the child tasks of a release ordered by kind and position.
	ListReleaseTasks(ctx context.Context, releaseID string) ([]*task.Task, error)
}
