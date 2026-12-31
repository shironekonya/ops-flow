// Package task defines the task model shared by the API, the store and the workers.
package task

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// Status is the lifecycle state of a task. Transitions are one-way:
// pending -> running -> success | failed.
type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "running"
	StatusSuccess Status = "success"
	StatusFailed  Status = "failed"
)

// Valid reports whether s is a defined status value.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusRunning, StatusSuccess, StatusFailed:
		return true
	}
	return false
}

// Task is one execution request together with its final outcome.
type Task struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`    // "go_inspect" | "shell"
	Command    string     `json:"command"` // 脚本路径或巡检工具名
	Args       []string   `json:"args"`
	Status     Status     `json:"status"`
	ExitCode   int        `json:"exit_code"`
	Log        string     `json:"log"` // 合并 stdout/stderr，超长截断
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Error      string     `json:"error,omitempty"`
}

// NewID returns a new task ID in the form task-<16 hex chars>.
func NewID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate task id: %w", err)
	}
	return "task-" + hex.EncodeToString(buf[:]), nil
}

// Validate checks the fields required to persist a newly created task.
func (t *Task) Validate() error {
	if t.ID == "" {
		return errors.New("id is required")
	}
	if t.Name == "" {
		return errors.New("name is required")
	}
	if t.Type == "" {
		return errors.New("type is required")
	}
	if t.Command == "" {
		return errors.New("command is required")
	}
	if t.Status != StatusPending {
		return fmt.Errorf("new task must start as %q, got %q", StatusPending, t.Status)
	}
	if t.CreatedAt.IsZero() {
		return errors.New("created_at is required")
	}
	return nil
}
