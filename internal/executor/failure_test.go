package executor_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"opsflow/internal/executor"
	"opsflow/internal/tools"
)

func TestClassifyError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want executor.FailureClass
	}{
		{"nil", nil, ""},
		{"canceled", context.Canceled, executor.FailureCancelled},
		{"wrapped canceled", errors.Join(errors.New("tool"), context.Canceled), executor.FailureCancelled},
		{"deadline exceeded", context.DeadlineExceeded, executor.FailureSystem},
		{"timeout tool error", &tools.ToolError{Category: tools.CategoryTimeout}, executor.FailureSystem},
		{"internal tool error", &tools.ToolError{Category: tools.CategoryInternal}, executor.FailureSystem},
		{"invalid input tool error", &tools.ToolError{Category: tools.CategoryInvalidInput}, executor.FailureBusiness},
		{"not found tool error", &tools.ToolError{Category: tools.CategoryNotFound}, executor.FailureBusiness},
		{"execution tool error", &tools.ToolError{Category: tools.CategoryExecution}, executor.FailureBusiness},
		{"unknown error", errors.New("unexpected"), executor.FailureBusiness},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := executor.ClassifyError(tc.err); got != tc.want {
				t.Errorf("ClassifyError(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestStepFailureSentinels(t *testing.T) {
	cause := errors.New("boom")
	base := &executor.StepFailure{Class: executor.FailureSystem, StepID: "s1", Attempts: 3, Err: cause}
	if !errors.Is(base, executor.ErrSystemFailure) {
		t.Error("StepFailure does not match ErrSystemFailure")
	}
	if errors.Is(base, executor.ErrBusinessFailure) || errors.Is(base, executor.ErrCancelledFailure) {
		t.Error("StepFailure matched an unrelated class")
	}
	if !errors.Is(base, cause) {
		t.Error("StepFailure does not unwrap to its cause")
	}
	if !strings.Contains(base.Error(), "3 attempt(s)") || !strings.Contains(base.Error(), "system") {
		t.Errorf("StepFailure.Error() = %q, want attempts and class", base.Error())
	}

	business := &executor.StepFailure{Class: executor.FailureBusiness, Err: cause}
	if !errors.Is(business, executor.ErrBusinessFailure) {
		t.Error("business StepFailure does not match ErrBusinessFailure")
	}
	cancelled := &executor.StepFailure{Class: executor.FailureCancelled, Err: cause}
	if !errors.Is(cancelled, executor.ErrCancelledFailure) {
		t.Error("cancelled StepFailure does not match ErrCancelledFailure")
	}
}
