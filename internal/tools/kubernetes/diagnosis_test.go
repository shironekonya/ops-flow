package kubernetes_test

import (
	"context"
	"errors"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"opsflow/internal/k8sclient"
	"opsflow/internal/tools"
	k8stools "opsflow/internal/tools/kubernetes"
)

func faultCodesOf(faults []map[string]any) map[string]bool {
	set := make(map[string]bool, len(faults))
	for _, f := range faults {
		set[f["code"].(string)] = true
	}
	return set
}

func TestDetectPodFaultsInjection(t *testing.T) {
	cases := []struct {
		name string
		pod  *corev1.Pod
		want string
	}{
		{
			name: "Pending",
			pod:  &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "p"}, Status: corev1.PodStatus{Phase: corev1.PodPending}},
			want: k8stools.FaultPodPending,
		},
		{
			name: "CrashLoopBackOff",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{{
						Name: "app", State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
						},
					}},
				},
			},
			want: k8stools.FaultCrashLoopBackOff,
		},
		{
			name: "ImagePullBackOff",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					Phase: corev1.PodPending,
					ContainerStatuses: []corev1.ContainerStatus{{
						Name: "app", State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"},
						},
					}},
				},
			},
			want: k8stools.FaultImagePullBackOff,
		},
		{
			name: "ErrImagePull mapped to ImagePullBackOff",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					ContainerStatuses: []corev1.ContainerStatus{{
						Name: "app", State: corev1.ContainerState{
							Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"},
						},
					}},
				},
			},
			want: k8stools.FaultImagePullBackOff,
		},
		{
			name: "OOMKilled via reason",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					ContainerStatuses: []corev1.ContainerStatus{{
						Name: "app",
						LastTerminationState: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137},
						},
					}},
				},
			},
			want: k8stools.FaultOOMKilled,
		},
		{
			name: "OOMKilled via exit code 137",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					ContainerStatuses: []corev1.ContainerStatus{{
						Name:  "app",
						State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137}},
					}},
				},
			},
			want: k8stools.FaultOOMKilled,
		},
		{
			name: "Readiness probe failed via running but not ready",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{{
						Name: "app", Ready: false,
						State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
					}},
				},
			},
			want: k8stools.FaultReadinessProbeFailed,
		},
		{
			name: "Readiness probe failed via condition message",
			pod: &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "p"},
				Status: corev1.PodStatus{
					Conditions: []corev1.PodCondition{{
						Type: corev1.PodReady, Status: corev1.ConditionFalse,
						Message: "Readiness probe failed: HTTP probe failed with statuscode: 503",
					}},
				},
			},
			want: k8stools.FaultReadinessProbeFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			faults := k8stools.DetectPodFaults(tc.pod)
			codes := faultCodesOf(faultsToMapsForTest(faults))
			if !codes[tc.want] {
				t.Errorf("faults = %#v, want code %q", faults, tc.want)
			}
			for _, f := range faults {
				if f.Resource == "" || f.Message == "" || (f.Severity != k8stools.SeverityError && f.Severity != k8stools.SeverityWarning) {
					t.Errorf("incomplete fault: %#v", f)
				}
			}
		})
	}
}

func TestDetectPodFaultsHealthyAndNil(t *testing.T) {
	if got := k8stools.DetectPodFaults(nil); got != nil {
		t.Errorf("DetectPodFaults(nil) = %#v, want nil", got)
	}
	healthy := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "ok"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "app", Ready: true,
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	}
	if got := k8stools.DetectPodFaults(healthy); len(got) != 0 {
		t.Errorf("healthy pod produced faults: %#v", got)
	}
}

func TestDetectDeploymentFaultsInjection(t *testing.T) {
	insufficient := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       appsv1.DeploymentSpec{Replicas: int32p(3)},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 2, AvailableReplicas: 2},
	}
	faults := k8stools.DetectDeploymentFaults(insufficient)
	if codes := faultCodesOf(faultsToMapsForTest(faults)); !codes[k8stools.FaultReplicasInsufficient] {
		t.Errorf("faults = %#v, want REPLICAS_INSUFFICIENT", faults)
	}

	failed := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       appsv1.DeploymentSpec{Replicas: int32p(2)},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 2, AvailableReplicas: 2,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"},
			},
		},
	}
	faults = k8stools.DetectDeploymentFaults(failed)
	if codes := faultCodesOf(faultsToMapsForTest(faults)); !codes[k8stools.FaultDeploymentRolloutFailed] {
		t.Errorf("faults = %#v, want DEPLOYMENT_ROLLOUT_FAILED", faults)
	}

	replicaFailure := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       appsv1.DeploymentSpec{Replicas: int32p(2)},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 2, AvailableReplicas: 2,
			Conditions: []appsv1.DeploymentCondition{
				{Type: appsv1.DeploymentReplicaFailure, Status: corev1.ConditionTrue, Reason: "FailedCreate"},
			},
		},
	}
	faults = k8stools.DetectDeploymentFaults(replicaFailure)
	if codes := faultCodesOf(faultsToMapsForTest(faults)); !codes[k8stools.FaultDeploymentRolloutFailed] {
		t.Errorf("faults = %#v, want DEPLOYMENT_ROLLOUT_FAILED", faults)
	}

	if got := k8stools.DetectDeploymentFaults(nil); got != nil {
		t.Errorf("DetectDeploymentFaults(nil) = %#v", got)
	}
}

func faultsToMapsForTest(faults []k8stools.Fault) []map[string]any {
	result := make([]map[string]any, 0, len(faults))
	for _, f := range faults {
		result = append(result, map[string]any{"code": f.Code, "severity": f.Severity, "resource": f.Resource, "message": f.Message})
	}
	return result
}

