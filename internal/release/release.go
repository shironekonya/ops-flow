// Package release orchestrates a sequence of tasks: build, deploy, verify, roll back.
package release

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ErrInvalid marks release definitions rejected before execution.
var ErrInvalid = errors.New("invalid release definition")

// Status is the lifecycle state of a release.
type Status string

const (
	StatusPending        Status = "pending"
	StatusRunning        Status = "running"
	StatusSuccess        Status = "success"
	StatusFailed         Status = "failed"
	StatusRollingBack    Status = "rolling_back"
	StatusRolledBack     Status = "rolled_back"
	StatusRollbackFailed Status = "rollback_failed"
)

// Valid reports whether s is a defined release status.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusSuccess, StatusFailed,
		StatusRollingBack, StatusRolledBack, StatusRollbackFailed:
		return true
	}
	return false
}

// StepSpec describes one child task of a release.
type StepSpec struct {
	Name    string            `json:"name,omitempty"`
	Type    string            `json:"type"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
}

// Release is one ordered execution of steps plus optional rollback steps.
type Release struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Status     Status     `json:"status"`
	Steps      []StepSpec `json:"steps"`
	Rollback   []StepSpec `json:"rollback,omitempty"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

// NewID returns a release ID in the form rel-<16 hex chars>.
func NewID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate release id: %w", err)
	}
	return "rel-" + hex.EncodeToString(buf[:]), nil
}
