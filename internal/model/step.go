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
	ID         string     `gorm:"column:id;primaryKey;type:text" json:"id"`
	RunID      string     `gorm:"column:run_id;type:text;not null" json:"run_id"`
	StepID     string     `gorm:"column:step_id;type:text;not null" json:"step_id"`
	Status     Status     `gorm:"column:status;type:text;not null" json:"status"`
	Input      JSONObject `gorm:"column:input;type:jsonb;serializer:json" json:"input"`
	Output     JSONObject `gorm:"column:output;type:jsonb;serializer:json" json:"output"`
	Error      *string    `gorm:"column:error;type:text" json:"error"`
	StartedAt  *time.Time `gorm:"column:started_at;type:timestamptz" json:"started_at"`
	FinishedAt *time.Time `gorm:"column:finished_at;type:timestamptz" json:"finished_at"`
}

// TableName returns the PostgreSQL table for StepRun.
func (StepRun) TableName() string { return "step_runs" }
