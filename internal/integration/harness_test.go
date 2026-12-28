// Package integration verifies that the Kubernetes, Prometheus and Jenkins
// tool adapters are dispatched uniformly by WorkflowExecutor, and that failures
// from each infrastructure propagate through the execution records.
package integration_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"opsflow/internal/executor"
	"opsflow/internal/jenkinsclient"
	"opsflow/internal/k8sclient"
	"opsflow/internal/model"
	"opsflow/internal/promclient"
	"opsflow/internal/tools"
	jenkinstools "opsflow/internal/tools/jenkins"
	k8stools "opsflow/internal/tools/kubernetes"
	promtools "opsflow/internal/tools/prometheus"
	"opsflow/internal/workflow"
)

// integrationStore holds the final state of workflow runs and step runs.
type integrationStore struct {
	mu    sync.Mutex
	runs  map[string]model.WorkflowRun
	steps map[string]model.StepRun
}

func newIntegrationStore() *integrationStore {
	return &integrationStore{
		runs:  make(map[string]model.WorkflowRun),
		steps: make(map[string]model.StepRun),
	}
}

// runStore satisfies executor.WorkflowRunStore.
type runStore struct{ state *integrationStore }

func (s runStore) Create(ctx context.Context, run *model.WorkflowRun) error {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	s.state.runs[run.ID] = *run
	return nil
}

func (s runStore) Update(ctx context.Context, run *model.WorkflowRun) error {
	return s.Create(ctx, run)
}

// stepStore satisfies executor.StepRunStore.
type stepStore struct{ state *integrationStore }

func (s stepStore) Create(ctx context.Context, sr *model.StepRun) error {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	s.state.steps[sr.ID] = *sr
	return nil
}

func (s stepStore) Update(ctx context.Context, sr *model.StepRun) error {
	return s.Create(ctx, sr)
}

func (s *integrationStore) step(id string) (model.StepRun, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sr, ok := s.steps[id]
	return sr, ok
}

func (s *integrationStore) run(id string) (model.WorkflowRun, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[id]
	return r, ok
}

// testbed wires all three real adapters to deterministic fake infrastructure
// and drives them through the real WorkflowExecutor.
type testbed struct {
	store          *integrationStore
	registry       *tools.ToolRegistry
	exec           *executor.WorkflowExecutor
	k8s            *fake.Clientset
	promHandler    func(http.ResponseWriter, *http.Request)
	jenkinsHandler func(http.ResponseWriter, *http.Request)
}

func newTestbed(t *testing.T) *testbed {
	t.Helper()
	b := &testbed{store: newIntegrationStore()}
	b.promHandler = defaultPromHandler
	b.jenkinsHandler = defaultJenkinsHandler

	promServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.promHandler(w, r)
	}))
	t.Cleanup(promServer.Close)
	jenkinsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.jenkinsHandler(w, r)
	}))
	t.Cleanup(jenkinsServer.Close)

	b.k8s = fake.NewSimpleClientset(healthyK8sObjects()...)

	promClient, err := promclient.New(promclient.Config{URL: promServer.URL, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("promclient.New: %v", err)
	}
	jenkinsClient, err := jenkinsclient.New(jenkinsclient.Config{
		URL:         jenkinsServer.URL,
		Username:    "opsflow",
		APIToken:    "test-token",
		Timeout:     2 * time.Second,
		MaxLogBytes: 64,
	})
	if err != nil {
		t.Fatalf("jenkinsclient.New: %v", err)
	}
	k8sClient := k8sclient.NewWithInterface(b.k8s, k8sclient.Config{Namespace: "default", Timeout: 2 * time.Second})

	b.registry = tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(b.registry, k8sClient); err != nil {
		t.Fatalf("register k8s tools: %v", err)
	}
	if err := promtools.RegisterAll(b.registry, promClient); err != nil {
		t.Fatalf("register prometheus tools: %v", err)
	}
	if err := jenkinstools.RegisterAll(b.registry, jenkinsClient); err != nil {
		t.Fatalf("register jenkins tools: %v", err)
	}

	b.exec = newExecutor(t, b.registry, b.store)
	return b
}

// runYAML parses a workflow definition, verifies all referenced tools are
// registered, converts it to the execution model and runs it.
func (b *testbed) runYAML(t *testing.T, runID string, defYAML string, input map[string]any) error {
	t.Helper()
	return executeYAML(t, b.exec, b.registry, runID, defYAML, input)
}

func (b *testbed) runSteps(t *testing.T, runID string, steps []model.Step, input map[string]any) error {
	t.Helper()
	return executeSteps(t, b.exec, runID, steps, input)
}

func executeYAML(t *testing.T, exec *executor.WorkflowExecutor, registry *tools.ToolRegistry, runID, defYAML string, input map[string]any) error {
	t.Helper()
	def, err := workflow.Parse([]byte(defYAML))
	if err != nil {
		t.Fatalf("workflow.Parse: %v", err)
	}
	if err := def.ValidateTools(registry); err != nil {
		t.Fatalf("ValidateTools: %v", err)
	}
	wf := def.ToModel()
	return exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:            runID,
		WorkflowID:       "wf-" + runID,
		Steps:            wf.Steps,
		Input:            input,
		MaxExecutionTime: wf.MaxExecutionTime,
	})
}

