// Package executor runs the work behind a task.
package executor

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"ops-platform/internal/task"
)

// Outcome is what a handler reports back to the worker.
type Outcome struct {
	ExitCode int
	Log      string
	// Data 是结构化结果，会落库到任务 result，供编排/回滚使用。
	Data map[string]string
	// Error 非空表示任务失败，worker 会把它写入任务状态。
	Error string
}

// Handler executes one task type.
type Handler interface {
	Type() string
	Execute(ctx context.Context, t *task.Task) Outcome
}

// Registry dispatches tasks to handlers by task type.
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{handlers: make(map[string]Handler)}
}

// Register adds a handler. Duplicate or empty types are rejected.
func (r *Registry) Register(h Handler) error {
	if h == nil {
		return fmt.Errorf("register handler: handler is nil")
	}
	typ := h.Type()
	if typ == "" {
		return fmt.Errorf("register handler: type is empty")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.handlers[typ]; ok {
		return fmt.Errorf("register handler: type %q already registered", typ)
	}
	r.handlers[typ] = h
	return nil
}

// Lookup returns the handler for a task type.
func (r *Registry) Lookup(typ string) (Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[typ]
	return h, ok
}

// Types returns the registered task types in sorted order.
func (r *Registry) Types() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.handlers))
	for typ := range r.handlers {
		out = append(out, typ)
	}
	sort.Strings(out)
	return out
}
