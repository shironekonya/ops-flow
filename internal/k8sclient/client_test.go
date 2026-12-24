package k8sclient_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"opsflow/internal/k8sclient"
	"opsflow/internal/tools"
)

func TestNewWithInterfaceDefaults(t *testing.T) {
	client := k8sclient.NewWithInterface(fake.NewSimpleClientset(), k8sclient.Config{})
	if client.Namespace() != "default" {
		t.Errorf("Namespace = %q, want default", client.Namespace())
	}
	ctx, cancel := client.Context(context.Background())
	defer cancel()
	if _, ok := ctx.Deadline(); !ok {
		t.Error("Context has no deadline")
	}
}

func TestLoadKubeconfig(t *testing.T) {
	kubeconfig := `
apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: https://127.0.0.1:6443
contexts:
- name: test
  context:
    cluster: test
    namespace: ops
    user: test
current-context: test
users:
- name: test
  user:
    token: dummy
`
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}
	client, err := k8sclient.New(k8sclient.Config{KubeconfigPath: path, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if client.Namespace() != "ops" {
		t.Errorf("Namespace = %q, want ops from kubeconfig context", client.Namespace())
	}
}

func TestNewRejectsMissingKubeconfig(t *testing.T) {
	_, err := k8sclient.New(k8sclient.Config{KubeconfigPath: filepath.Join(t.TempDir(), "missing")})
	if err == nil {
		t.Error("New() with missing kubeconfig: got nil error")
	}
}

func TestWrapErrorCategories(t *testing.T) {
	client := k8sclient.NewWithInterface(fake.NewSimpleClientset(), k8sclient.Config{})
	notFound := apierrors.NewNotFound(schema.GroupResource{Resource: "deployments"}, "web")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "web", errors.New("denied"))
	unauthorized := apierrors.NewUnauthorized("bad token")
	serverTimeout := apierrors.NewServerTimeout(schema.GroupResource{Resource: "pods"}, "list", 1)

	cases := []struct {
		name     string
		err      error
		category tools.ErrorCategory
	}{
		{"not found", notFound, tools.CategoryExecution},
		{"forbidden", forbidden, tools.CategoryExecution},
		{"unauthorized", unauthorized, tools.CategoryExecution},
		{"deadline", context.DeadlineExceeded, tools.CategoryTimeout},
		{"server timeout", serverTimeout, tools.CategoryTimeout},
		{"canceled", context.Canceled, tools.CategoryExecution},
		{"unknown", errors.New("boom"), tools.CategoryInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := client.WrapError("kubernetes.pod_status", "kubernetes.pod_status", tc.err)
			var toolErr *tools.ToolError
			if !errors.As(wrapped, &toolErr) {
				t.Fatalf("WrapError = %v, want *ToolError", wrapped)
			}
			if toolErr.Category != tc.category {
				t.Errorf("Category = %q, want %q", toolErr.Category, tc.category)
			}
			if toolErr.Tool != "kubernetes.pod_status" {
				t.Errorf("Tool = %q", toolErr.Tool)
			}
		})
	}
	if err := client.WrapError("t", "r", nil); err != nil {
		t.Errorf("WrapError(nil) = %v, want nil", err)
	}
	existing := &tools.ToolError{Category: tools.CategoryInvalidInput, Tool: "t"}
	if got := client.WrapError("other", "r", existing); got != existing {
		t.Errorf("WrapError(existing) = %v, want original ToolError", got)
	}
}

func TestFakeReactorForbidden(t *testing.T) {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, "web", errors.New("denied"))
	})
	client := k8sclient.NewWithInterface(cs, k8sclient.Config{})
	_, err := client.Interface().AppsV1().Deployments("default").Get(context.Background(), "web", metav1.GetOptions{})
	if err == nil {
		t.Fatal("expected forbidden error from fake reactor")
	}
	var toolErr *tools.ToolError
	wrapped := client.WrapError("kubernetes.deployment_status", "kubernetes.deployment_status", err)
	if !errors.As(wrapped, &toolErr) || toolErr.Category != tools.CategoryExecution {
		t.Errorf("unexpected category: %v", wrapped)
	}
}
