package kubernetes_test

import (
	"context"
	"errors"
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

func int32p(v int32) *int32 { return &v }
func int64p(v int64) *int64 { return &v }

func newFixture() (*fake.Clientset, *k8sclient.Client) {
	labels := map[string]string{"app": "web"}
	cs := fake.NewSimpleClientset(
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ops", UID: "dep-uid", Generation: 3, Labels: labels},
			Spec: appsv1.DeploymentSpec{
				Replicas:                int32p(2),
				Selector:                &metav1.LabelSelector{MatchLabels: labels},
				ProgressDeadlineSeconds: int32p(600),
			},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration:  3,
				Replicas:            2,
				UpdatedReplicas:     2,
				ReadyReplicas:       2,
				AvailableReplicas:   2,
				UnavailableReplicas: 0,
				Conditions: []appsv1.DeploymentCondition{
					{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue},
					{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue},
				},
			},
		},
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-abc", Namespace: "ops", Labels: labels,
				Annotations:     map[string]string{"deployment.kubernetes.io/revision": "2"},
				OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid"}},
			},
			Spec:   appsv1.ReplicaSetSpec{Replicas: int32p(2)},
			Status: appsv1.ReplicaSetStatus{Replicas: 2, ReadyReplicas: 2, AvailableReplicas: 2},
		},
		&appsv1.ReplicaSet{
			// Owned by another deployment; should be excluded.
			ObjectMeta: metav1.ObjectMeta{
				Name: "web-old", Namespace: "ops", Labels: labels,
				OwnerReferences: []metav1.OwnerReference{{UID: "other-uid"}},
			},
			Spec: appsv1.ReplicaSetSpec{Replicas: int32p(0)},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-abc-1", Namespace: "ops", Labels: labels},
			Spec:       corev1.PodSpec{NodeName: "node-1"},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				PodIP: "10.0.0.1",
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", Ready: true, RestartCount: 3},
					{Name: "sidecar", Ready: true, RestartCount: 1},
				},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "web-abc-2", Namespace: "ops", Labels: labels},
			Spec:       corev1.PodSpec{NodeName: "node-2"},
			Status: corev1.PodStatus{
				Phase: corev1.PodPending,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionFalse},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", Ready: false, RestartCount: 0, State: corev1.ContainerState{
						Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "pull failed"},
					}},
				},
			},
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-1", Namespace: "ops"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-abc-2", Namespace: "ops"},
			Type:           corev1.EventTypeWarning, Reason: "FailedPull", Message: "image not found", Count: 2,
			Source:         corev1.EventSource{Component: "kubelet"},
			FirstTimestamp: metav1.NewTime(time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)),
			LastTimestamp:  metav1.NewTime(time.Date(2026, 12, 24, 10, 5, 0, 0, time.UTC)),
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-2", Namespace: "ops"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "web-abc-1", Namespace: "ops"},
			Type:           corev1.EventTypeNormal, Reason: "Started", Message: "container started", Count: 1,
			LastTimestamp: metav1.NewTime(time.Date(2026, 12, 24, 10, 1, 0, 0, time.UTC)),
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "ev-other", Namespace: "ops"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "unrelated", Namespace: "ops"},
			Reason:         "Other",
		},
	)
	return cs, k8sclient.NewWithInterface(cs, k8sclient.Config{Namespace: "ops"})
}

func execute(t *testing.T, registry *tools.ToolRegistry, name string, input map[string]any) map[string]any {
	t.Helper()
	out, err := registry.Execute(context.Background(), name, input)
	if err != nil {
		t.Fatalf("Execute(%q) error = %v", name, err)
	}
	return out
}

