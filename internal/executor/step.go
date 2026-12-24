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

// Execute runs one step and returns its output and the number of attempts made.
// Transient (system) failures are retried up to step.Retry times, waiting
// step.RetryInterval between attempts. Business failures and cancellations
// stop immediately. Each attempt gets its own step.Timeout deadline, stacked
// on the registry default timeout and the caller context (the tightest wins).
func (e *StepExecutor) Execute(ctx context.Context, step model.Step, input map[string]any) (map[string]any, int, error) {
	attempts := step.Retry + 1
	if attempts < 1 {
		attempts = 1
	}

	var lastErr error
	made := 0
	for attempt := 1; attempt <= attempts; attempt++ {
		made = attempt
		output, err := e.executeOnce(ctx, step, input)
		if err == nil {
			return output, made, nil
		}
		lastErr = err

		if ClassifyError(err) != FailureSystem || attempt == attempts {
			break
		}
		if waitErr := waitForRetry(ctx, step.RetryInterval); waitErr != nil {
			lastErr = errors.Join(lastErr, waitErr)
			break
		}
	}

	return nil, made, &StepFailure{
		Class:    ClassifyError(lastErr),
		StepID:   step.ID,
		Attempts: made,
		Err:      lastErr,
	}
}

func (e *StepExecutor) executeOnce(ctx context.Context, step model.Step, input map[string]any) (map[string]any, error) {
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

// waitForRetry waits for interval, aborting as soon as ctx is done.
func waitForRetry(ctx context.Context, interval model.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if interval <= 0 {
		return nil
	}
	timer := time.NewTimer(time.Duration(interval))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
