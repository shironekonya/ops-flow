package workflow_test

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"opsflow/internal/model"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
	"opsflow/internal/workflow"
)

const validYAML = `
name: deployment-check
description: check after release
version: 1
steps:
  - id: check-pods
    tool: kubernetes.pod_status
    timeout: 30s
  - id: check-metrics
    tool: prometheus.query
    timeout: 30s
  - id: evaluate
    tool: workflow.evaluate
    timeout: 10s
`

func TestParseValidYAML(t *testing.T) {
	def, err := workflow.Parse([]byte(validYAML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if def.Name != "deployment-check" {
		t.Errorf("Name = %q", def.Name)
	}
	if def.Version != 1 {
		t.Errorf("Version = %d, want 1", def.Version)
	}
	if len(def.Steps) != 3 {
		t.Fatalf("len(Steps) = %d, want 3", len(def.Steps))
	}
	wantOrder := []string{"check-pods", "check-metrics", "evaluate"}
	wantTools := []string{"kubernetes.pod_status", "prometheus.query", "workflow.evaluate"}
	wantTimeouts := []time.Duration{30 * time.Second, 30 * time.Second, 10 * time.Second}
	for i, step := range def.Steps {
		if step.ID != wantOrder[i] || step.Tool != wantTools[i] {
			t.Errorf("steps[%d] = (%q, %q), want (%q, %q)", i, step.ID, step.Tool, wantOrder[i], wantTools[i])
		}
		if time.Duration(step.Timeout) != wantTimeouts[i] {
			t.Errorf("steps[%d].Timeout = %v, want %v", i, time.Duration(step.Timeout), wantTimeouts[i])
		}
	}
}

func TestParseExampleFile(t *testing.T) {
	def, err := workflow.ParseFile("../../examples/deployment-check.yaml")
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if def.Name != "deployment-check" || len(def.Steps) != 3 {
		t.Fatalf("unexpected example definition: %#v", def)
	}
}

func TestParseWithConfigAndRetry(t *testing.T) {
	raw := `
name: config-check
steps:
  - id: check
    name: Check namespace
    tool: kubernetes.pod_status
    config:
      namespace: default
      replicas: 2
    retry: 3
    timeout: 1m
`
	def, err := workflow.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	step := def.Steps[0]
	if step.Name != "Check namespace" || step.Retry != 3 {
		t.Errorf("unexpected step: %#v", step)
	}
	if time.Duration(step.Timeout) != time.Minute {
		t.Errorf("Timeout = %v, want 1m", time.Duration(step.Timeout))
	}
	if step.Config == nil || step.Config["namespace"] != "default" {
		t.Errorf("Config = %#v, want namespace=default", step.Config)
	}
}

func TestParseRejectsInvalidDefinitions(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "unknown field",
			yaml:    "name: demo\nunknown: true\nsteps:\n  - id: s1\n    tool: mock.echo\n    timeout: 5s\n",
			wantErr: "field unknown not found",
		},
		{
			name:    "missing name",
			yaml:    "steps:\n  - id: s1\n    tool: mock.echo\n    timeout: 5s\n",
			wantErr: "name is required",
		},
		{
			name:    "empty steps",
			yaml:    "name: demo\nsteps: []\n",
			wantErr: "steps must not be empty",
		},
		{
			name:    "missing step id",
			yaml:    "name: demo\nsteps:\n  - tool: mock.echo\n    timeout: 5s\n",
			wantErr: "steps[0]: id is required",
		},
		{
			name:    "duplicate step id",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n    timeout: 5s\n  - id: s1\n    tool: mock.echo\n    timeout: 5s\n",
			wantErr: "duplicate step id",
		},
		{
			name:    "missing tool",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    timeout: 5s\n",
			wantErr: "steps[0]: tool is required",
		},
		{
			name:    "invalid tool format",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: Echo\n    timeout: 5s\n",
			wantErr: "invalid tool name",
		},
		{
			name:    "missing timeout",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n",
			wantErr: "timeout is required",
		},
		{
			name:    "invalid timeout format",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n    timeout: 30\n",
			wantErr: "duration must be a string",
		},
		{
			name:    "non-positive timeout",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n    timeout: 0s\n",
			wantErr: "greater than zero",
		},
		{
			name:    "negative retry",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n    retry: -1\n    timeout: 5s\n",
			wantErr: "retry must not be negative",
		},
		{
			name:    "negative version",
			yaml:    "name: demo\nversion: -1\nsteps:\n  - id: s1\n    tool: mock.echo\n    timeout: 5s\n",
			wantErr: "version must not be negative",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := workflow.Parse([]byte(tt.yaml))
			if err == nil {
				t.Fatalf("Parse: got nil error, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Parse error = %q, want it to contain %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestValidateTools(t *testing.T) {
	def, err := workflow.Parse([]byte(validYAML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	registry := tools.NewToolRegistry(time.Second)
	if err := def.ValidateTools(registry); err == nil {
		t.Error("ValidateTools(empty registry): got nil error, want error")
	}

	for _, name := range []string{"kubernetes.pod_status", "prometheus.query", "workflow.evaluate"} {
		if err := registry.Register(mock.New(mock.Config{Name: name})); err != nil {
			t.Fatalf("Register(%q): %v", name, err)
		}
	}
	if err := def.ValidateTools(registry); err != nil {
		t.Fatalf("ValidateTools: %v", err)
	}
	if err := def.ValidateTools(nil); err == nil {
		t.Error("ValidateTools(nil): got nil error, want error")
	}
}

func TestToModel(t *testing.T) {
	def, err := workflow.Parse([]byte(validYAML))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wf := def.ToModel()

	if wf.Name != def.Name || wf.Description != def.Description || wf.Version != def.Version {
		t.Errorf("unexpected workflow fields: %#v", wf)
	}
	if !wf.Enabled {
		t.Error("Enabled = false, want true")
	}
	if len(wf.Steps) != len(def.Steps) {
		t.Fatalf("len(Steps) = %d, want %d", len(wf.Steps), len(def.Steps))
	}
	for i, step := range wf.Steps {
		if step.ID != def.Steps[i].ID || step.Type != def.Steps[i].Tool {
			t.Errorf("steps[%d] = %#v", i, step)
		}
		if step.Timeout != def.Steps[i].Timeout {
			t.Errorf("steps[%d].Timeout mismatch", i)
		}
	}
}

func TestDurationYAMLRoundTrip(t *testing.T) {
	type doc struct {
		Timeout model.Duration `yaml:"timeout"`
	}
	var got doc
	if err := yaml.Unmarshal([]byte("timeout: 45s\n"), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if time.Duration(got.Timeout) != 45*time.Second {
		t.Errorf("Timeout = %v, want 45s", time.Duration(got.Timeout))
	}
	encoded, err := yaml.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.TrimSpace(string(encoded)) != "timeout: 45s" {
		t.Errorf("marshaled YAML = %q, want %q", strings.TrimSpace(string(encoded)), "timeout: 45s")
	}
}
