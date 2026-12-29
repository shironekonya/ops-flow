package model

import "time"

// HealthReport is the persisted structured diagnosis report of one workflow
// run. Result is "passed" or "failed"; Report stores the full report document
// as JSON so the report can be queried through the execution detail API.
type HealthReport struct {
	RunID      string     `gorm:"column:run_id;primaryKey;type:text" json:"run_id"`
	WorkflowID string     `gorm:"column:workflow_id;type:text;not null" json:"workflow_id"`
	Result     string     `gorm:"column:result;type:text;not null" json:"result"`
	Healthy    bool       `gorm:"column:healthy;type:boolean;not null" json:"healthy"`
	Report     JSONObject `gorm:"column:report;type:jsonb;serializer:json;not null" json:"report"`
	CreatedAt  time.Time  `gorm:"column:created_at;type:timestamptz;not null" json:"created_at"`
}

// TableName returns the PostgreSQL table for HealthReport.
func (HealthReport) TableName() string { return "health_reports" }