func TestRegisterAllAndToolNames(t *testing.T) {
	_, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	want := []string{
		k8stools.DeploymentStatus,
		k8stools.Diagnose,
		k8stools.PodEvents,
		k8stools.PodStatus,
		k8stools.ReleaseCheck,
		k8stools.RolloutStatus,
	}
	got := registry.Names()
	if len(got) != len(want) {
		t.Fatalf("Names = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Names[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if err := k8stools.RegisterAll(tools.NewToolRegistry(0), nil); err == nil {
		t.Error("RegisterAll with nil client: got nil error")
	}
}

func TestDeploymentStatusTool(t *testing.T) {
	_, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	out := execute(t, registry, k8stools.DeploymentStatus, map[string]any{"deployment": "web"})
	if out["namespace"] != "ops" || out["name"] != "web" || out["ready"] != true {
		t.Errorf("unexpected deployment status: %#v", out)
	}
	if out["replicas"] != int32(2) || out["available_replicas"] != int32(2) {
		t.Errorf("replicas = %v / %v", out["replicas"], out["available_replicas"])
	}
	rsets, ok := out["replicasets"].([]map[string]any)
	if !ok || len(rsets) != 1 || rsets[0]["name"] != "web-abc" || rsets[0]["revision"] != "2" {
		t.Errorf("replicasets = %#v, want only web-abc", out["replicasets"])
	}
	conditions, _ := out["conditions"].(map[string]string)
	if conditions["Available"] != "True" {
		t.Errorf("conditions = %#v", conditions)
	}

	// Explicit namespace override.
	out = execute(t, registry, k8stools.DeploymentStatus, map[string]any{"deployment": "web", "namespace": "ops"})
	if out["namespace"] != "ops" {
		t.Errorf("namespace override = %v", out["namespace"])
	}
}

func TestPodStatusTool(t *testing.T) {
	_, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	out := execute(t, registry, k8stools.PodStatus, map[string]any{"deployment": "web"})
	if out["count"] != 2 {
		t.Fatalf("count = %v, want 2", out["count"])
	}
	pods, _ := out["pods"].([]map[string]any)
	if len(pods) != 2 || pods[0]["name"] != "web-abc-1" || pods[1]["name"] != "web-abc-2" {
		t.Fatalf("pods = %#v", pods)
	}
	if pods[0]["restart_count"] != int32(4) || pods[0]["ready"] != true || pods[0]["phase"] != "Running" {
		t.Errorf("pod 0 = %#v", pods[0])
	}
	if pods[1]["ready"] != false || pods[1]["phase"] != "Pending" {
		t.Errorf("pod 1 = %#v", pods[1])
	}
	containers, _ := pods[1]["container_statuses"].([]map[string]any)
	if len(containers) != 1 || containers[0]["waiting_reason"] != "ImagePullBackOff" {
		t.Errorf("container statuses = %#v", containers)
	}

	// Single pod and label_selector filters.
	out = execute(t, registry, k8stools.PodStatus, map[string]any{"pod": "web-abc-1"})
	if out["count"] != 1 {
		t.Errorf("single pod count = %v, want 1", out["count"])
	}
	out = execute(t, registry, k8stools.PodStatus, map[string]any{"label_selector": "app=web"})
	if out["count"] != 2 {
		t.Errorf("label_selector count = %v, want 2", out["count"])
	}
}

func TestPodEventsTool(t *testing.T) {
	_, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	out := execute(t, registry, k8stools.PodEvents, map[string]any{"deployment": "web"})
	if out["count"] != 2 {
		t.Fatalf("deployment events count = %v, want 2", out["count"])
	}
	events, _ := out["events"].([]map[string]any)
	// Sorted by last_timestamp descending: ev-1 (10:05) before ev-2 (10:01).
	if len(events) != 2 || events[0]["reason"] != "FailedPull" || events[0]["type"] != "Warning" {
		t.Errorf("events = %#v", events)
	}
	if events[0]["last_timestamp"] != "2026-12-24T10:05:00Z" {
		t.Errorf("last_timestamp = %v", events[0]["last_timestamp"])
	}

	out = execute(t, registry, k8stools.PodEvents, map[string]any{"pod": "web-abc-1"})
	if out["count"] != 1 {
		t.Errorf("pod events count = %v, want 1", out["count"])
	}
	out = execute(t, registry, k8stools.PodEvents, map[string]any{"deployment": "web", "limit": float64(1)})
	if out["count"] != 1 {
		t.Errorf("limited events count = %v, want 1", out["count"])
	}
}

func TestRolloutStatusTool(t *testing.T) {
	cs, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	out := execute(t, registry, k8stools.RolloutStatus, map[string]any{"deployment": "web"})
	if out["rollout_status"] != "complete" || out["complete"] != true || out["progressing"] != false {
		t.Errorf("expected complete rollout: %#v", out)
	}

	// Simulate a progressing rollout.
	dep, _ := cs.Tracker().Get(appsv1.SchemeGroupVersion.WithResource("deployments"), "ops", "web")
	d := dep.(*appsv1.Deployment).DeepCopy()
	d.Status.ReadyReplicas = 1
	d.Status.AvailableReplicas = 1
	if err := cs.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), d, "ops"); err != nil {
		t.Fatalf("update deployment: %v", err)
	}
	out = execute(t, registry, k8stools.RolloutStatus, map[string]any{"deployment": "web"})
	if out["rollout_status"] != "progressing" || out["progressing"] != true {
		t.Errorf("expected progressing rollout: %#v", out)
	}

	// Simulate a stalled rollout via Progressing=False.
	d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded"}}
	if err := cs.Tracker().Update(appsv1.SchemeGroupVersion.WithResource("deployments"), d, "ops"); err != nil {
		t.Fatalf("update deployment: %v", err)
	}
	out = execute(t, registry, k8stools.RolloutStatus, map[string]any{"deployment": "web"})
	if out["rollout_status"] != "stalled" {
		t.Errorf("expected stalled rollout: %#v", out)
	}
}

