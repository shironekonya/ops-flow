// Package model defines OpsFlow's core data structures and serialization rules.
package model

import (
	"encoding/json"
	"fmt"
)

// Status is the shared lifecycle state for workflow runs and step runs.
type Status string

const (
	StatusPending         Status = "PENDING"
	StatusRunning         Status = "RUNNING"
	StatusSuccess         Status = "SUCCESS"
	StatusFailed          Status = "FAILED"
	StatusWaitingApproval Status = "WAITING_APPROVAL"
	StatusCancelled       Status = "CANCELLED"
)

// IsValid reports whether s is one of the defined statuses.
func (s Status) IsValid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusSuccess, StatusFailed, StatusWaitingApproval, StatusCancelled:
		return true
	default:
		return false
	}
}

// String returns the canonical uppercase status value.
func (s Status) String() string {
	return string(s)
}

// MarshalJSON rejects undefined statuses instead of emitting them.
func (s Status) MarshalJSON() ([]byte, error) {
	if !s.IsValid() {
		return nil, fmt.Errorf("invalid status %q", s)
	}
	return json.Marshal(string(s))
}

// UnmarshalJSON accepts only the canonical uppercase status values.
func (s *Status) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("status must be a JSON string: %w", err)
	}
	status := Status(value)
	if !status.IsValid() {
		return fmt.Errorf("invalid status %q", value)
	}
	*s = status
	return nil
}
