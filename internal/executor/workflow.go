package executor

import (
	"context"
	"errors"
	"fmt"
	"time"

	"opsflow/internal/model"
)

// statusPersistTimeout bounds status updates made after cancellation.
const statusPersistTimeout = 5 * time.Second

// WorkflowRunStore is the persistence contract WorkflowExecutor needs.
// *repository.WorkflowRunRepository satisfies it.
type WorkflowRunStore interface {
	Create(ctx context.Context, run *model.WorkflowRun) error
	Update(ctx context.Context, run *model.WorkflowRun) error
}

// StepRunStore is the persistence contract WorkflowExecutor needs.
// *repository.StepRunRepository satisfies it.
type StepRunStore interface {
	Create(ctx context.Context, stepRun *model.StepRun) error
	Update(ctx context.Context, stepRun *model.StepRun) error
}

// ExecuteRequest holds the inputs for one workflow execution.
type ExecuteRequest struct {
	RunID            string
	WorkflowID       string
	Steps            []model.Step
	Input            map[string]any
	MaxExecutionTime model.Duration
}

// WorkflowExecutor runs a workflow's steps in order and persists execution records.
type WorkflowExecutor struct {
	steps     *StepExecutor
	runStore  WorkflowRunStore
	stepStore StepRunStore
}

// NewWorkflowExecutor creates a WorkflowExecutor.
func NewWorkflowExecutor(steps *StepExecutor, runStore WorkflowRunStore, stepStore StepRunStore) (*WorkflowExecutor, error) {
	if steps == nil {
		return nil, errors.New("step executor is nil")
	}
	if runStore == nil {
		return nil, errors.New("workflow run store is nil")
	}
	if stepStore == nil {
		return nil, errors.New("step run store is nil")
	}
	return &WorkflowExecutor{steps: steps, runStore: runStore, stepStore: stepStore}, nil
}

// Execute runs all steps sequentially, passing each step's output as the next
// step's input (merged with that step's Config). It returns nil on success, or
// the execution / persistence error on failure.
func (e *WorkflowExecutor) Execute(ctx context.Context, req ExecuteRequest) error {
	if req.RunID == "" {
		return errors.New("RunID is required")
	}
	if req.WorkflowID == "" {
		return errors.New("WorkflowID is required")
	}
	if len(req.Steps) == 0 {
		return errors.New("Steps must not be empty")
	}

	now := time.Now().UTC()
	run := &model.WorkflowRun{
		ID:               req.RunID,
		WorkflowID:       req.WorkflowID,
		Status:           model.StatusRunning,
		Steps:            req.Steps,
		Input:            model.JSONObject(req.Input),
		MaxExecutionTime: req.MaxExecutionTime,
		StartedAt:        &now,
		CreatedAt:        now,
	}
	if err := e.runStore.Create(ctx, run); err != nil {
		return fmt.Errorf("create workflow run %q: %w", req.RunID, err)
	}

	return e.executeSteps(ctx, run, req.Steps, req.Input)
}

// ExecuteExisting runs an already-persisted PENDING workflow run (typically
// submitted by the Worker) using the supplied steps snapshot. It transitions
// the run to RUNNING before executing and persists the terminal status.
func (e *WorkflowExecutor) ExecuteExisting(ctx context.Context, run *model.WorkflowRun, steps []model.Step) error {
	if run == nil {
		return errors.New("workflow run is nil")
	}
	if len(steps) == 0 {
		return errors.New("Steps must not be empty")
	}

	now := time.Now().UTC()
	run.Status = model.StatusRunning
	run.StartedAt = &now
	if err := e.runStore.Update(ctx, run); err != nil {
		return fmt.Errorf("update workflow run %q to running: %w", run.ID, err)
	}
	return e.executeSteps(ctx, run, steps, run.Input)
}

