package task_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/task"
)

func TestNewID(t *testing.T) {
	pattern := regexp.MustCompile(`^task-[0-9a-f]{16}$`)
	seen := make(map[string]bool)
	for i := 0; i < 100; i++ {
		id, err := task.NewID()
		if err != nil {
			t.Fatalf("NewID: %v", err)
		}
		if !pattern.MatchString(id) {
			t.Fatalf("id %q does not match %s", id, pattern)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestStatusValid(t *testing.T) {
	for _, s := range []task.Status{task.StatusPending, task.StatusRunning, task.StatusSuccess, task.StatusFailed} {
		if !s.Valid() {
			t.Errorf("status %q should be valid", s)
		}
	}
	for _, s := range []task.Status{"", "done", "PENDING"} {
		if s.Valid() {
			t.Errorf("status %q should be invalid", s)
		}
	}
}

func newValidTask() *task.Task {
	return &task.Task{
		ID:        "task-0123456789abcdef",
		Name:      "pod 巡检",
		Type:      "shell",
		Command:   "echo",
		Args:      []string{"hi"},
		Status:    task.StatusPending,
		CreatedAt: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC),
	}
}

func TestValidate(t *testing.T) {
	if err := newValidTask().Validate(); err != nil {
		t.Fatalf("valid task rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*task.Task)
		want   string
	}{
		{"missing id", func(tk *task.Task) { tk.ID = "" }, "id is required"},
		{"missing name", func(tk *task.Task) { tk.Name = "" }, "name is required"},
		{"missing type", func(tk *task.Task) { tk.Type = "" }, "type is required"},
		{"missing command", func(tk *task.Task) { tk.Command = "" }, "command is required"},
		{"already running", func(tk *task.Task) { tk.Status = task.StatusRunning }, "must start as"},
		{"zero created_at", func(tk *task.Task) { tk.CreatedAt = time.Time{} }, "created_at is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tk := newValidTask()
			tc.mutate(tk)
			err := tk.Validate()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

func TestTaskJSONRoundTrip(t *testing.T) {
	original := newValidTask()
	started := original.CreatedAt.Add(time.Second)
	original.Status = task.StatusSuccess
	original.StartedAt = &started
	original.ExitCode = 2
	original.Log = "out\nerr"
	original.Error = "exit status 2"

	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"args":["hi"]`) {
		t.Fatalf("args not serialised as an array: %s", raw)
	}

	var decoded task.Task
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded.ID != original.ID || decoded.ExitCode != original.ExitCode || decoded.Log != original.Log {
		t.Fatalf("round trip mismatch: %+v", decoded)
	}
	if decoded.StartedAt == nil || !decoded.StartedAt.Equal(started) {
		t.Fatalf("started_at lost in round trip: %v", decoded.StartedAt)
	}
	if decoded.Status != task.StatusSuccess {
		t.Fatalf("status mismatch: %q", decoded.Status)
	}
}

func TestTaskJSONOmitsEmptyError(t *testing.T) {
	raw, err := json.Marshal(newValidTask())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"error"`) {
		t.Fatalf("empty error should be omitted: %s", raw)
	}
	if !strings.Contains(string(raw), `"finished_at":null`) {
		t.Fatalf("nil finished_at should serialise as null: %s", raw)
	}
}
