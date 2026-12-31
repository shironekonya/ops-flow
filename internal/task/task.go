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
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Type            string            `json:"type"`    // "go_inspect" | "shell" | "jenkins_build" | "k8s_deploy" | "prometheus_verify"
	Command         string            `json:"command"` // 脚本路径、巡检工具名、Jenkins job、PromQL
	Args            []string          `json:"args"`
	Params          map[string]string `json:"params,omitempty"`
	Status          Status            `json:"status"`
	ExitCode        int               `json:"exit_code"`
	Log             string            `json:"log"`              // 合并 stdout/stderr，超长截断
	Result          map[string]string `json:"result,omitempty"` // 执行器返回的结构化结果，回滚依赖它
	ReleaseID       string            `json:"release_id,omitempty"`
	ReleaseKind     string            `json:"release_kind,omitempty"`     // "step" | "rollback"
	ReleasePosition int               `json:"release_position,omitempty"` // 在所属类型内的序号，从 0 开始
	CreatedAt       time.Time         `json:"created_at"`
	StartedAt       *time.Time        `json:"started_at"`
	FinishedAt      *time.Time        `json:"finished_at"`
	Error           string            `json:"error,omitempty"`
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
	if t.Command == "" && len(t.Params) == 0 {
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
