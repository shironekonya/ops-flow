// Package mock provides a configurable mock tool for testing the tool registry.
package mock

import (
	"context"
	"fmt"
	"time"

	"opsflow/internal/tools"
)

// Config defines MockTool behavior.
type Config struct {
	Name          string
	Description   string
	Output        map[string]any
	Err           error
	Delay         time.Duration
	RequiredInput []string
}

// Tool is a configurable implementation of tools.Tool and tools.InputValidator.
type Tool struct {
	cfg Config
}

var (
	_ tools.Tool           = (*Tool)(nil)
	_ tools.InputValidator = (*Tool)(nil)
)

// New creates a MockTool with sensible defaults for unset fields.
func New(cfg Config) *Tool {
	if cfg.Name == "" {
		cfg.Name = "mock.tool"
	}
	if cfg.Description == "" {
		cfg.Description = "mock tool for testing"
	}
	return &Tool{cfg: cfg}
}

// Name returns the tool name.
func (t *Tool) Name() string { return t.cfg.Name }

// Description returns the tool description.
func (t *Tool) Description() string { return t.cfg.Description }

// ValidateInput checks that all required keys are present.
func (t *Tool) ValidateInput(input map[string]any) error {
	for _, key := range t.cfg.RequiredInput {
		if _, ok := input[key]; !ok {
			return fmt.Errorf("missing required input %q", key)
		}
	}
	return nil
}

// Execute waits for Delay (respecting context cancellation), then returns
// Configured Err or a copy of Output.
func (t *Tool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	if t.cfg.Delay > 0 {
		timer := time.NewTimer(t.cfg.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t.cfg.Err != nil {
		return nil, t.cfg.Err
	}

	output := make(map[string]any, len(t.cfg.Output))
	for k, v := range t.cfg.Output {
		output[k] = v
	}
	return output, nil
}
