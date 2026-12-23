package mock

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	tool := New(Config{})
	if tool.Name() != "mock.tool" {
		t.Errorf("Name() = %q, want mock.tool", tool.Name())
	}
	if tool.Description() != "mock tool for testing" {
		t.Errorf("Description() = %q", tool.Description())
	}
}

func TestValidateInput(t *testing.T) {
	tool := New(Config{RequiredInput: []string{"namespace", "name"}})

	if err := tool.ValidateInput(map[string]any{"namespace": "default", "name": "demo"}); err != nil {
		t.Fatalf("ValidateInput: %v", err)
	}
	if err := tool.ValidateInput(map[string]any{"namespace": "default"}); err == nil {
		t.Error("ValidateInput(missing name): got nil error, want error")
	}
}

func TestExecuteReturnsOutputCopy(t *testing.T) {
	output := map[string]any{"pods": 3}
	tool := New(Config{Output: output})

	got, err := tool.Execute(context.Background(), nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	got["pods"] = 99
	if output["pods"] != 3 {
		t.Errorf("Config.Output was mutated: %#v", output)
	}
}

func TestExecuteReturnsConfiguredError(t *testing.T) {
	want := errors.New("configured failure")
	tool := New(Config{Err: want})

	_, err := tool.Execute(context.Background(), nil)
	if !errors.Is(err, want) {
		t.Fatalf("Execute error = %v, want %v", err, want)
	}
}

func TestExecuteRespectsContextCancellation(t *testing.T) {
	tool := New(Config{Delay: 500 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := tool.Execute(ctx, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Execute error = %v, want DeadlineExceeded", err)
	}
}
