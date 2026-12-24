package executor_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"opsflow/internal/executor"
	"opsflow/internal/model"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
)

func TestNewStepExecutorRejectsNilRegistry(t *testing.T) {
	if _, err := executor.NewStepExecutor(nil); err == nil {
		t.Error("NewStepExecutor(nil): got nil error, want error")
	}
}

func TestStepExecutorExecute(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	tool := mock.New(mock.Config{
		Name:          "mock.echo",
		Output:        map[string]any{"echo": "ok"},
		RequiredInput: []string{"message"},
	})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	output, attempts, err := stepExec.Execute(context.Background(), model.Step{
		ID:      "s1",
		Type:    "mock.echo",
		Timeout: model.Duration(5 * time.Second),
	}, map[string]any{"message": "hello"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1", attempts)
	}
	if output["echo"] != "ok" {
		t.Errorf("output = %#v, want echo=ok", output)
	}
}

func TestStepExecutorTimeout(t *testing.T) {
	registry := tools.NewToolRegistry(0)
	tool := mock.New(mock.Config{Name: "mock.slow", Delay: 500 * time.Millisecond})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	_, attempts, err := stepExec.Execute(context.Background(), model.Step{
		ID:      "s1",
		Type:    "mock.slow",
		Timeout: model.Duration(20 * time.Millisecond),
	}, nil)
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1 (system failure without retry)", attempts)
	}
	if !errors.Is(err, tools.ErrTimeout) {
		t.Fatalf("Execute error = %v, want ErrTimeout", err)
	}
}

func TestStepExecutorWrapsToolError(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	tool := mock.New(mock.Config{Name: "mock.fail", Err: errors.New("boom")})
	if err := registry.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}

	_, _, err = stepExec.Execute(context.Background(), model.Step{ID: "s1", Type: "mock.fail"}, nil)
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) {
		t.Fatalf("Execute error = %v, want *ToolError in chain", err)
	}
	if toolErr.Category != tools.CategoryExecution {
		t.Errorf("Category = %q, want execution", toolErr.Category)
	}
}
