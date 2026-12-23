package tools

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ToolRegistry stores registered tools and provides unified execution.
type ToolRegistry struct {
	mu             sync.RWMutex
	tools          map[string]Tool
	defaultTimeout time.Duration
}

// NewToolRegistry creates a ToolRegistry. A non-positive defaultTimeout means
// no timeout is added by the registry; the caller's context deadline still applies.
func NewToolRegistry(defaultTimeout time.Duration) *ToolRegistry {
	return &ToolRegistry{
		tools:          make(map[string]Tool),
		defaultTimeout: defaultTimeout,
	}
}

// Register adds a tool to the registry.
func (r *ToolRegistry) Register(tool Tool) error {
	if tool == nil {
		return errors.New("tool is nil")
	}
	name := strings.TrimSpace(tool.Name())
	if name == "" {
		return errors.New("tool name is required")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[name]; exists {
		return fmt.Errorf("register tool %q: %w", name, ErrDuplicateTool)
	}
	r.tools[name] = tool
	return nil
}

// Get returns the tool registered under name.
func (r *ToolRegistry) Get(name string) (Tool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	tool, ok := r.tools[name]
	if !ok {
		return nil, &ToolError{
			Category: CategoryNotFound,
			Tool:     name,
			Message:  "tool is not registered",
			Err:      ErrToolNotFound,
		}
	}
	return tool, nil
}

// Names returns the registered tool names in sorted order.
func (r *ToolRegistry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Execute validates input, applies the default timeout, and runs the named tool.
func (r *ToolRegistry) Execute(ctx context.Context, name string, input map[string]any) (map[string]any, error) {
	tool, err := r.Get(name)
	if err != nil {
		return nil, err
	}

	if validator, ok := tool.(InputValidator); ok {
		if err := validator.ValidateInput(input); err != nil {
			return nil, &ToolError{
				Category: CategoryInvalidInput,
				Tool:     name,
				Message:  "input validation failed",
				Err:      err,
			}
		}
	}

	execCtx := ctx
	if r.defaultTimeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, r.defaultTimeout)
		defer cancel()
	}

	output, err := tool.Execute(execCtx, input)
	if err != nil {
		return nil, r.wrapExecutionError(name, execCtx, err)
	}
	return output, nil
}

func (r *ToolRegistry) wrapExecutionError(name string, ctx context.Context, err error) error {
	var toolErr *ToolError
	if errors.As(err, &toolErr) {
		if toolErr.Tool == "" {
			toolErr.Tool = name
		}
		return toolErr
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &ToolError{
			Category: CategoryTimeout,
			Tool:     name,
			Message:  "tool execution timed out",
			Err:      err,
		}
	}

	return &ToolError{
		Category: CategoryExecution,
		Tool:     name,
		Message:  "tool execution failed",
		Err:      err,
	}
}
