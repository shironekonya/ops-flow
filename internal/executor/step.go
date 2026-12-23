// Package executor runs workflow steps sequentially and persists their records.
package executor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/tools"
)

// StepExecutor executes a single step through the ToolRegistry.
type StepExecutor struct {
	registry *tools.ToolRegistry
}

// NewStepExecutor creates a StepExecutor.
func NewStepExecutor(registry *tools.ToolRegistry) (*StepExecutor, error) {
	if registry == nil {
		return nil, errors.New("tool registry is nil")
	}
	return &StepExecutor{registry: registry}, nil
}

// Execute runs one step with its configured timeout stacked on ctx.
// The tighter deadline among the step timeout, registry default timeout, and
// caller context wins. Errors are wrapped so tools.ToolError remains inspectable
// through errors.As / errors.Is.
func (e *StepExecutor) Execute(ctx context.Context, step model.Step, input map[string]any) (map[string]any, error) {
	if step.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(step.Timeout))
		defer cancel()
	}

	output, err := e.registry.Execute(ctx, step.Type, input)
	if err != nil {
		return nil, fmt.Errorf("execute step %q (tool %q): %w", step.ID, step.Type, err)
	}
	return output, nil
}
