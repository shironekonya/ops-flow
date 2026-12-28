package kubernetes_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"opsflow/internal/k8sclient"
	"opsflow/internal/tools"
	k8stools "opsflow/internal/tools/kubernetes"
)

// readyDeployment builds a Deployment whose status matches its desired replica
// count. Tests mutate the returned object to inject rollout problems.
func readyDeployment(desired int32) *appsv1.Deployment {
	labels := map[string]string{"app": "api"}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "ops", Generation: 4, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32p(desired),
			Selector: &metav1.LabelSelector{MatchLabels: labels},
		},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 4,
			Replicas:           desired,
			UpdatedReplicas:    desired,
			ReadyReplicas:      desired,
			AvailableReplicas:  desired,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue},
			},
		},
	}
}

func releasePod(name string, ready bool, restarts int32) *corev1.Pod {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ops", Labels: map[string]string{"app": "api"}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: status},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", Ready: ready, RestartCount: restarts},
			},
		},
	}
}

func releaseRegistry(t *testing.T, objs ...runtime.Object) (*fake.Clientset, *tools.ToolRegistry) {
	t.Helper()
	cs := fake.NewSimpleClientset(objs...)
	client := k8sclient.NewWithInterface(cs, k8sclient.Config{Namespace: "ops", Timeout: 2 * time.Second})
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	return cs, registry
}

func failedCheckIDs(t *testing.T, out map[string]any) map[string]bool {
	t.Helper()
	ids, ok := out["failed_checks"].([]string)
	if !ok {
		t.Fatalf("failed_checks = %#v, want []string", out["failed_checks"])
	}
	result := make(map[string]bool, len(ids))
	for _, id := range ids {
		result[id] = true
	}
	return result
}

func checkByID(t *testing.T, out map[string]any, id string) map[string]any {
	t.Helper()
	checks, ok := out["checks"].([]map[string]any)
	if !ok {
		t.Fatalf("checks = %#v, want []map[string]any", out["checks"])
	}
	for _, check := range checks {
		if check["id"] == id {
			return check
		}
	}
	t.Fatalf("check %q not found in %#v", id, checks)
	return nil
}

func TestReleaseCheckReady(t *testing.T) {
	_, registry := releaseRegistry(t,
		readyDeployment(2),
		releasePod("api-1", true, 0),
		releasePod("api-2", true, 0),
	)
	out := execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 1, "interval_seconds": 0.02,
	})
	if out["healthy"] != true || out["status"] != "ready" || out["timed_out"] != false {
		t.Fatalf("output = %#v, want healthy ready result", out)
	}
	if out["attempts"] != 1 {
		t.Errorf("attempts = %v, want 1", out["attempts"])
	}
	if out["namespace"] != "ops" || out["deployment"] != "api" {
		t.Errorf("identity fields = %v/%v", out["namespace"], out["deployment"])
	}
	checks, _ := out["checks"].([]map[string]any)
	if len(checks) != 7 {
		t.Errorf("checks count = %d, want 7", len(checks))
	}
	if failed := failedCheckIDs(t, out); len(failed) != 0 {
		t.Errorf("failed_checks = %v, want none", failed)
	}
	if out["rollout_status"] != "complete" {
		t.Errorf("rollout_status = %v, want complete", out["rollout_status"])
	}
	summary, _ := out["pod_summary"].(map[string]any)
	if summary["total"] != 2 || summary["ready"] != 2 || summary["not_ready"] != 0 || summary["max_restart_count"] != int32(0) {
		t.Errorf("pod_summary = %#v", summary)
	}
	status, _ := out["deployment_status"].(map[string]any)
	if status["desired_replicas"] != int32(2) || status["available_replicas"] != int32(2) {
		t.Errorf("deployment_status = %#v", status)
	}
}

