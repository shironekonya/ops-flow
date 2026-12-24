// Package workflow defines the YAML schema for sequential workflow definitions.
package workflow

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"opsflow/internal/model"
	"opsflow/internal/tools"
)

// toolNamePattern matches "<namespace>.<name>" with lowercase segments.
var toolNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Definition is the root of a workflow YAML / JSON document.
type Definition struct {
	Name             string         `yaml:"name" json:"name"`
	Description      string         `yaml:"description,omitempty" json:"description,omitempty"`
	Version          int            `yaml:"version,omitempty" json:"version,omitempty"`
	MaxExecutionTime model.Duration `yaml:"max_execution_time,omitempty" json:"max_execution_time,omitempty"`
	Steps            []StepSpec     `yaml:"steps" json:"steps"`
}

// StepSpec defines one step in a workflow definition.
type StepSpec struct {
	ID            string              `yaml:"id" json:"id"`
	Name          string              `yaml:"name,omitempty" json:"name,omitempty"`
	Tool          string              `yaml:"tool" json:"tool"`
	Config        model.JSONObject    `yaml:"config,omitempty" json:"config,omitempty"`
	Retry         int                 `yaml:"retry,omitempty" json:"retry,omitempty"`
	RetryInterval model.Duration      `yaml:"retry_interval,omitempty" json:"retry_interval,omitempty"`
	OnFailure     model.FailurePolicy `yaml:"on_failure,omitempty" json:"on_failure,omitempty"`
	Timeout       model.Duration      `yaml:"timeout" json:"timeout"`
}

// Parse decodes YAML bytes into a Definition and validates it.
func Parse(data []byte) (*Definition, error) {
	var def Definition
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&def); err != nil {
		return nil, fmt.Errorf("parse workflow YAML: %w", err)
	}
	if err := def.Validate(); err != nil {
		return nil, err
	}
	return &def, nil
}

// ParseJSON decodes a workflow JSON document into a Definition and validates it.
// Unknown fields are rejected, matching Parse.
func ParseJSON(data []byte) (*Definition, error) {
	var def Definition
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&def); err != nil {
		return nil, fmt.Errorf("parse workflow JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("parse workflow JSON: unexpected trailing data")
	}
	if err := def.Validate(); err != nil {
		return nil, err
	}
	return &def, nil
}

// ParseFile reads and parses a workflow YAML file.
func ParseFile(path string) (*Definition, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read workflow file %q: %w", path, err)
	}
	def, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("workflow file %q: %w", path, err)
	}
	return def, nil
}

// Validate checks required fields, tool name format, step IDs, retry, retry
// interval, failure policy, timeout, and the workflow maximum execution time.
// Step order is preserved by the YAML list order.
func (d *Definition) Validate() error {
	var errs []string

	if strings.TrimSpace(d.Name) == "" {
		errs = append(errs, "name is required")
	}
	if d.Version < 0 {
		errs = append(errs, "version must not be negative")
	}
	if d.MaxExecutionTime < 0 {
		errs = append(errs, "max_execution_time must not be negative")
	}
	if len(d.Steps) == 0 {
		errs = append(errs, "steps must not be empty")
	}

	seen := make(map[string]struct{}, len(d.Steps))
	for i, step := range d.Steps {
		prefix := fmt.Sprintf("steps[%d]", i)
		if strings.TrimSpace(step.ID) == "" {
			errs = append(errs, prefix+": id is required")
		} else if _, exists := seen[step.ID]; exists {
			errs = append(errs, fmt.Sprintf("%s: duplicate step id %q", prefix, step.ID))
		} else {
			seen[step.ID] = struct{}{}
		}

		if strings.TrimSpace(step.Tool) == "" {
			errs = append(errs, prefix+": tool is required")
		} else if !toolNamePattern.MatchString(step.Tool) {
			errs = append(errs, fmt.Sprintf("%s: invalid tool name %q, expected <namespace>.<name>", prefix, step.Tool))
		}

		if step.Retry < 0 {
			errs = append(errs, prefix+": retry must not be negative")
		}
		if step.RetryInterval < 0 {
			errs = append(errs, prefix+": retry_interval must not be negative")
		}
		if !step.OnFailure.IsValid() {
			errs = append(errs, fmt.Sprintf("%s: invalid on_failure %q, expected fail or skip", prefix, step.OnFailure))
		}
		if step.Timeout <= 0 {
			errs = append(errs, prefix+": timeout is required and must be greater than zero")
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("invalid workflow definition:\n%s", strings.Join(errs, "\n"))
	}
	return nil
}

// ValidateTools checks that every referenced tool is registered in registry.
func (d *Definition) ValidateTools(registry *tools.ToolRegistry) error {
	if registry == nil {
		return errors.New("tool registry is nil")
	}
	var errs []string
	for i, step := range d.Steps {
		if _, err := registry.Get(step.Tool); err != nil {
			errs = append(errs, fmt.Sprintf("steps[%d]: tool %q is not registered", i, step.Tool))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("unknown tools in workflow definition:\n%s", strings.Join(errs, "\n"))
	}
	return nil
}

// ToModel converts the definition into a model.Workflow.
// ID and timestamps are left for the caller / repository to assign.
func (d *Definition) ToModel() model.Workflow {
	steps := make([]model.Step, 0, len(d.Steps))
	for _, spec := range d.Steps {
		steps = append(steps, model.Step{
			ID:            spec.ID,
			Name:          spec.Name,
			Type:          spec.Tool,
			Config:        spec.Config,
			Retry:         spec.Retry,
			RetryInterval: spec.RetryInterval,
			OnFailure:     spec.OnFailure,
			Timeout:       spec.Timeout,
		})
	}
	return model.Workflow{
		Name:             d.Name,
		Description:      d.Description,
		Version:          d.Version,
		Enabled:          true,
		Steps:            steps,
		MaxExecutionTime: d.MaxExecutionTime,
	}
}
