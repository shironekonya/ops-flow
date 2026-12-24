package model

import (
	"encoding/json"
	"fmt"
	"time"
)

// FailurePolicy controls what the executor does when a step fails.
type FailurePolicy string

const (
	// FailurePolicyFail stops the workflow on failure (default).
	FailurePolicyFail FailurePolicy = "fail"
	// FailurePolicySkip records the failure and continues with the next step.
	FailurePolicySkip FailurePolicy = "skip"
)

// IsValid reports whether p is a defined failure policy or the unset value.
func (p FailurePolicy) IsValid() bool {
	return p == "" || p == FailurePolicyFail || p == FailurePolicySkip
}

// MarshalJSON rejects undefined policies. The empty value means "use default".
func (p FailurePolicy) MarshalJSON() ([]byte, error) {
	if !p.IsValid() {
		return nil, fmt.Errorf("invalid failure policy %q", string(p))
	}
	return json.Marshal(string(p))
}

// UnmarshalJSON accepts "fail", "skip", or an empty value.
func (p *FailurePolicy) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	policy := FailurePolicy(value)
	if !policy.IsValid() {
		return fmt.Errorf("invalid failure policy %q", value)
	}
	*p = policy
	return nil
}

// Step is a single action inside a Workflow definition.
// ID is the logical step identifier used in YAML and in StepRun.StepID.
type Step struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Type          string        `json:"type"`
	Config        JSONObject    `json:"config"`
	Retry         int           `json:"retry"`
	RetryInterval Duration      `json:"retry_interval"`
	OnFailure     FailurePolicy `json:"on_failure"`
	Timeout       Duration      `json:"timeout"`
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
	Attempts   int        `gorm:"column:attempts;type:integer;not null" json:"attempts"`
	StartedAt  *time.Time `gorm:"column:started_at;type:timestamptz" json:"started_at"`
	FinishedAt *time.Time `gorm:"column:finished_at;type:timestamptz" json:"finished_at"`
}

// TableName returns the PostgreSQL table for StepRun.
func (StepRun) TableName() string { return "step_runs" }