func TestReleaseCheckInsufficientReplicasTimesOut(t *testing.T) {
	dep := readyDeployment(3)
	dep.Status.UpdatedReplicas = 2
	dep.Status.ReadyReplicas = 1
	dep.Status.AvailableReplicas = 1
	dep.Status.UnavailableReplicas = 2
	_, registry := releaseRegistry(t,
		dep,
		releasePod("api-1", true, 0),
		releasePod("api-2", false, 0),
		releasePod("api-3", false, 0),
	)

	start := time.Now()
	out := execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 0.06, "interval_seconds": 0.02,
	})
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Errorf("returned after %s, want polling until the wait timeout", elapsed)
	}

	if out["healthy"] != false || out["status"] != "timeout" || out["timed_out"] != true {
		t.Fatalf("output = %#v, want failed timeout result", out)
	}
	attempts, _ := out["attempts"].(int)
	if attempts < 2 {
		t.Errorf("attempts = %d, want repeated polling", attempts)
	}
	if elapsed, _ := out["elapsed_ms"].(int64); elapsed < 50 {
		t.Errorf("elapsed_ms = %d, want about 60ms", elapsed)
	}
	if reason, _ := out["reason"].(string); !strings.Contains(reason, "timed out") {
		t.Errorf("reason = %q, want timeout explanation", reason)
	}
	failed := failedCheckIDs(t, out)
	for _, id := range []string{"updated_replicas", "available_replicas", "pods_ready", "rollout_complete"} {
		if !failed[id] {
			t.Errorf("failed_checks = %v, want %q", failed, id)
		}
	}
	for _, id := range []string{"generation_observed", "desired_replicas", "restart_count"} {
		if failed[id] {
			t.Errorf("failed_checks = %v, unexpected %q", failed, id)
		}
	}
	check := checkByID(t, out, "pods_ready")
	if check["passed"] != false || !strings.Contains(check["message"].(string), "api-2") {
		t.Errorf("pods_ready check = %#v", check)
	}
	summary, _ := out["pod_summary"].(map[string]any)
	if summary["total"] != 3 || summary["ready"] != 1 || summary["not_ready"] != 2 {
		t.Errorf("pod_summary = %#v", summary)
	}
}

func TestReleaseCheckPollsUntilReady(t *testing.T) {
	final := readyDeployment(2)
	notReady := readyDeployment(2)
	notReady.Status.UpdatedReplicas = 1
	notReady.Status.ReadyReplicas = 1
	notReady.Status.AvailableReplicas = 1

	cs, registry := releaseRegistry(t,
		final,
		releasePod("api-1", true, 0),
		releasePod("api-2", true, 0),
	)
	var gets int32
	cs.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if atomic.AddInt32(&gets, 1) <= 2 {
			return true, notReady, nil
		}
		return true, final, nil
	})

	out := execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 1, "interval_seconds": 0.01,
	})
	if out["healthy"] != true || out["status"] != "ready" || out["timed_out"] != false {
		t.Fatalf("output = %#v, want ready after polling", out)
	}
	if out["attempts"] != 3 {
		t.Errorf("attempts = %v, want 3 (two not-ready observations then ready)", out["attempts"])
	}
	if failed := failedCheckIDs(t, out); len(failed) != 0 {
		t.Errorf("failed_checks = %v, want none", failed)
	}
}

func TestReleaseCheckRestartThreshold(t *testing.T) {
	_, registry := releaseRegistry(t,
		readyDeployment(1),
		releasePod("api-1", true, 6),
	)

	out := execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 0.03, "interval_seconds": 0.01,
	})
	if out["healthy"] != false || out["timed_out"] != true {
		t.Fatalf("default threshold output = %#v, want timeout failure", out)
	}
	if failed := failedCheckIDs(t, out); !failed["restart_count"] {
		t.Errorf("failed_checks = %v, want restart_count", failed)
	}
	check := checkByID(t, out, "restart_count")
	if check["passed"] != false || !strings.Contains(check["message"].(string), "threshold 5") {
		t.Errorf("restart_count check = %#v", check)
	}
	pods, _ := out["pods"].([]map[string]any)
	if len(pods) != 1 || pods[0]["restarts_exceeded"] != true || pods[0]["restart_count"] != int32(6) {
		t.Errorf("pods = %#v", pods)
	}

	// Raising the threshold makes the same workload healthy.
	out = execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "max_restarts": 6, "timeout_seconds": 0.5, "interval_seconds": 0.01,
	})
	if out["healthy"] != true || out["max_restarts"] != int32(6) {
		t.Fatalf("raised threshold output = %#v, want healthy", out)
	}
	pods, _ = out["pods"].([]map[string]any)
	if pods[0]["restarts_exceeded"] != false {
		t.Errorf("pods = %#v, want restarts_exceeded false", pods)
	}
}