func executeSteps(t *testing.T, exec *executor.WorkflowExecutor, runID string, steps []model.Step, input map[string]any) error {
	t.Helper()
	return exec.Execute(context.Background(), executor.ExecuteRequest{
		RunID:      runID,
		WorkflowID: "wf-" + runID,
		Steps:      steps,
		Input:      input,
	})
}

// newExecutor wires the shared in-memory stores to a WorkflowExecutor.
func newExecutor(t *testing.T, registry *tools.ToolRegistry, state *integrationStore) *executor.WorkflowExecutor {
	t.Helper()
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	exec, err := executor.NewWorkflowExecutor(stepExec, runStore{state}, stepStore{state})
	if err != nil {
		t.Fatalf("NewWorkflowExecutor: %v", err)
	}
	return exec
}

func (b *testbed) setPromHandler(fn func(http.ResponseWriter, *http.Request)) {
	b.promHandler = fn
}

func (b *testbed) setJenkinsHandler(fn func(http.ResponseWriter, *http.Request)) {
	b.jenkinsHandler = fn
}

func (b *testbed) prependK8sReactor(verb, resource string, fn k8stesting.ReactionFunc) {
	b.k8s.PrependReactor(verb, resource, fn)
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}

func defaultPromHandler(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/query_range") {
		writeJSON(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"job":"api"},"values":[[1700000000,"1"],[1700000015,"1"]]}]}}`)
		return
	}
	query := r.URL.Query().Get("query")
	switch {
	case strings.HasPrefix(query, "up"):
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"api"},"value":[1700000000,"1"]}]}}`)
	case strings.Contains(query, "http_requests_total"):
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"0.0125"]}]}}`)
	case strings.Contains(query, "container_cpu_usage_seconds_total"):
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"0.42"]}]}}`)
	case strings.Contains(query, "container_memory_working_set_bytes"):
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"128"]}]}}`)
	default:
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}
}

var (
	jenkinsBuildPathRe = regexp.MustCompile(`^/job/[^/]+/(\d+)/api/json$`)
	jenkinsLogPathRe   = regexp.MustCompile(`^/job/[^/]+/(\d+)/consoleText$`)
)

func defaultJenkinsHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case jenkinsBuildPathRe.MatchString(r.URL.Path):
		writeJSON(w, `{"number":42,"result":"SUCCESS","building":false,"duration":900,"timestamp":1700000000000,"url":"http://jenkins/job/deploy-app/42/","actions":[{"parameters":[{"name":"version","value":"1.2.3"}]}]}`)
	case jenkinsLogPathRe.MatchString(r.URL.Path):
		_, _ = w.Write([]byte("0123456789abcdefghijklmnopqrstuvwxyz"))
	case strings.HasSuffix(r.URL.Path, "/api/json"):
		writeJSON(w, `{"name":"deploy-app","fullName":"deploy-app","color":"blue","buildable":true,"lastBuildNumber":42,"lastCompletedBuildNumber":42,"lastSuccessfulBuildNumber":42}`)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func healthyK8sObjects() []runtime.Object {
	labels := map[string]string{"app": "deploy-app"}
	return []runtime.Object{
		&appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{Name: "deploy-app", Namespace: "default", UID: "dep-uid-1"},
			Spec: appsv1.DeploymentSpec{
				Replicas: int32Ptr(2),
				Selector: &metav1.LabelSelector{MatchLabels: labels},
			},
			Status: appsv1.DeploymentStatus{
				ObservedGeneration: 1,
				Replicas:           2,
				ReadyReplicas:      2,
				AvailableReplicas:  2,
				UpdatedReplicas:    2,
				Conditions: []appsv1.DeploymentCondition{
					{Type: appsv1.DeploymentAvailable, Status: corev1.ConditionTrue},
					{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue},
				},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name: "deploy-app-1", Namespace: "default", Labels: labels,
				OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-1", Name: "deploy-app"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", Ready: true, RestartCount: 0, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name: "deploy-app-2", Namespace: "default", Labels: labels,
				OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-1", Name: "deploy-app"}},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", Ready: true, RestartCount: 0, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
				},
			},
		},
		&appsv1.ReplicaSet{
			ObjectMeta: metav1.ObjectMeta{
				Name: "deploy-app-rs", Namespace: "default", Labels: labels,
				OwnerReferences: []metav1.OwnerReference{{UID: "dep-uid-1", Name: "deploy-app"}},
			},
			Status: appsv1.ReplicaSetStatus{Replicas: 2, ReadyReplicas: 2, AvailableReplicas: 2},
		},
		&corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: "deploy-app-event", Namespace: "default"},
			InvolvedObject: corev1.ObjectReference{Name: "deploy-app-1", Namespace: "default"},
			Type:           "Normal", Reason: "Started", Message: "Started container app", Count: 1,
		},
	}
}

func int32Ptr(v int32) *int32 { return &v }

func fmtStepID(runID, stepID string) string { return fmt.Sprintf("%s/%s", runID, stepID) }
