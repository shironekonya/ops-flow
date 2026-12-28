package model

import (
	"fmt"
	"strings"
	"time"
)

// ReleaseEvent is a Jenkins publish event used to trigger an OpsFlow workflow.
// DedupKey is the primary key and guarantees at-most-one workflow run per build.
type ReleaseEvent struct {
	DedupKey    string    `gorm:"column:dedup_key;primaryKey;type:text" json:"dedup_key"`
	JobName     string    `gorm:"column:job_name;type:text;not null" json:"job_name"`
	BuildNumber int       `gorm:"column:build_number;type:integer;not null" json:"build_number"`
	Application string    `gorm:"column:application;type:text;not null" json:"application"`
	Environment string    `gorm:"column:environment;type:text;not null" json:"environment"`
	Status      string    `gorm:"column:status;type:text;not null" json:"status"`
	BuildURL    string    `gorm:"column:build_url;type:text;not null" json:"build_url"`
	WorkflowID  string    `gorm:"column:workflow_id;type:text;not null" json:"workflow_id"`
	RunID       string    `gorm:"column:run_id;type:text;not null" json:"run_id"`
	CreatedAt   time.Time `gorm:"column:created_at;type:timestamptz;not null" json:"created_at"`
}

// ReleaseDedupKey returns the deterministic idempotency key for one Jenkins
// build. Repeated webhooks for the same job and build number map to the same key.
func ReleaseDedupKey(jobName string, buildNumber int) string {
	return fmt.Sprintf("jenkins:%s:%d", strings.TrimSpace(jobName), buildNumber)
}

// Input returns the workflow run input snapshot for this release event.
func (e ReleaseEvent) Input() JSONObject {
	return JSONObject{
		"job_name":     e.JobName,
		"build_number": e.BuildNumber,
		"application":  e.Application,
		"environment":  e.Environment,
		"status":       e.Status,
		"build_url":    e.BuildURL,
		"dedup_key":    e.DedupKey,
	}
}