func TestReleaseCheckStalledRollout(t *testing.T) {
	dep := readyDeployment(1)
	dep.Status.Conditions = []appsv1.DeploymentCondition{
		{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"},
	}
	_, registry := releaseRegistry(t, dep, releasePod("api-1", true, 0))

	out := execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 0.03, "interval_seconds": 0.01,
	})
	if out["healthy"] != false || out["timed_out"] != true {
		t.Fatalf("output = %#v, want timeout failure", out)
	}
	if out["rollout_status"] != "stalled" {
		t.Errorf("rollout_status = %v, want stalled", out["rollout_status"])
	}
	if failed := failedCheckIDs(t, out); !failed["rollout_complete"] || len(failed) != 1 {
		t.Errorf("failed_checks = %v, want only rollout_complete", failed)
	}
}

func TestReleaseCheckScaledZeroAndTerminatingPods(t *testing.T) {
	zero := readyDeployment(0)
	zero.Status.Conditions = nil
	_, registry := releaseRegistry(t, zero)
	out := execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 0.2, "interval_seconds": 0.01,
	})
	if out["healthy"] != true || out["status"] != "ready" {
		t.Fatalf("scaled-to-zero output = %#v, want healthy", out)
	}

	// A terminating not-ready pod from the previous ReplicaSet is ignored.
	terminating := releasePod("api-old", false, 0)
	now := metav1.Now()
	terminating.DeletionTimestamp = &now
	_, registry = releaseRegistry(t, readyDeployment(1), releasePod("api-1", true, 0), terminating)
	out = execute(t, registry, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 0.2, "interval_seconds": 0.01,
	})
	if out["healthy"] != true {
		t.Fatalf("terminating pod output = %#v, want healthy", out)
	}
	if summary, _ := out["pod_summary"].(map[string]any); summary["total"] != 1 {
		t.Errorf("pod_summary = %#v, want only active pods", summary)
	}
}

func TestReleaseCheckValidationAndErrors(t *testing.T) {
	cs, registry := releaseRegistry(t, readyDeployment(1), releasePod("api-1", true, 0))

	invalid := []map[string]any{
		{},
		{"deployment": 123},
		{"deployment": "api", "namespace": 123},
		{"deployment": "api", "timeout_seconds": 0},
		{"deployment": "api", "timeout_seconds": "ten"},
		{"deployment": "api", "interval_seconds": -1},
		{"deployment": "api", "interval_seconds": 0.0001},
		{"deployment": "api", "max_restarts": -1},
		{"deployment": "api", "max_restarts": "many"},
	}
	for _, input := range invalid {
		if _, err := registry.Execute(context.Background(), k8stools.ReleaseCheck, input); !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("Execute(%#v) error = %v, want ErrInvalidInput", input, err)
		}
	}

	// Missing Deployment -> business failure (not retried).
	_, err := registry.Execute(context.Background(), k8stools.ReleaseCheck, map[string]any{"deployment": "absent"})
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) || toolErr.Category != tools.CategoryExecution {
		t.Errorf("missing deployment error = %v, want CategoryExecution", err)
	}

	// Forbidden -> business failure.
	cs.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, "api", errors.New("denied"))
	})
	_, err = registry.Execute(context.Background(), k8stools.ReleaseCheck, map[string]any{"deployment": "api"})
	if !errors.As(err, &toolErr) || toolErr.Category != tools.CategoryExecution {
		t.Errorf("forbidden error = %v, want CategoryExecution", err)
	}

	// A caller/step deadline shorter than timeout_seconds surfaces as a
	// timeout failure instead of waiting for the full release timeout.
	dep := readyDeployment(1)
	dep.Status.AvailableReplicas = 0
	_, registry = releaseRegistry(t, dep, releasePod("api-1", false, 0))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = registry.Execute(ctx, k8stools.ReleaseCheck, map[string]any{
		"deployment": "api", "timeout_seconds": 5, "interval_seconds": 0.01,
	})
	if !errors.Is(err, tools.ErrTimeout) {
		t.Errorf("step deadline error = %v, want ErrTimeout", err)
	}
	if !strings.Contains(fmt.Sprint(err), "api timeout") && !errors.Is(err, context.DeadlineExceeded) {
		// ToolError wraps the underlying context error; keep the root cause visible.
		t.Errorf("step deadline error = %v, want wrapped context deadline", err)
	}
}
