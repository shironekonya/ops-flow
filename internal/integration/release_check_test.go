package integration_test

import (
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"opsflow/internal/model"
)

const releaseCheckWorkflowYAML = `
name: release-check
steps:
  - id: k8s-release-check
    tool: kubernetes.release_check
    timeout: 2s
    config:
      deployment: deploy-app
      timeout_seconds: 1
      interval_seconds: 0.01
`

func TestReleaseCheckThroughWorkflow(t *testing.T) {
	b := newTestbed(t)
	if err := b.runYAML(t, "release-check-1", releaseCheckWorkflowYAML, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	run, ok := b.store.run("release-check-1")
	if !ok || run.Status != model.StatusSuccess {
		t.Fatalf("run = %+v, want SUCCESS", run)
	}
	step, ok := b.store.step(fmtStepID("release-check-1", "k8s-release-check"))
	if !ok || step.Status != model.StatusSuccess || step.Attempts != 1 {
		t.Fatalf("step = %+v", step)
	}
	if step.Output["healthy"] != true || step.Output["status"] != "ready" || step.Output["timed_out"] != false {
		t.Errorf("output = %#v, want healthy ready result", step.Output)
	}
	if step.Output["attempts"] != 1 {
		t.Errorf("attempts = %v, want 1", step.Output["attempts"])
	}
	checks, ok := step.Output["checks"].([]map[string]any)
	if !ok || len(checks) != 7 {
		t.Errorf("checks = %#v, want 7 items", step.Output["checks"])
	}
}

func TestReleaseCheckTimesOutThroughWorkflow(t *testing.T) {
	b := newTestbed(t)
	notReady := healthyK8sObjects()[0].(*appsv1.Deployment).DeepCopy()
	notReady.Status.ReadyReplicas = 1
	notReady.Status.AvailableReplicas = 1
	notReady.Status.UpdatedReplicas = 1
	notReady.Status.UnavailableReplicas = 1
	b.prependK8sReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, notReady, nil
	})

	steps := []model.Step{{
		ID:      "k8s-release-check",
		Type:    "kubernetes.release_check",
		Timeout: model.Duration(2 * time.Second),
		Config: model.JSONObject{
			"deployment":       "deploy-app",
			"timeout_seconds":  0.05,
			"interval_seconds": 0.01,
		},
	}}
	if err := b.runSteps(t, "release-check-timeout", steps, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	step, ok := b.store.step(fmtStepID("release-check-timeout", "k8s-release-check"))
	if !ok || step.Status != model.StatusSuccess {
		t.Fatalf("step = %+v, want SUCCESS with structured failed check", step)
	}
	if step.Output["healthy"] != false || step.Output["timed_out"] != true || step.Output["status"] != "timeout" {
		t.Errorf("output = %#v, want timed_out failure result", step.Output)
	}
	if failed, ok := step.Output["failed_checks"].([]string); !ok || len(failed) == 0 {
		t.Errorf("failed_checks = %#v, want failed check IDs", step.Output["failed_checks"])
	}
	if attempts, ok := step.Output["attempts"].(int); !ok || attempts < 2 {
		t.Errorf("attempts = %#v, want repeated polling", step.Output["attempts"])
	}
}
