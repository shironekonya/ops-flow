package k8sclient_test

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"ops-platform/internal/k8sclient"
)

const (
	ns   = "ops-verify"
	name = "demo-app"
)

func newDeployment(containers ...corev1.Container) *appsv1.Deployment {
	replicas := int32(2)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Generation: 1},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": name}},
				Spec:       corev1.PodSpec{Containers: containers},
			},
		},
	}
}

func readyStatus(desired int32) appsv1.DeploymentStatus {
	return appsv1.DeploymentStatus{
		ObservedGeneration: 1,
		Replicas:           desired,
		UpdatedReplicas:    desired,
		AvailableReplicas:  desired,
		ReadyReplicas:      desired,
	}
}

func TestSetImageUpdatesAndReturnsPrevious(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.25-alpine"})
	cs := fake.NewSimpleClientset(deploy)
	c := k8sclient.NewWithClientset(cs)
	ctx := context.Background()

	previous, err := c.SetImage(ctx, ns, name, "", "nginx:1.26-alpine")
	if err != nil {
		t.Fatalf("set image: %v", err)
	}
	if previous != "nginx:1.25-alpine" {
		t.Fatalf("previous image = %q", previous)
	}

	got, err := cs.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	if image := got.Spec.Template.Spec.Containers[0].Image; image != "nginx:1.26-alpine" {
		t.Fatalf("deployment image = %q", image)
	}
}

func TestSetImageSkipsUpdateWhenUnchanged(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.25-alpine"})
	cs := fake.NewSimpleClientset(deploy)
	c := k8sclient.NewWithClientset(cs)

	before := len(cs.Actions())
	previous, err := c.SetImage(context.Background(), ns, name, "app", "nginx:1.25-alpine")
	if err != nil {
		t.Fatalf("set image: %v", err)
	}
	if previous != "nginx:1.25-alpine" {
		t.Fatalf("previous image = %q", previous)
	}
	for _, action := range cs.Actions()[before:] {
		if action.GetVerb() == "update" {
			t.Fatalf("unchanged image should not trigger an update, actions: %v", action)
		}
	}
}

func TestSetImageUnknownContainer(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.25-alpine"})
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(deploy))

	_, err := c.SetImage(context.Background(), ns, name, "sidecar", "busybox:1.36")
	if err == nil || !strings.Contains(err.Error(), `container "sidecar" not found`) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetImageRequiresContainerNameWithMultipleContainers(t *testing.T) {
	deploy := newDeployment(
		corev1.Container{Name: "app", Image: "nginx:1.25-alpine"},
		corev1.Container{Name: "sidecar", Image: "busybox:1.36"},
	)
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(deploy))
	ctx := context.Background()

	if _, err := c.SetImage(ctx, ns, name, "", "nginx:1.26-alpine"); err == nil ||
		!strings.Contains(err.Error(), "pass the container name") {
		t.Fatalf("err = %v", err)
	}

	previous, err := c.SetImage(ctx, ns, name, "sidecar", "busybox:1.37")
	if err != nil {
		t.Fatalf("set sidecar image: %v", err)
	}
	if previous != "busybox:1.36" {
		t.Fatalf("previous image = %q", previous)
	}
}

func TestSetImageRejectsEmptyImage(t *testing.T) {
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(newDeployment(corev1.Container{Name: "app"})))
	if _, err := c.SetImage(context.Background(), ns, name, "app", " "); err == nil {
		t.Fatal("empty image should be rejected")
	}
}

func TestContainerImage(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.25-alpine"})
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(deploy))

	image, err := c.ContainerImage(context.Background(), ns, name, "app")
	if err != nil {
		t.Fatalf("container image: %v", err)
	}
	if image != "nginx:1.25-alpine" {
		t.Fatalf("image = %q", image)
	}
}

func TestWaitReadyReturnsStatus(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.26-alpine"})
	deploy.Status = readyStatus(2)
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(deploy))

	status, err := c.WaitReady(context.Background(), ns, name, time.Second, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("wait ready: %v", err)
	}
	if status.Desired != 2 || status.Available != 2 || status.Updated != 2 {
		t.Fatalf("unexpected status: %s", status)
	}
}

func TestWaitReadyTimesOut(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.26-alpine"})
	deploy.Status = appsv1.DeploymentStatus{
		ObservedGeneration: 1,
		Replicas:           2,
		UpdatedReplicas:    1,
		AvailableReplicas:  1,
	}
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(deploy))

	status, err := c.WaitReady(context.Background(), ns, name, 80*time.Millisecond, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "not ready within") {
		t.Fatalf("err = %v, want timeout", err)
	}
	if status == nil || status.Updated != 1 {
		t.Fatalf("last status should be returned, got %+v", status)
	}
}

func TestWaitReadyRejectsStaleGeneration(t *testing.T) {
	deploy := newDeployment(corev1.Container{Name: "app", Image: "nginx:1.26-alpine"})
	deploy.Generation = 3
	deploy.Status = readyStatus(2)
	deploy.Status.ObservedGeneration = 2 // controller 尚未观察到最新 spec
	c := k8sclient.NewWithClientset(fake.NewSimpleClientset(deploy))

	if _, err := c.WaitReady(context.Background(), ns, name, 60*time.Millisecond, 10*time.Millisecond); err == nil {
		t.Fatal("stale generation should not be treated as ready")
	}
}
