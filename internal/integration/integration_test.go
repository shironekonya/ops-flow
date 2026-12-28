package integration_test

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	"opsflow/internal/executor"
	"opsflow/internal/model"
)

// chainWorkflowYAML invokes all three adapters in one sequential workflow.
// Each step's Config supplies its own tool parameters because step input is
// replaced by the previous step's output.
const chainWorkflowYAML = `
name: release-verify
version: 1
max_execution_time: 10s
steps:
  - id: k8s-check
    tool: kubernetes.diagnose
    timeout: 3s
    config:
      deployment: deploy-app
      namespace: default
  - id: prometheus-error-rate
    tool: prometheus.query
    timeout: 3s
    config:
      template: http_error_rate
      template_vars:
        namespace: ops
  - id: jenkins-build
    tool: jenkins.build_status
    timeout: 3s
    config:
      job: deploy-app
`

func TestWorkflowChainsAllThreeTools(t *testing.T) {
	b := newTestbed(t)
	if err := b.runYAML(t, "chain-1", chainWorkflowYAML, map[string]any{"release": "v1"}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	run, ok := b.store.run("chain-1")
	if !ok || run.Status != model.StatusSuccess {
		t.Fatalf("workflow run = %+v (found=%v), want SUCCESS", run, ok)
	}

	k8sStep, ok := b.store.step(fmtStepID("chain-1", "k8s-check"))
	if !ok || k8sStep.Status != model.StatusSuccess || k8sStep.Attempts != 1 {
		t.Fatalf("k8s step = %+v", k8sStep)
	}
	if k8sStep.Output["healthy"] != true || k8sStep.Output["fault_count"] != 0 {
		t.Errorf("k8s output = %+v, want healthy with no faults", k8sStep.Output)
	}

	promStep, ok := b.store.step(fmtStepID("chain-1", "prometheus-error-rate"))
	if !ok || promStep.Status != model.StatusSuccess || promStep.Attempts != 1 {
		t.Fatalf("prometheus step = %+v", promStep)
	}
	if promStep.Output["count"] != 1 || promStep.Output["result_type"] != "vector" {
		t.Errorf("prometheus output = %+v", promStep.Output)
	}
	if promStep.Output["query"] != `sum(rate(http_requests_total{status=~"5..",namespace="ops"}[5m])) / clamp_min(sum(rate(http_requests_total{namespace="ops"}[5m])), 1e-9)` {
		t.Errorf("prometheus resolved query = %v", promStep.Output["query"])
	}

	jenkinsStep, ok := b.store.step(fmtStepID("chain-1", "jenkins-build"))
	if !ok || jenkinsStep.Status != model.StatusSuccess || jenkinsStep.Attempts != 1 {
		t.Fatalf("jenkins step = %+v", jenkinsStep)
	}
	if jenkinsStep.Output["result"] != "SUCCESS" || jenkinsStep.Output["number"] != 42 {
		t.Errorf("jenkins output = %+v", jenkinsStep.Output)
	}
}

func TestKubernetesConnectionAndFaults(t *testing.T) {
	b := newTestbed(t)
	steps := []model.Step{
		{ID: "k8s-ok", Type: "kubernetes.diagnose", Timeout: model.Duration(time.Second), Config: model.JSONObject{"deployment": "deploy-app"}},
		{ID: "k8s-missing", Type: "kubernetes.deployment_status", OnFailure: model.FailurePolicySkip, Timeout: model.Duration(time.Second), Config: model.JSONObject{"deployment": "does-not-exist"}},
	}
	err := b.runSteps(t, "k8s-1", steps, nil)
	if err == nil {
		t.Fatal("Execute: got nil error, want recorded missing deployment failure")
	}
	okStep, _ := b.store.step(fmtStepID("k8s-1", "k8s-ok"))
	if okStep.Status != model.StatusSuccess || okStep.Output["healthy"] != true {
		t.Errorf("healthy deployment step = %+v", okStep)
	}
	missingStep, _ := b.store.step(fmtStepID("k8s-1", "k8s-missing"))
	if missingStep.Status != model.StatusFailed || missingStep.Attempts != 1 || missingStep.Error == nil {
		t.Errorf("missing deployment step = %+v, want FAILED with 1 attempt", missingStep)
	}
	if !strings.Contains(*missingStep.Error, "not found") {
		t.Errorf("missing deployment error = %q, want not found", *missingStep.Error)
	}
}

func TestKubernetesReactorTimeoutAndPermission(t *testing.T) {
	b := newTestbed(t)
	b.prependK8sReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewServerTimeout(schema.GroupResource{Resource: "deployments"}, "get", 1)
	})
	steps := []model.Step{
		{ID: "k8s-timeout", Type: "kubernetes.deployment_status", Timeout: model.Duration(time.Second), Config: model.JSONObject{"deployment": "deploy-app"}},
	}
	err := b.runSteps(t, "k8s-timeout", steps, nil)
	if err == nil {
		t.Fatal("Execute: got nil error, want timeout failure")
	}
	var sf *executor.StepFailure
	if !errors.As(err, &sf) || sf.Class != executor.FailureSystem {
		t.Errorf("error = %v, want system StepFailure", err)
	}
	step, _ := b.store.step(fmtStepID("k8s-timeout", "k8s-timeout"))
	if step.Status != model.StatusFailed {
		t.Errorf("step status = %q, want FAILED", step.Status)
	}

	b2 := newTestbed(t)
	b2.prependK8sReactor("get", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, "deploy-app", errors.New("denied"))
	})
	err = b2.runSteps(t, "k8s-forbidden", []model.Step{
		{ID: "k8s-denied", Type: "kubernetes.deployment_status", Retry: 1, Timeout: model.Duration(time.Second), Config: model.JSONObject{"deployment": "deploy-app"}},
	}, nil)
	if err == nil {
		t.Fatal("Execute forbidden: got nil error")
	}
	sf = nil
	if !errors.As(err, &sf) || sf.Class != executor.FailureBusiness || sf.Attempts != 1 {
		t.Errorf("forbidden error = %v, want business failure with 1 attempt", err)
	}
}

