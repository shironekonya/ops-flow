// Package storetest provides an in-memory store.Store for tests.

// 提供一个内存中的任务存储实现，用于测试
// 包含创建任务、获取任务、获取任务列表、更新任务状态等方法
package storetest

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"ops-platform/internal/store"
	"ops-platform/internal/task"
)

// Fake is an in-memory implementation of store.Store with the same conditional
// update semantics as the PostgreSQL store.
type Fake struct {
	mu    sync.Mutex
	tasks map[string]*task.Task
}

// NewFake returns an empty in-memory store.
func NewFake() *Fake {
	return &Fake{tasks: make(map[string]*task.Task)}
}

// Create stores a copy of the task.
func (f *Fake) Create(_ context.Context, t *task.Task) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tasks[t.ID]; ok {
		return fmt.Errorf("task %s already exists", t.ID)
	}
	f.tasks[t.ID] = copyTask(t)
	return nil
}

// Get returns a copy of a task.
func (f *Fake) Get(_ context.Context, id string) (*task.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	return copyTask(t), nil
}

// List returns copies of the tasks matching the filter, newest first.
func (f *Fake) List(_ context.Context, filter store.Filter) ([]*task.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]*task.Task, 0, len(f.tasks))
	for _, t := range f.tasks {
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		out = append(out, copyTask(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })

	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

// Claim moves a pending task to running exactly once.
func (f *Fake) Claim(_ context.Context, id string, startedAt time.Time) (*task.Task, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[id]
	if !ok {
		return nil, false, store.ErrNotFound
	}
	if t.Status != task.StatusPending {
		return nil, false, nil
	}
	started := startedAt
	t.Status = task.StatusRunning
	t.StartedAt = &started
	return copyTask(t), true, nil
}

// Finish writes the terminal state of a running task.
func (f *Fake) Finish(_ context.Context, fin store.Finish) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[fin.ID]
	if !ok {
		return store.ErrNotFound
	}
	if t.Status != task.StatusRunning {
		return store.ErrNotClaimed
	}
	finished := fin.FinishedAt
	t.Status = fin.Status
	t.ExitCode = fin.ExitCode
	t.Log = fin.Log
	t.Error = fin.Error
	t.FinishedAt = &finished
	return nil
}

// Fail marks a pending task as failed without executing it.
func (f *Fake) Fail(_ context.Context, id, msg string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[id]
	if !ok {
		return store.ErrNotFound
	}
	if t.Status != task.StatusPending {
		return store.ErrNotClaimed
	}
	finished := at
	t.Status = task.StatusFailed
	t.Error = msg
	t.FinishedAt = &finished
	return nil
}

// Snapshot returns a copy of a task for assertions.
func (f *Fake) Snapshot(id string) (task.Task, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tasks[id]
	if !ok {
		return task.Task{}, false
	}
	return *copyTask(t), true
}

func copyTask(t *task.Task) *task.Task {
	c := *t
	c.Args = append([]string{}, t.Args...)
	if t.StartedAt != nil {
		v := *t.StartedAt
		c.StartedAt = &v
	}
	if t.FinishedAt != nil {
		v := *t.FinishedAt
		c.FinishedAt = &v
	}
	return &c
}
