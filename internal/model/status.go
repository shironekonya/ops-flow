// Package model defines OpsFlow's core data structures and serialization rules.
package model

import (
	"database/sql/driver"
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

// Value implements driver.Valuer so GORM writes only valid statuses.
func (s Status) Value() (driver.Value, error) {
	if !s.IsValid() {
		return nil, fmt.Errorf("invalid status %q", s)
	}
	return string(s), nil
}

// Scan implements sql.Scanner so GORM reads only valid statuses.
func (s *Status) Scan(src any) error {
	var value string
	switch v := src.(type) {
	case string:
		value = v
	case []byte:
		value = string(v)
	default:
		return fmt.Errorf("status must be a string, got %T", src)
	}
	status := Status(value)
	if !status.IsValid() {
		return fmt.Errorf("invalid status %q", value)
	}
	*s = status
	return nil
}