func TestPrometheusFocusMetricsAndEmptyResult(t *testing.T) {
	b := newTestbed(t)
	// Each focus metric runs as its own single-step workflow to avoid carrying
	// the previous step's "query" output into the next step's input.
	queries := []struct {
		runID  string
		config model.JSONObject
		want   string
	}{
		{"prom-up", model.JSONObject{"template": "up", "template_vars": map[string]any{"job": "api"}}, `up{job="api"}`},
		{"prom-cpu", model.JSONObject{"template": "container_cpu_usage"}, `sum(rate(container_cpu_usage_seconds_total[5m]))`},
		{"prom-rate", model.JSONObject{"template": "http_error_rate"}, `sum(rate(http_requests_total{status=~"5.."}[5m])) / clamp_min(sum(rate(http_requests_total[5m])), 1e-9)`},
		{"prom-range", model.JSONObject{"query": "up", "start": 1700000000, "end": 1700000015, "step": "15s"}, "up"},
	}
	for _, q := range queries {
		toolType := "prometheus.query"
		if q.runID == "prom-range" {
			toolType = "prometheus.query_range"
		}
		if err := b.runSteps(t, q.runID, []model.Step{
			{ID: "metric", Type: toolType, Timeout: model.Duration(time.Second), Config: q.config},
		}, nil); err != nil {
			t.Fatalf("Execute %s: %v", q.runID, err)
		}
		step, _ := b.store.step(fmtStepID(q.runID, "metric"))
		if step.Output["count"] != 1 || step.Output["query"] != q.want {
			t.Errorf("%s output = %+v, want query %q", q.runID, step.Output, q.want)
		}
		if q.runID == "prom-range" && step.Output["result_type"] != "matrix" {
			t.Errorf("range result_type = %v, want matrix", step.Output["result_type"])
		}
	}

	// Empty instant query result is a successful query with count 0.
	b.setPromHandler(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	})
	if err := b.runSteps(t, "prom-empty", []model.Step{
		{ID: "no-result", Type: "prometheus.query", Timeout: model.Duration(time.Second), Config: model.JSONObject{"query": "absent_metric"}},
	}, nil); err != nil {
		t.Fatalf("Execute empty: %v", err)
	}
	empty, _ := b.store.step(fmtStepID("prom-empty", "no-result"))
	if empty.Status != model.StatusSuccess || empty.Output["count"] != 0 {
		t.Errorf("empty result step = %+v, want SUCCESS with count 0", empty)
	}
}

