package integration_test

import (
	"fmt"
	"os"
	"testing"
	"time"

	"opsflow/internal/jenkinsclient"
	"opsflow/internal/k8sclient"
	"opsflow/internal/model"
	"opsflow/internal/promclient"
	"opsflow/internal/tools"
	jenkinstools "opsflow/internal/tools/jenkins"
	k8stools "opsflow/internal/tools/kubernetes"
	promtools "opsflow/internal/tools/prometheus"
)

// The live suite is opt-in via OPSFLOW_INTEGRATION_* environment variables.
// Each test skips when its required variables are unset, so `go test ./...`
// remains deterministic and free of external dependencies. Credentials are
// read from the environment and never logged.
//
//   OPSFLOW_INTEGRATION_KUBECONFIG        path to kubeconfig (empty = default discovery)
//   OPSFLOW_INTEGRATION_NAMESPACE         namespace for K8s queries (default: default)
//   OPSFLOW_INTEGRATION_DEPLOYMENT        deployment name for K8s tools
//   OPSFLOW_INTEGRATION_PROMETHEUS_URL    Prometheus base URL, e.g. http://127.0.0.1:9090
//   OPSFLOW_INTEGRATION_JENKINS_URL       Jenkins base URL, e.g. http://127.0.0.1:8080
//   OPSFLOW_INTEGRATION_JENKINS_JOB       Jenkins job name
//   OPSFLOW_INTEGRATION_JENKINS_USERNAME  optional Jenkins username
//   OPSFLOW_INTEGRATION_JENKINS_API_TOKEN optional Jenkins API token

func requireEnv(t *testing.T, names ...string) map[string]string {
	t.Helper()
	values := make(map[string]string, len(names))
	for _, name := range names {
		v := os.Getenv(name)
		if v == "" {
			t.Skipf("skipping live test: %s is not set", name)
		}
		values[name] = v
	}
	return values
}

// TestLiveKubernetesConnection queries a real cluster via the registered
// Kubernetes tools driven by WorkflowExecutor.
func TestLiveKubernetesConnection(t *testing.T) {
	deployment := requireEnv(t, "OPSFLOW_INTEGRATION_DEPLOYMENT")["OPSFLOW_INTEGRATION_DEPLOYMENT"]
	client, err := k8sclient.New(k8sclient.Config{
		KubeconfigPath: os.Getenv("OPSFLOW_INTEGRATION_KUBECONFIG"),
		Namespace:      os.Getenv("OPSFLOW_INTEGRATION_NAMESPACE"),
		Timeout:        10 * time.Second,
	})
	if err != nil {
		t.Fatalf("k8sclient.New: %v", err)
	}
	state := newIntegrationStore()
	registry := tools.NewToolRegistry(0)
	if err := k8stools.RegisterAll(registry, client); err != nil {
		t.Fatalf("register k8s tools: %v", err)
	}
	exec := newExecutor(t, registry, state)
	defYAML := fmt.Sprintf(`
name: live-k8s
steps:
  - id: diagnose
    tool: kubernetes.diagnose
    timeout: 15s
    config:
      deployment: %q
`, deployment)
	if err := executeYAML(t, exec, registry, "live-k8s", defYAML, nil); err != nil {
		t.Fatalf("Execute live k8s workflow: %v", err)
	}
	run, _ := state.run("live-k8s")
	if run.Status != model.StatusSuccess {
		t.Errorf("run status = %q, want SUCCESS", run.Status)
	}
	step, _ := state.step(fmtStepID("live-k8s", "diagnose"))
	if step.Status != model.StatusSuccess {
		t.Errorf("diagnose step status = %q, want SUCCESS", step.Status)
	}
}

// TestLivePrometheusQuery queries a real Prometheus through WorkflowExecutor.
func TestLivePrometheusQuery(t *testing.T) {
	url := requireEnv(t, "OPSFLOW_INTEGRATION_PROMETHEUS_URL")["OPSFLOW_INTEGRATION_PROMETHEUS_URL"]
	client, err := promclient.New(promclient.Config{URL: url, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("promclient.New: %v", err)
	}
	state := newIntegrationStore()
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("register prometheus tools: %v", err)
	}
	exec := newExecutor(t, registry, state)
	steps := []model.Step{
		{ID: "up", Type: promtools.Query, Timeout: model.Duration(15 * time.Second), Config: model.JSONObject{"template": "up"}},
	}
	if err := executeSteps(t, exec, "live-prom", steps, nil); err != nil {
		t.Fatalf("Execute live prometheus workflow: %v", err)
	}
	step, _ := state.step(fmtStepID("live-prom", "up"))
	if step.Status != model.StatusSuccess {
		t.Errorf("up step status = %q, want SUCCESS", step.Status)
	}
}

// TestLiveJenkinsAPI queries a real Jenkins build through WorkflowExecutor.
func TestLiveJenkinsAPI(t *testing.T) {
	env := requireEnv(t, "OPSFLOW_INTEGRATION_JENKINS_URL", "OPSFLOW_INTEGRATION_JENKINS_JOB")
	client, err := jenkinsclient.New(jenkinsclient.Config{
		URL:         env["OPSFLOW_INTEGRATION_JENKINS_URL"],
		Username:    os.Getenv("OPSFLOW_INTEGRATION_JENKINS_USERNAME"),
		APIToken:    os.Getenv("OPSFLOW_INTEGRATION_JENKINS_API_TOKEN"),
		Timeout:     10 * time.Second,
		MaxLogBytes: 4096,
	})
	if err != nil {
		t.Fatalf("jenkinsclient.New: %v", err)
	}
	state := newIntegrationStore()
	registry := tools.NewToolRegistry(0)
	if err := jenkinstools.RegisterAll(registry, client); err != nil {
		t.Fatalf("register jenkins tools: %v", err)
	}
	exec := newExecutor(t, registry, state)
	steps := []model.Step{
		{ID: "build", Type: jenkinstools.BuildStatus, Timeout: model.Duration(15 * time.Second), Config: model.JSONObject{"job": env["OPSFLOW_INTEGRATION_JENKINS_JOB"]}},
	}
	if err := executeSteps(t, exec, "live-jenkins", steps, nil); err != nil {
		t.Fatalf("Execute live jenkins workflow: %v", err)
	}
	step, _ := state.step(fmtStepID("live-jenkins", "build"))
	if step.Status != model.StatusSuccess {
		t.Errorf("build step status = %q, want SUCCESS", step.Status)
	}
}
