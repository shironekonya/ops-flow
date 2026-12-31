package executor_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/task"
)

type stubHandler struct {
	typ string
}

func (h stubHandler) Type() string { return h.typ }

func (h stubHandler) Execute(context.Context, *task.Task) executor.Outcome {
	return executor.Outcome{}
}

func TestRegistryRegisterAndLookup(t *testing.T) {
	reg := executor.NewRegistry()
	if err := reg.Register(stubHandler{typ: "shell"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := reg.Register(stubHandler{typ: "go_inspect"}); err != nil {
		t.Fatalf("register: %v", err)
	}

	if _, ok := reg.Lookup("shell"); !ok {
		t.Fatal("shell handler not found")
	}
	if _, ok := reg.Lookup("missing"); ok {
		t.Fatal("unexpected handler for unknown type")
	}

	types := reg.Types()
	if len(types) != 2 || types[0] != "go_inspect" || types[1] != "shell" {
		t.Fatalf("unexpected types: %v", types)
	}
}

func TestRegistryRejectsBadHandlers(t *testing.T) {
	reg := executor.NewRegistry()
	if err := reg.Register(nil); err == nil {
		t.Fatal("nil handler should be rejected")
	}
	if err := reg.Register(stubHandler{}); err == nil {
		t.Fatal("empty type should be rejected")
	}
	if err := reg.Register(stubHandler{typ: "shell"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := reg.Register(stubHandler{typ: "shell"}); err == nil {
		t.Fatal("duplicate type should be rejected")
	}
}

func TestShellSuccessMergesStdoutAndStderr(t *testing.T) {
	h := executor.Shell{Timeout: 5 * time.Second, MaxLogBytes: 4096}
	out := h.Execute(context.Background(), &task.Task{
		Type:    "shell",
		Command: "sh",
		Args:    []string{"-c", "echo stdout-line; echo stderr-line >&2"},
	})

	if out.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0 (log: %s)", out.ExitCode, out.Log)
	}
	if out.Error != "" {
		t.Fatalf("unexpected error: %s", out.Error)
	}
	if !strings.Contains(out.Log, "stdout-line") || !strings.Contains(out.Log, "stderr-line") {
		t.Fatalf("log should contain both streams: %q", out.Log)
	}
}

func TestShellFailureReportsExitCodeAndStderr(t *testing.T) {
	h := executor.Shell{Timeout: 5 * time.Second}
	out := h.Execute(context.Background(), &task.Task{
		Type:    "shell",
		Command: "sh",
		Args:    []string{"-c", "echo boom >&2; exit 7"},
	})

	if out.ExitCode != 7 {
		t.Fatalf("exit code = %d, want 7", out.ExitCode)
	}
	if out.Error == "" {
		t.Fatal("failure should carry an error message")
	}
	if !strings.Contains(out.Log, "boom") {
		t.Fatalf("log should contain stderr: %q", out.Log)
	}
}

func TestShellTimeout(t *testing.T) {
	h := executor.Shell{Timeout: 100 * time.Millisecond}
	start := time.Now()
	out := h.Execute(context.Background(), &task.Task{
		Type:    "shell",
		Command: "sh",
		Args:    []string{"-c", "sleep 5"},
	})
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout did not interrupt the command, took %s", elapsed)
	}
	if out.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", out.ExitCode)
	}
	if !strings.Contains(out.Error, "timed out") {
		t.Fatalf("error should mention the timeout: %q", out.Error)
	}
}

func TestShellCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	h := executor.Shell{Timeout: 5 * time.Second}
	out := h.Execute(ctx, &task.Task{Type: "shell", Command: "sh", Args: []string{"-c", "sleep 5"}})
	if out.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", out.ExitCode)
	}
	if !strings.Contains(out.Error, "canceled") {
		t.Fatalf("error should mention cancellation: %q", out.Error)
	}
}

func TestShellTruncatesLog(t *testing.T) {
	h := executor.Shell{Timeout: 5 * time.Second, MaxLogBytes: 32}
	out := h.Execute(context.Background(), &task.Task{
		Type:    "shell",
		Command: "sh",
		Args:    []string{"-c", `printf '%0200d' 0`},
	})

	if len(out.Log) >= 200 {
		t.Fatalf("log was not truncated, length %d", len(out.Log))
	}
	if !strings.Contains(out.Log, "truncated") {
		t.Fatalf("log should carry a truncation notice: %q", out.Log)
	}
}

func TestShellMissingBinary(t *testing.T) {
	h := executor.Shell{Timeout: 5 * time.Second}
	out := h.Execute(context.Background(), &task.Task{Type: "shell", Command: "definitely-not-a-real-binary-xyz"})
	if out.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", out.ExitCode)
	}
	if out.Error == "" {
		t.Fatal("missing binary should report an error")
	}
}