func TestJenkinsBuildAndLog(t *testing.T) {
	b := newTestbed(t)
	steps := []model.Step{
		{ID: "build", Type: "jenkins.build_status", Timeout: model.Duration(time.Second), Config: model.JSONObject{"job": "deploy-app"}},
		{ID: "log", Type: "jenkins.build_log", Timeout: model.Duration(time.Second), Config: model.JSONObject{"job": "deploy-app", "max_bytes": 10}},
	}
	if err := b.runSteps(t, "jenkins-1", steps, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	build, _ := b.store.step(fmtStepID("jenkins-1", "build"))
	if build.Output["number"] != 42 || build.Output["result"] != "SUCCESS" {
		t.Errorf("build output = %+v", build.Output)
	}
	logStep, _ := b.store.step(fmtStepID("jenkins-1", "log"))
	if logStep.Output["truncated"] != true || logStep.Output["returned_bytes"] != 10 {
		t.Errorf("log output = %+v", logStep.Output)
	}
}

func TestTimeoutPropagation(t *testing.T) {
	b := newTestbed(t)
	b.setPromHandler(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond):
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		case <-r.Context().Done():
		}
	})
	steps := []model.Step{
		{ID: "slow-prom", Type: "prometheus.query", Retry: 1, RetryInterval: model.Duration(time.Millisecond), Timeout: model.Duration(30 * time.Millisecond), Config: model.JSONObject{"query": "up"}},
	}
	err := b.runSteps(t, "timeout-1", steps, nil)
	if err == nil {
		t.Fatal("Execute: got nil error, want timeout failure")
	}
	var sf *executor.StepFailure
	if !errors.As(err, &sf) || sf.Class != executor.FailureSystem || sf.Attempts != 2 {
		t.Errorf("error = %v, want system failure after 2 attempts", err)
	}
	step, _ := b.store.step(fmtStepID("timeout-1", "slow-prom"))
	if step.Status != model.StatusFailed || step.Attempts != 2 || step.Error == nil || !strings.Contains(*step.Error, "timeout") {
		t.Errorf("timeout step = %+v", step)
	}

	// Workflow-level max_execution_time bounds the whole run.
	b2 := newTestbed(t)
	b2.setJenkinsHandler(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(400 * time.Millisecond):
			writeJSON(w, `{"name":"deploy-app","lastBuildNumber":42}`)
		case <-r.Context().Done():
		}
	})
	defYAML := `
name: bounded
max_execution_time: 40ms
steps:
  - id: slow-jenkins
    tool: jenkins.build_status
    timeout: 2s
    config:
      job: deploy-app
`
	if err := b2.runYAML(t, "deadline-1", defYAML, nil); err == nil {
		t.Fatal("Execute with max_execution_time: got nil error")
	}
	run, _ := b2.store.run("deadline-1")
	if run.Status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", run.Status)
	}
}

func TestAuthenticationFailurePropagation(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(*testbed)
		stepType string
		config   model.JSONObject
	}{
		{
			name: "jenkins_401",
			setup: func(b *testbed) {
				b.setJenkinsHandler(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusUnauthorized)
				})
			},
			stepType: "jenkins.job_status",
			config:   model.JSONObject{"job": "deploy-app"},
		},
		{
			name: "prometheus_401",
			setup: func(b *testbed) {
				b.setPromHandler(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusUnauthorized)
				})
			},
			stepType: "prometheus.query",
			config:   model.JSONObject{"query": "up"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newTestbed(t)
			tc.setup(b)
			err := b.runSteps(t, "auth-"+tc.name, []model.Step{
				{ID: "auth-step", Type: tc.stepType, Retry: 2, Timeout: model.Duration(time.Second), Config: tc.config},
			}, nil)
			if err == nil {
				t.Fatal("Execute: got nil error")
			}
			var sf *executor.StepFailure
			if !errors.As(err, &sf) || sf.Class != executor.FailureBusiness || sf.Attempts != 1 {
				t.Errorf("error = %v, want business failure with 1 attempt", err)
			}
			if strings.Contains(err.Error(), "test-token") {
				t.Errorf("error leaked credential: %v", err)
			}
			step, _ := b.store.step(fmtStepID("auth-"+tc.name, "auth-step"))
			if step.Status != model.StatusFailed || step.Attempts != 1 || step.Error == nil {
				t.Errorf("auth step = %+v", step)
			}
		})
	}
}

