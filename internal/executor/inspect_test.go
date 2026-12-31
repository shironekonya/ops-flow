package executor_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/task"
)

func TestInspectRunsRegisteredTool(t *testing.T) {
	h := executor.NewInspect(map[string]executor.InspectTool{
		"runtime_info": executor.RuntimeInfo,
	}, 5*time.Second, 4096)

	out := h.Execute(context.Background(), &task.Task{Type: "go_inspect", Command: "runtime_info"})
	if out.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0 (error: %s)", out.ExitCode, out.Error)
	}
	if !strings.Contains(out.Log, "go_version=") || !strings.Contains(out.Log, "goroutines=") {
		t.Fatalf("unexpected report: %q", out.Log)
	}
}

func TestInspectUnknownTool(t *testing.T) {
	h := executor.NewInspect(map[string]executor.InspectTool{}, time.Second, 0)
	out := h.Execute(context.Background(), &task.Task{Type: "go_inspect", Command: "nope"})
	if out.ExitCode != 1 {
		t.Fatalf("exit code = %d, want 1", out.ExitCode)
	}
	if !strings.Contains(out.Error, "unknown inspect tool") {
		t.Fatalf("unexpected error: %q", out.Error)
	}
}

func TestInspectToolError(t *testing.T) {
	h := executor.NewInspect(map[string]executor.InspectTool{
		"broken": func(context.Context) (string, error) {
			return "partial", errors.New("probe failed")
		},
	}, time.Second, 0)

	out := h.Execute(context.Background(), &task.Task{Type: "go_inspect", Command: "broken"})
	if out.ExitCode != 1 {
		t.Fatalf("exit code = %d, want 1", out.ExitCode)
	}
	if out.Error != "probe failed" {
		t.Fatalf("error = %q, want probe failed", out.Error)
	}
	if out.Log != "partial" {
		t.Fatalf("log = %q, want partial output kept", out.Log)
	}
}

func TestInspectTruncatesReport(t *testing.T) {
	h := executor.NewInspect(map[string]executor.InspectTool{
		"long": func(context.Context) (string, error) {
			return strings.Repeat("x", 500), nil
		},
	}, time.Second, 50)

	out := h.Execute(context.Background(), &task.Task{Type: "go_inspect", Command: "long"})
	if len(out.Log) >= 500 {
		t.Fatalf("log was not truncated, length %d", len(out.Log))
	}
	if !strings.Contains(out.Log, "truncated") {
		t.Fatalf("log should carry a truncation notice: %q", out.Log)
	}
}

func TestBuiltinToolsIncludesRuntimeInfo(t *testing.T) {
	tools := executor.BuiltinTools()
	if _, ok := tools["runtime_info"]; !ok {
		t.Fatalf("runtime_info tool missing: %v", tools)
	}
}