func TestToolValidationAndAPIErrorCategories(t *testing.T) {
	cs, client := newFixture()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}

	// Input validation errors -> CategoryInvalidInput.
	invalid := []struct {
		tool  string
		input map[string]any
	}{
		{k8stools.DeploymentStatus, map[string]any{}},
		{k8stools.RolloutStatus, map[string]any{"deployment": 123}},
		{k8stools.PodStatus, map[string]any{"namespace": 123}},
		{k8stools.PodStatus, map[string]any{"pod": "a", "deployment": "web"}},
		{k8stools.PodStatus, map[string]any{"label_selector": "===bad"}},
		{k8stools.PodEvents, map[string]any{"pod": "a", "deployment": "web"}},
		{k8stools.PodEvents, map[string]any{"limit": "ten"}},
	}
	for _, tc := range invalid {
		_, err := registry.Execute(context.Background(), tc.tool, tc.input)
		if !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("Execute(%q, %#v) = %v, want ErrInvalidInput", tc.tool, tc.input, err)
		}
	}

	// Missing resource -> CategoryExecution (business failure).
	_, err := registry.Execute(context.Background(), k8stools.DeploymentStatus, map[string]any{"deployment": "absent"})
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) || toolErr.Category != tools.CategoryExecution {
		t.Errorf("missing deployment error = %v, want CategoryExecution", err)
	}

	// Permission error -> CategoryExecution; timeout -> CategoryTimeout.
	cs.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, "web", errors.New("denied"))
	})
	_, err = registry.Execute(context.Background(), k8stools.DeploymentStatus, map[string]any{"deployment": "web"})
	if !errors.As(err, &toolErr) || toolErr.Category != tools.CategoryExecution {
		t.Errorf("forbidden error = %v, want CategoryExecution", err)
	}
	cs.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServerTimeout(schema.GroupResource{Resource: "deployments"}, "get", 1)
	})
	_, err = registry.Execute(context.Background(), k8stools.DeploymentStatus, map[string]any{"deployment": "web"})
	if !errors.Is(err, tools.ErrTimeout) {
		t.Errorf("timeout error = %v, want ErrTimeout", err)
	}
}
