package executor

import (
	"context"
	"errors"
	"fmt"

	"opsflow/internal/tools"
)

// FailureClass distinguishes deterministic business failures from transient
// system failures and cancellations. Only system failures are retried.
type FailureClass string

const (
	FailureBusiness  FailureClass = "business"
	FailureSystem    FailureClass = "system"
	FailureCancelled FailureClass = "cancelled"
)

// Sentinel errors let callers inspect a failure class with errors.Is.
var (
	ErrBusinessFailure  = errors.New("business failure")
	ErrSystemFailure    = errors.New("system failure")
	ErrCancelledFailure = errors.New("execution cancelled")
)

// ClassifyError maps err to a FailureClass. Errors of unknown origin are
// treated as business failures: retrying an operation whose nature is unclear
// risks repeating a side effect, so the conservative choice wins.
func ClassifyError(err error) FailureClass {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return FailureCancelled
	}
	var toolErr *tools.ToolError
	if errors.As(err, &toolErr) {
		switch toolErr.Category {
		case tools.CategoryTimeout, tools.CategoryInternal:
			return FailureSystem
		default:
			return FailureBusiness
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return FailureSystem
	}
	return FailureBusiness
}

// StepFailure is returned when a step exhausts its attempts. It keeps the
// failure class and attempt count available to the execution records.
type StepFailure struct {
	Class    FailureClass
	StepID   string
	Attempts int
	Err      error
}

func (e *StepFailure) Error() string {
	return fmt.Sprintf("step %q failed after %d attempt(s) (%s): %v", e.StepID, e.Attempts, e.Class, e.Err)
}

// Unwrap exposes the underlying error to errors.Is and errors.As.
func (e *StepFailure) Unwrap() error { return e.Err }

// Is maps the failure class to sentinel errors.
func (e *StepFailure) Is(target error) bool {
	switch target {
	case ErrBusinessFailure:
		return e.Class == FailureBusiness
	case ErrSystemFailure:
		return e.Class == FailureSystem
	case ErrCancelledFailure:
		return e.Class == FailureCancelled
	default:
		return false
	}
}