func TestResourceNotFoundPropagation(t *testing.T) {
	b := newTestbed(t)
	// K8s missing namespace / deployment and Jenkins missing build.
	steps := []model.Step{
		{ID: "k8s-404", Type: "kubernetes.deployment_status", Retry: 1, Timeout: model.Duration(time.Second), Config: model.JSONObject{"deployment": "missing", "namespace": "no-such-ns"}},
		{ID: "jenkins-404", Type: "jenkins.build_status", OnFailure: model.FailurePolicySkip, Retry: 1, Timeout: model.Duration(time.Second), Config: model.JSONObject{"job": "deploy-app", "build_number": 999}},
	}
	err := b.runSteps(t, "notfound-1", steps, nil)
	if err == nil {
		t.Fatal("Execute: got nil error")
	}
	var sf *executor.StepFailure
	if !errors.As(err, &sf) || sf.Class != executor.FailureBusiness || sf.Attempts != 1 {
		t.Errorf("error = %v, want business failure with 1 attempt", err)
	}
	// First step terminates the run so the second step is not executed.
	if _, ok := b.store.step(fmtStepID("notfound-1", "jenkins-404")); ok {
		t.Error("expected jenkins-404 step not to run after fail-fast")
	}

	// Isolated Jenkins 404 propagates into StepRun.Error without retries.
	b.setJenkinsHandler(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	err = b.runSteps(t, "notfound-2", []model.Step{
		{ID: "jenkins-missing", Type: "jenkins.build_status", Retry: 2, Timeout: model.Duration(time.Second), Config: model.JSONObject{"job": "missing", "build_number": 1}},
	}, nil)
	if err == nil {
		t.Fatal("Execute jenkins 404: got nil error")
	}
	sf = nil
	if !errors.As(err, &sf) || sf.Class != executor.FailureBusiness || sf.Attempts != 1 {
		t.Errorf("jenkins 404 error = %v, want business failure with 1 attempt", err)
	}
}

func TestMalformedAndServerErrorResponses(t *testing.T) {
	b := newTestbed(t)
	b.setJenkinsHandler(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	})
	err := b.runSteps(t, "malformed-1", []model.Step{
		{ID: "bad-json", Type: "jenkins.build_status", Timeout: model.Duration(time.Second), Config: model.JSONObject{"job": "deploy-app", "build_number": 42}},
	}, nil)
	if err == nil {
		t.Fatal("Execute malformed: got nil error")
	}
	var sf *executor.StepFailure
	if !errors.As(err, &sf) || sf.Class != executor.FailureSystem {
		t.Errorf("malformed response error = %v, want system failure", err)
	}

	// Transient 500 is retried by the executor and succeeds once recovered.
	var calls atomic.Int32
	b2 := newTestbed(t)
	b2.setPromHandler(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		defaultPromHandler(w, r)
	})
	if err := b2.runSteps(t, "retry-1", []model.Step{
		{ID: "flaky-prom", Type: "prometheus.query", Retry: 2, RetryInterval: model.Duration(time.Millisecond), Timeout: model.Duration(time.Second), Config: model.JSONObject{"query": "up"}},
	}, nil); err != nil {
		t.Fatalf("Execute with transient 500: %v", err)
	}
	step, _ := b2.store.step(fmtStepID("retry-1", "flaky-prom"))
	if step.Status != model.StatusSuccess || step.Attempts != 2 {
		t.Errorf("retry step = %+v, want SUCCESS with 2 attempts", step)
	}
}

func TestSkipFailurePolicyAcrossTools(t *testing.T) {
	b := newTestbed(t)
	b.setPromHandler(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	})
	defYAML := `
name: skip-check
steps:
  - id: k8s-check
    tool: kubernetes.diagnose
    timeout: 2s
    config:
      deployment: deploy-app
  - id: prom-check
    tool: prometheus.query
    on_failure: skip
    timeout: 2s
    config:
      query: up
  - id: jenkins-check
    tool: jenkins.build_status
    timeout: 2s
    config:
      job: deploy-app
`
	err := b.runYAML(t, "skip-1", defYAML, nil)
	if err == nil {
		t.Fatal("Execute: got nil error, want recorded failure")
	}
	run, _ := b.store.run("skip-1")
	if run.Status != model.StatusFailed {
		t.Errorf("run status = %q, want FAILED", run.Status)
	}
	k8s, _ := b.store.step(fmtStepID("skip-1", "k8s-check"))
	prom, _ := b.store.step(fmtStepID("skip-1", "prom-check"))
	jenkins, _ := b.store.step(fmtStepID("skip-1", "jenkins-check"))
	if k8s.Status != model.StatusSuccess || prom.Status != model.StatusFailed || jenkins.Status != model.StatusSuccess {
		t.Errorf("step statuses = %q / %q / %q, want SUCCESS / FAILED / SUCCESS", k8s.Status, prom.Status, jenkins.Status)
	}
}