func TestFaultsInExistingTools(t *testing.T) {
	_, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}

	// The fixture pod web-abc-2 has ImagePullBackOff -> pod_status top-level faults.
	out := execute(t, registry, k8stools.PodStatus, map[string]any{"deployment": "web"})
	faults, ok := out["faults"].([]map[string]any)
	if !ok || !faultCodesOf(faults)[k8stools.FaultImagePullBackOff] {
		t.Errorf("pod_status faults = %#v", out["faults"])
	}
	pods, _ := out["pods"].([]map[string]any)
	podFaults, ok := pods[1]["faults"].([]string)
	if !ok || len(podFaults) == 0 {
		t.Errorf("pod[1] faults = %#v, expected non-empty code list", pods[1]["faults"])
	}

	// Trigger replica shortage on the deployment.
	cs, client2 := newFixture()
	dep, _ := cs.Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), "ops", "web")
	d := dep.(*appsv1.Deployment).DeepCopy()
	d.Status.AvailableReplicas = 1
	d.Status.ReadyReplicas = 1
	if err := cs.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), d, "ops"); err != nil {
		t.Fatalf("update deployment: %v", err)
	}
	registry2 := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry2, client2); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	for _, toolName := range []string{k8stools.DeploymentStatus, k8stools.RolloutStatus} {
		out = execute(t, registry2, toolName, map[string]any{"deployment": "web"})
		faults, ok = out["faults"].([]map[string]any)
		if !ok || !faultCodesOf(faults)[k8stools.FaultReplicasInsufficient] {
			t.Errorf("%s faults = %#v, want REPLICAS_INSUFFICIENT", toolName, out["faults"])
		}
	}
}

func TestDiagnoseToolAggregatesFaults(t *testing.T) {
	cs := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ops", UID: "dep-uid"},
			Spec: appsv1.DeploymentSpec{
				Replicas: int32p(2),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			},
			Status: appsv1.DeploymentStatus{ReadyReplicas: 1, AvailableReplicas: 1},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-1", Namespace: "ops", Labels: map[string]string{"app": "web"}},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "app", State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
					},
				}},
			},
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-1", Namespace: "ops"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-1"},
			Reason:         "BackOff", Message: "back-off restarting failed container",
			LastTimestamp: metav1.NewTime(time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)),
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-other", Namespace: "ops"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "unrelated"},
			Reason:         "Other",
		},
	)
	client := k8sclient.NewWithInterface(cs, k8sclient.Config{Namespace: "ops"})
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}

	out := execute(t, registry, k8stools.Diagnose, map[string]any{"deployment": "web"})
	if out["healthy"] != false || out["deployment"] != "web" || out["namespace"] != "ops" {
		t.Errorf("unexpected diagnose header: %#v", out)
	}
	if out["fault_count"] != 2 {
		t.Errorf("fault_count = %v, want 2", out["fault_count"])
	}
	codes := faultCodesOf(out["faults"].([]map[string]any))
	if !codes[k8stools.FaultReplicasInsufficient] || !codes[k8stools.FaultCrashLoopBackOff] {
		t.Errorf("faults = %#v, want REPLICAS_INSUFFICIENT + CRASH_LOOP_BACK_OFF", out["faults"])
	}
	if out["pod_count"] != 1 {
		t.Errorf("pod_count = %v, want 1", out["pod_count"])
	}
	events, _ := out["events"].([]map[string]any)
	if len(events) != 1 || events[0]["reason"] != "BackOff" {
		t.Errorf("events = %#v, want only web-1 event", out["events"])
	}
}

func TestDiagnoseToolHealthyAndValidation(t *testing.T) {
	_, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}

	// Fixture has a pod with ImagePullBackOff; diagnose should be unhealthy.
	out := execute(t, registry, k8stools.Diagnose, map[string]any{"deployment": "web"})
	if out["healthy"] != false {
		t.Errorf("healthy = %v, want false", out["healthy"])
	}

	// Build a fully healthy cluster.
	cs := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "ok", Namespace: "ops"},
			Spec: appsv1.DeploymentSpec{
				Replicas: int32p(1),
				Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "ok"}},
			},
			Status: appsv1.DeploymentStatus{ReadyReplicas: 1, AvailableReplicas: 1, UpdatedReplicas: 1},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "ok-1", Namespace: "ops", Labels: map[string]string{"app": "ok"}},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue},
				},
				ContainerStatuses: []corev1.ContainerStatus{{
					Name: "app", Ready: true,
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				}},
			},
		},
	)
	healthyClient := k8sclient.NewWithInterface(cs, k8sclient.Config{Namespace: "ops"})
	registry2 := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry2, healthyClient); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	out = execute(t, registry2, k8stools.Diagnose, map[string]any{"deployment": "ok"})
	if out["healthy"] != true || out["fault_count"] != 0 {
		t.Errorf("expected healthy diagnose: %#v", out)
	}

	for _, input := range []map[string]any{
		{},
		{"deployment": 123},
		{"deployment": "ok", "namespace": 123},
		{"deployment": "ok", "limit": "bad"},
	} {
		_, err := registry2.Execute(context.Background(), k8stools.Diagnose, input)
		if !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("diagnose(%#v) error = %v, want ErrInvalidInput", input, err)
		}
	}
	_, err := registry2.Execute(context.Background(), k8stools.Diagnose, map[string]any{"deployment": "missing"})
	if err == nil {
		t.Error("diagnose missing deployment: got nil error")
	}
}
