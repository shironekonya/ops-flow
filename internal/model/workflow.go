package model

import "time"

// Workflow is a reusable, ordered definition of steps.
// Steps are embedded in the workflow definition; Phase 1.2 does not define a
// standalone steps table because Phase 1.3 only requires Workflow, WorkflowRun,
// and StepRun repositories.
type Workflow struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Version     int       `json:"version"`
	Enabled     bool      `json:"enabled"`
	Steps       []Step    `json:"steps"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// WorkflowRun is one execution of a Workflow.
// WorkflowID associates the run with its Workflow definition.
type WorkflowRun struct {
	ID         string     `json:"id"`
	WorkflowID string     `json:"workflow_id"`
	Status     Status     `json:"status"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	CreatedAt  time.Time  `json:"created_at"`
}
