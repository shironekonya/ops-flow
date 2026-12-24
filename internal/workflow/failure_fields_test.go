package workflow_test

import (
	"strings"
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/workflow"
)

func TestParseFailureHandlingFields(t *testing.T) {
	raw := `
name: failure-check
max_execution_time: 2m
steps:
  - id: flaky
    tool: kubernetes.pod_status
    timeout: 30s
    retry: 2
    retry_interval: 500ms
    on_failure: skip
  - id: strict
    tool: prometheus.query
    timeout: 10s
    retry_interval: 0s
    on_failure: fail
`
	def, err := workflow.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if time.Duration(def.MaxExecutionTime) != 2*time.Minute {
		t.Errorf("MaxExecutionTime = %v, want 2m", time.Duration(def.MaxExecutionTime))
	}
	if time.Duration(def.Steps[0].RetryInterval) != 500*time.Millisecond {
		t.Errorf("RetryInterval = %v, want 500ms", time.Duration(def.Steps[0].RetryInterval))
	}
	if def.Steps[0].OnFailure != model.FailurePolicySkip {
		t.Errorf("OnFailure = %q, want skip", def.Steps[0].OnFailure)
	}
	if def.Steps[1].RetryInterval != 0 || def.Steps[1].OnFailure != model.FailurePolicyFail {
		t.Errorf("unexpected second step: %#v", def.Steps[1])
	}

	wf := def.ToModel()
	if time.Duration(wf.Steps[0].RetryInterval) != 500*time.Millisecond || wf.Steps[0].Retry != 2 {
		t.Errorf("ToModel did not carry retry settings: %#v", wf.Steps[0])
	}
	if wf.Steps[0].OnFailure != model.FailurePolicySkip || wf.Steps[1].OnFailure != model.FailurePolicyFail {
		t.Errorf("ToModel did not carry failure policies: %#v", wf.Steps)
	}
}

func TestParseRejectsInvalidFailureFields(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "negative max_execution_time",
			yaml:    "name: demo\nmax_execution_time: -1s\nsteps:\n  - id: s1\n    tool: mock.echo\n    timeout: 5s\n",
			wantErr: "must not be negative",
		},
		{
			name:    "negative retry_interval",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n    retry_interval: -1s\n    timeout: 5s\n",
			wantErr: "must not be negative",
		},
		{
			name:    "invalid on_failure",
			yaml:    "name: demo\nsteps:\n  - id: s1\n    tool: mock.echo\n    on_failure: ignore\n    timeout: 5s\n",
			wantErr: "invalid on_failure",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workflow.Parse([]byte(tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Parse error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestExampleCarriesFailureHandling(t *testing.T) {
	def, err := workflow.ParseFile("../../examples/deployment-check.yaml")
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	if time.Duration(def.MaxExecutionTime) != 2*time.Minute {
		t.Errorf("MaxExecutionTime = %v, want 2m", time.Duration(def.MaxExecutionTime))
	}
	if def.Steps[0].Retry != 2 || time.Duration(def.Steps[0].RetryInterval) != time.Second {
		t.Errorf("first step retry settings = %#v", def.Steps[0])
	}
	if def.Steps[2].OnFailure != model.FailurePolicySkip {
		t.Errorf("last step on_failure = %q, want skip", def.Steps[2].OnFailure)
	}
}
