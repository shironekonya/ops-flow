package model

import "time"

// Step is a single action inside a Workflow definition.
// ID is the logical step identifier used in YAML and in StepRun.StepID.
type Step struct {
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	Type    string     `json:"type"`
	Config  JSONObject `json:"config"`
	Retry   int        `json:"retry"`
	Timeout Duration   `json:"timeout"`
}

// StepRun is one execution of a Step inside a WorkflowRun.
// RunID associates the record with a WorkflowRun; StepID refers to Step.ID.
type StepRun struct {
	ID         string     `json:"id"`
	RunID      string     `json:"run_id"`
	StepID     string     `json:"step_id"`
	Status     Status     `json:"status"`
	Input      JSONObject `json:"input"`
	Output     JSONObject `json:"output"`
	Error      *string    `json:"error"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}
