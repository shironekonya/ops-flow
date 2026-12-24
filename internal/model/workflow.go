package model

import "time"

// Workflow is a reusable, ordered definition of steps.
// Steps are embedded in the workflow definition; Phase 1.3 persists them as a
// JSONB column instead of a standalone steps table.
type Workflow struct {
	ID               string    `gorm:"column:id;primaryKey;type:text" json:"id"`
	Name             string    `gorm:"column:name;type:text;not null" json:"name"`
	Description      string    `gorm:"column:description;type:text;not null" json:"description"`
	Version          int       `gorm:"column:version;type:integer;not null" json:"version"`
	Enabled          bool      `gorm:"column:enabled;type:boolean;not null" json:"enabled"`
	Steps            []Step    `gorm:"column:steps;type:jsonb;not null;serializer:json" json:"steps"`
	MaxExecutionTime Duration  `gorm:"column:max_execution_time;type:bigint;not null" json:"max_execution_time"`
	CreatedAt        time.Time `gorm:"column:created_at;type:timestamptz;not null" json:"created_at"`
	UpdatedAt        time.Time `gorm:"column:updated_at;type:timestamptz;not null" json:"updated_at"`
}

// TableName returns the PostgreSQL table for Workflow.
func (Workflow) TableName() string { return "workflows" }

// WorkflowRun is one execution of a Workflow.
// WorkflowID associates the run with its Workflow definition.
// Steps and Input are a snapshot of the execution payload so a queued run can
// be recovered after a process restart without relying on in-memory channels.
type WorkflowRun struct {
	ID               string     `gorm:"column:id;primaryKey;type:text" json:"id"`
	WorkflowID       string     `gorm:"column:workflow_id;type:text;not null" json:"workflow_id"`
	Status           Status     `gorm:"column:status;type:text;not null" json:"status"`
	Steps            []Step     `gorm:"column:steps;type:jsonb;serializer:json" json:"steps"`
	Input            JSONObject `gorm:"column:input;type:jsonb;serializer:json" json:"input"`
	MaxExecutionTime Duration   `gorm:"column:max_execution_time;type:bigint;not null" json:"max_execution_time"`
	StartedAt        *time.Time `gorm:"column:started_at;type:timestamptz" json:"started_at"`
	FinishedAt       *time.Time `gorm:"column:finished_at;type:timestamptz" json:"finished_at"`
	CreatedAt        time.Time  `gorm:"column:created_at;type:timestamptz;not null" json:"created_at"`
}

// TableName returns the PostgreSQL table for WorkflowRun.
func (WorkflowRun) TableName() string { return "workflow_runs" }
