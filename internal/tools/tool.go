// Package tools defines OpsFlow's unified tool interface, error structure, and registry.
package tools

import (
	"context"
	"errors"
	"fmt"
)

// Tool is the unified interface that every OpsFlow tool implements.
type Tool interface {
	Name() string
	Description() string
	Execute(ctx context.Context, input map[string]any) (map[string]any, error)
}

// InputValidator is an optional interface implemented by tools that validate
// their input before execution. The registry calls it when present.
type InputValidator interface {
	ValidateInput(input map[string]any) error
}

// ErrorCategory classifies tool failures.
type ErrorCategory string

const (
	CategoryInvalidInput ErrorCategory = "invalid_input"
	CategoryNotFound     ErrorCategory = "not_found"
	CategoryTimeout      ErrorCategory = "timeout"
	CategoryExecution    ErrorCategory = "execution"
	CategoryInternal     ErrorCategory = "internal"
)

// Sentinel errors used with errors.Is to check ToolError categories.
var (
	ErrToolNotFound  = errors.New("tool not found")
	ErrDuplicateTool = errors.New("tool already registered")
	ErrInvalidInput  = errors.New("invalid input")
	ErrTimeout       = errors.New("tool execution timed out")
)

// ToolError is the unified error structure returned by the registry.
type ToolError struct {
	Category ErrorCategory
	Tool     string
	Message  string
	Err      error
}

// Error implements the error interface. It includes the underlying error so
// persisted execution records keep the root cause visible.
func (e *ToolError) Error() string {
	message := e.Message
	if e.Err != nil {
		if message == "" {
			message = e.Err.Error()
		} else {
			message = fmt.Sprintf("%s: %s", message, e.Err)
		}
	}
	if e.Tool != "" {
		return fmt.Sprintf("tool %q (%s): %s", e.Tool, e.Category, message)
	}
	return fmt.Sprintf("tool (%s): %s", e.Category, message)
}

// Unwrap exposes the underlying error to errors.Is and errors.As.
func (e *ToolError) Unwrap() error {
	return e.Err
}

// Is maps categories to sentinel errors so errors.Is(err, ErrInvalidInput)
// and similar checks work regardless of the underlying error.
func (e *ToolError) Is(target error) bool {
	switch target {
	case ErrInvalidInput:
		return e.Category == CategoryInvalidInput
	case ErrToolNotFound:
		return e.Category == CategoryNotFound
	case ErrTimeout:
		return e.Category == CategoryTimeout
	default:
		return false
	}
}
