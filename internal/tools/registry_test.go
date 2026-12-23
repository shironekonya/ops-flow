package tools_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
)

func TestRegisterAndLookup(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	echo := mock.New(mock.Config{
		Name:        "mock.echo",
		Description: "echo tool",
		Output:      map[string]any{"status": "ok"},
	})
	check := mock.New(mock.Config{Name: "mock.check"})

	if err := registry.Register(echo); err != nil {
		t.Fatalf("Register(echo): %v", err)
	}
	if err := registry.Register(check); err != nil {
		t.Fatalf("Register(check): %v", err)
	}

	got, err := registry.Get("mock.echo")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name() != "mock.echo" || got.Description() != "echo tool" {
		t.Errorf("unexpected tool: name=%q description=%q", got.Name(), got.Description())
	}

	names := registry.Names()
	if len(names) != 2 || names[0] != "mock.check" || names[1] != "mock.echo" {
		t.Errorf("Names() = %v, want sorted [mock.check mock.echo]", names)
	}

	if err := registry.Register(mock.New(mock.Config{Name: "mock.echo"})); !errors.Is(err, tools.ErrDuplicateTool) {
		t.Errorf("Register duplicate error = %v, want ErrDuplicateTool", err)
	}
	if err := registry.Register(nil); err == nil {
		t.Error("Register(nil): got nil error, want error")
	}
	if err := registry.Register(mock.New(mock.Config{Name: "  "})); err == nil {
		t.Error("Register(empty name): got nil error, want error")
	}
}

func TestGetNotFound(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	_, err := registry.Get("missing.tool")
	if !errors.Is(err, tools.ErrToolNotFound) {
		t.Fatalf("Get error = %v, want ErrToolNotFound", err)
	}
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("Get error = %T, want *ToolError", err)
	}
	if toolErr.Category != tools.CategoryNotFound {
		t.Errorf("Category = %q, want %q", toolErr.Category, tools.CategoryNotFound)
	}
}

func TestExecuteStandardResult(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	tool := mock.New(mock.Config{
		Name:          "mock.echo",
		Output:        map[string]any{"status": "ok", "count": 2},
		RequiredInput: []string{"namespace"},
	})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	output, err := registry.Execute(context.Background(), "mock.echo", map[string]any{"namespace": "default"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if output["status"] != "ok" || output["count"] != 2 {
		t.Fatalf("unexpected output: %#v", output)
	}
}

func TestExecuteInvalidInput(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	tool := mock.New(mock.Config{
		Name:          "mock.echo",
		RequiredInput: []string{"namespace"},
	})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	_, err := registry.Execute(context.Background(), "mock.echo", map[string]any{})
	if !errors.Is(err, tools.ErrInvalidInput) {
		t.Fatalf("Execute error = %v, want ErrInvalidInput", err)
	}
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("Execute error = %T, want *ToolError", err)
	}
	if toolErr.Category != tools.CategoryInvalidInput {
		t.Errorf("Category = %q, want %q", toolErr.Category, tools.CategoryInvalidInput)
	}
}

func TestExecuteTimeout(t *testing.T) {
	registry := tools.NewToolRegistry(20 * time.Millisecond)
	tool := mock.New(mock.Config{
		Name:  "mock.slow",
		Delay: 500 * time.Millisecond,
	})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	_, err := registry.Execute(context.Background(), "mock.slow", nil)
	if !errors.Is(err, tools.ErrTimeout) {
		t.Fatalf("Execute error = %v, want ErrTimeout", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Execute error = %v, expect underlying DeadlineExceeded", err)
	}
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("Execute error = %T, want *ToolError", err)
	}
	if toolErr.Category != tools.CategoryTimeout {
		t.Errorf("Category = %q, want %q", toolErr.Category, tools.CategoryTimeout)
	}
}

func TestExecuteCallerContextDeadline(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	tool := mock.New(mock.Config{Name: "mock.slow", Delay: 500 * time.Millisecond})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := registry.Execute(ctx, "mock.slow", nil)
	if !errors.Is(err, tools.ErrTimeout) {
		t.Fatalf("Execute error = %v, want ErrTimeout", err)
	}
}

func TestExecuteExecutionError(t *testing.T) {
	boom := errors.New("boom")
	registry := tools.NewToolRegistry(time.Second)
	tool := mock.New(mock.Config{Name: "mock.fail", Err: boom})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	_, err := registry.Execute(context.Background(), "mock.fail", nil)
	if !errors.Is(err, boom) {
		t.Errorf("Execute error = %v, want wrapped boom", err)
	}
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("Execute error = %T, want *ToolError", err)
	}
	if toolErr.Category != tools.CategoryExecution {
		t.Errorf("Category = %q, want %q", toolErr.Category, tools.CategoryExecution)
	}
	if !strings.Contains(toolErr.Error(), "mock.fail") {
		t.Errorf("Error() = %q, expect tool name", toolErr.Error())
	}
}

func TestExecutePreservesToolError(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	custom := &tools.ToolError{
		Category: tools.CategoryInternal,
		Message:  "custom failure",
	}
	tool := mock.New(mock.Config{Name: "mock.custom", Err: custom})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}

	_, err := registry.Execute(context.Background(), "mock.custom", nil)
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("Execute error = %T, want *ToolError", err)
	}
	if toolErr.Category != tools.CategoryInternal || toolErr.Tool != "mock.custom" {
		t.Errorf("unexpected ToolError: %#v", toolErr)
	}
}

func TestExecuteToolNotFound(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	_, err := registry.Execute(context.Background(), "missing.tool", nil)
	if !errors.Is(err, tools.ErrToolNotFound) {
		t.Fatalf("Execute error = %v, want ErrToolNotFound", err)
	}
}