func (e *WorkflowExecutor) executeSteps(ctx context.Context, run *model.WorkflowRun, steps []model.Step, input map[string]any) error {
	// The workflow-level deadline bounds the whole run, including retries and
	// retry intervals. A non-positive value means no extra deadline.
	if run.MaxExecutionTime > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(run.MaxExecutionTime))
		defer cancel()
	}

	currentInput := copyMap(input)
	var failures []error
	for _, step := range steps {
		stepInput := mergeInput(currentInput, step.Config)
		stepRun := &model.StepRun{
			ID:     stepRunID(run.ID, step.ID),
			RunID:  run.ID,
			StepID: step.ID,
			Status: model.StatusPending,
			Input:  model.JSONObject(stepInput),
		}
		if err := e.stepStore.Create(ctx, stepRun); err != nil {
			return e.failRun(ctx, run, fmt.Errorf("create step run %q: %w", stepRun.ID, err))
		}

		started := time.Now().UTC()
		stepRun.Status = model.StatusRunning
		stepRun.StartedAt = &started
		if err := e.stepStore.Update(ctx, stepRun); err != nil {
			return e.failRun(ctx, run, fmt.Errorf("update step run %q to running: %w", stepRun.ID, err))
		}

		output, attempts, execErr := e.steps.Execute(ctx, step, stepInput)
		finished := time.Now().UTC()
		stepRun.FinishedAt = &finished
		stepRun.Attempts = attempts
		if execErr != nil {
			stepRun.Status = failureStatus(ctx)
			msg := execErr.Error()
			stepRun.Error = &msg
			stepRun.Output = model.JSONObject(output)
			updateErr := e.updateStepStatus(ctx, stepRun)
			failure := errors.Join(execErr, updateErr)
			// Cancellation always terminates the workflow, even with on_failure=skip.
			if step.OnFailure != model.FailurePolicySkip || ctx.Err() != nil {
				return e.failRun(ctx, run, failure)
			}
			// Skip: keep the failure in the record, do not advance currentInput,
			// and continue with the next step.
			failures = append(failures, failure)
			continue
		}

		stepRun.Status = model.StatusSuccess
		stepRun.Output = model.JSONObject(output)
		if err := e.updateStepStatus(ctx, stepRun); err != nil {
			return e.failRun(ctx, run, fmt.Errorf("update step run %q to success: %w", stepRun.ID, err))
		}
		currentInput = output
	}

	finished := time.Now().UTC()
	run.FinishedAt = &finished
	if len(failures) > 0 {
		run.Status = model.StatusFailed
		persistCtx, cancel := withPersistTimeout(ctx)
		defer cancel()
		updateErr := e.runStore.Update(persistCtx, run)
		return errors.Join(append(failures, updateErr)...)
	}
	run.Status = model.StatusSuccess
	if err := e.runStore.Update(ctx, run); err != nil {
		return fmt.Errorf("update workflow run %q to success: %w", run.ID, err)
	}
	return nil
}

// withPersistTimeout detaches status updates from a canceled or expired
// context so terminal states can still be written to the store.
func withPersistTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), statusPersistTimeout)
}

// updateStepStatus persists a step run's terminal status even when ctx was
// canceled, so execution records remain traceable.
func (e *WorkflowExecutor) updateStepStatus(ctx context.Context, stepRun *model.StepRun) error {
	persistCtx, cancel := withPersistTimeout(ctx)
	defer cancel()
	return e.stepStore.Update(persistCtx, stepRun)
}

func (e *WorkflowExecutor) failRun(ctx context.Context, run *model.WorkflowRun, cause error) error {
	finished := time.Now().UTC()
	run.Status = failureStatus(ctx)
	run.FinishedAt = &finished
	persistCtx, cancel := withPersistTimeout(ctx)
	defer cancel()
	updateErr := e.runStore.Update(persistCtx, run)
	return errors.Join(cause, updateErr)
}

func failureStatus(ctx context.Context) model.Status {
	if errors.Is(ctx.Err(), context.Canceled) {
		return model.StatusCancelled
	}
	return model.StatusFailed
}

func stepRunID(runID, stepID string) string {
	return runID + "/" + stepID
}

func copyMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func mergeInput(base map[string]any, config model.JSONObject) map[string]any {
	merged := copyMap(base)
	for k, v := range config {
		merged[k] = v
	}
	return merged
}
