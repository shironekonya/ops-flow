package report

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"opsflow/internal/model"
)

func testNow() time.Time { return time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC) }

func stepDef(id, tool string) model.Step {
	return model.Step{ID: id, Type: tool, Timeout: model.Duration(time.Second)}
}

func stepSuccess(id string, output map[string]any) model.StepRun {
	return model.StepRun{ID: "run-1/" + id, RunID: "run-1", StepID: id, Status: model.StatusSuccess, Output: model.JSONObject(output), Attempts: 1}
}

func stepFailed(id string, errMsg string) model.StepRun {
	return model.StepRun{ID: "run-1/" + id, RunID: "run-1", StepID: id, Status: model.StatusFailed, Error: &errMsg, Attempts: 2}
}

func healthyReleaseOutput() map[string]any {
	return map[string]any{
		"deployment":    "deploy-app",
		"namespace":     "prod",
		"healthy":       true,
		"status":        "ready",
		"timed_out":     false,
		"attempts":      3,
		"elapsed_ms":    120,
		"failed_checks": []string{},
		"reason":        "all release checks passed",
	}
}

func failedReleaseOutput() map[string]any {
	return map[string]any{
		"deployment":    "deploy-app",
		"namespace":     "prod",
		"healthy":       false,
		"status":        "timeout",
		"timed_out":     true,
		"attempts":      30,
		"elapsed_ms":    60000,
		"failed_checks": []string{"pods_ready", "restart_count"},
		"reason":        "release check timed out",
	}
}

func healthyMetricsOutput() map[string]any {
	return map[string]any{
		"healthy":         true,
		"status":          "passed",
		"reason":          "all 4 metric checks passed",
		"samples":         3,
		"elapsed_ms":      2200,
		"failed_metrics":  []string{},
		"no_data_metrics": []string{},
		"metrics": []map[string]any{
			{"name": "availability", "status": "passed", "reason": "ok", "unit": "ratio", "value": 1.0, "threshold": 1.0, "threshold_type": "min", "message": "availability ok"},
			{"name": "http_error_rate", "status": "passed", "reason": "ok", "unit": "ratio", "value": 0.01, "threshold": 0.05, "threshold_type": "max", "message": "error rate ok"},
		},
	}
}

func failedMetricsOutput() map[string]any {
	return map[string]any{
		"healthy":         false,
		"status":          "failed",
		"reason":          "2 of 4 metric checks failed: cpu, memory; no data: availability",
		"samples":         3,
		"elapsed_ms":      2300,
		"failed_metrics":  []string{"cpu", "memory"},
		"no_data_metrics": []string{"availability"},
		"metrics": []map[string]any{
			{"name": "availability", "status": "no_data", "reason": "no_data", "unit": "ratio", "value": nil, "threshold": 1.0, "threshold_type": "min", "message": "no data"},
			{"name": "cpu", "status": "failed", "reason": "threshold_exceeded", "unit": "cores", "value": 2.5, "threshold": 1.0, "threshold_type": "max", "message": "cpu exceeds"},
		},
	}
}

func baseRun(status model.Status) *model.WorkflowRun {
	started := testNow().Add(-1500 * time.Millisecond)
	finished := testNow()
	return &model.WorkflowRun{
		ID:         "run-1",
		WorkflowID: "wf-1",
		Status:     status,
		StartedAt:  &started,
		FinishedAt: &finished,
		CreatedAt:  started,
	}
}

func TestBuildAllPassed(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{
		stepDef("diagnose", ToolKubernetesDiagnose),
		stepDef("readiness", ToolKubernetesReleaseCheck),
		stepDef("metrics", ToolPrometheusMetricsCheck),
	}
	run.Input = model.JSONObject{
		"job_name":     "deploy-app",
		"build_number": 101,
		"application":  "deploy-app",
		"environment":  "prod",
		"status":       "SUCCESS",
		"build_url":    "https://jenkins.internal/job/deploy-app/101/",
	}
	steps := []model.StepRun{
		stepSuccess("metrics", healthyMetricsOutput()),
		stepSuccess("readiness", healthyReleaseOutput()),
		stepSuccess("diagnose", map[string]any{
			"deployment":  "deploy-app",
			"namespace":   "prod",
			"healthy":     true,
			"fault_count": 0,
			"faults":      []map[string]any{},
		}),
	}

	rep := Build(run, steps, testNow())
	if rep == nil {
		t.Fatal("Build() = nil")
	}
	if rep.Result != ResultPassed || !rep.Healthy {
		t.Errorf("Result/Healthy = %s/%v, want passed/true", rep.Result, rep.Healthy)
	}
	if len(rep.Reasons) != 0 {
		t.Errorf("Reasons = %#v, want empty", rep.Reasons)
	}
	if rep.DurationMS != 1500 {
		t.Errorf("DurationMS = %d, want 1500", rep.DurationMS)
	}
	if rep.Release == nil {
		t.Fatal("Release = nil, want parsed release info")
	}
	if rep.Release.JobName != "deploy-app" || rep.Release.BuildNumber != 101 || rep.Release.Environment != "prod" || rep.Release.BuildStatus != "SUCCESS" {
		t.Errorf("unexpected release info: %#v", rep.Release)
	}
	if !rep.Kubernetes.Checked || !rep.Kubernetes.Healthy || len(rep.Kubernetes.Checks) != 1 || len(rep.Kubernetes.Diagnosis) != 1 {
		t.Errorf("unexpected kubernetes summary: %#v", rep.Kubernetes)
	}
	if !rep.Prometheus.Checked || !rep.Prometheus.Healthy || len(rep.Prometheus.Checks) != 1 {
		t.Errorf("unexpected prometheus summary: %#v", rep.Prometheus)
	}
	// Steps must be aggregated in workflow definition order regardless of input order.
	if rep.Kubernetes.Checks[0].StepID != "readiness" || rep.Prometheus.Checks[0].StepID != "metrics" {
		t.Errorf("step order not preserved: %#v %#v", rep.Kubernetes.Checks, rep.Prometheus.Checks)
	}
	wantSummary := "发布验证通过：Kubernetes 发布检查通过（1 项）；Kubernetes 故障诊断无异常；Prometheus 指标检查通过"
	if rep.Summary != wantSummary {
		t.Errorf("Summary = %q, want %q", rep.Summary, wantSummary)
	}
	if len(rep.FailedSteps) != 0 {
		t.Errorf("FailedSteps = %#v, want empty", rep.FailedSteps)
	}
	if !rep.GeneratedAt.Equal(testNow()) {
		t.Errorf("GeneratedAt = %v, want %v", rep.GeneratedAt, testNow())
	}
}

func TestBuildKubernetesCheckFailed(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}

	rep := Build(run, []model.StepRun{stepSuccess("readiness", failedReleaseOutput())}, testNow())
	if rep.Result != ResultFailed || rep.Healthy {
		t.Fatalf("Result/Healthy = %s/%v, want failed/false", rep.Result, rep.Healthy)
	}
	if len(rep.Reasons) != 1 || rep.Reasons[0].Code != ReasonKubernetesUnhealthy {
		t.Fatalf("Reasons = %#v, want single kubernetes_unhealthy", rep.Reasons)
	}
	msg := rep.Reasons[0].Message
	for _, want := range []string{"超时", "步骤 readiness", "Deployment prod/deploy-app", "pods_ready, restart_count"} {
		if !strings.Contains(msg, want) {
			t.Errorf("reason message %q missing %q", msg, want)
		}
	}
	check := rep.Kubernetes.Checks[0]
	if check.Healthy || !check.TimedOut || check.Status != "timeout" || check.Attempts != 30 || check.ElapsedMS != 60000 {
		t.Errorf("unexpected kubernetes check: %#v", check)
	}
	if rep.Kubernetes.Healthy {
		t.Error("Kubernetes.Healthy = true, want false")
	}
	if !strings.HasPrefix(rep.Summary, "发布验证失败：") {
		t.Errorf("Summary = %q, want failed prefix", rep.Summary)
	}
}

func TestBuildPrometheusFailedAndNoData(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("metrics", ToolPrometheusMetricsCheck)}

	rep := Build(run, []model.StepRun{stepSuccess("metrics", failedMetricsOutput())}, testNow())
	if rep.Result != ResultFailed || len(rep.Reasons) != 1 || rep.Reasons[0].Code != ReasonPromUnhealthy {
		t.Fatalf("Result = %s, Reasons = %#v", rep.Result, rep.Reasons)
	}
	msg := rep.Reasons[0].Message
	for _, want := range []string{"步骤 metrics", "失败指标 cpu, memory", "无数据指标 availability"} {
		if !strings.Contains(msg, want) {
			t.Errorf("reason message %q missing %q", msg, want)
		}
	}
	check := rep.Prometheus.Checks[0]
	if check.Healthy || check.Status != "failed" || len(check.FailedMetrics) != 2 || len(check.NoDataMetrics) != 1 {
		t.Errorf("unexpected prometheus check: %#v", check)
	}
	if len(check.Metrics) != 2 {
		t.Fatalf("Metrics count = %d, want 2", len(check.Metrics))
	}
	if check.Metrics[0].Name != "availability" || check.Metrics[0].Value != nil {
		t.Errorf("no_data metric should have nil value: %#v", check.Metrics[0])
	}
	if check.Metrics[1].Value == nil || *check.Metrics[1].Value != 2.5 || check.Metrics[1].Threshold != 1.0 || check.Metrics[1].ThresholdType != "max" || check.Metrics[1].Unit != "cores" {
		t.Errorf("unexpected cpu metric: %#v", check.Metrics[1])
	}

	noDataRun := baseRun(model.StatusSuccess)
	noDataRun.Steps = run.Steps
	rep = Build(noDataRun, []model.StepRun{stepSuccess("metrics", map[string]any{
		"healthy":         false,
		"status":          "no_data",
		"reason":          "no metric data for: cpu",
		"failed_metrics":  []string{},
		"no_data_metrics": []string{"cpu"},
		"metrics":         []map[string]any{},
	})}, testNow())
	if rep.Result != ResultFailed || len(rep.Reasons) != 1 {
		t.Fatalf("no_data Result/Reasons = %s/%#v", rep.Result, rep.Reasons)
	}
	if !strings.Contains(rep.Reasons[0].Message, "无数据") || !strings.Contains(rep.Reasons[0].Message, "cpu") {
		t.Errorf("no_data reason message = %q", rep.Reasons[0].Message)
	}
}

func TestBuildDiagnosisFailed(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("diagnose", ToolKubernetesDiagnose)}

	rep := Build(run, []model.StepRun{stepSuccess("diagnose", map[string]any{
		"deployment":  "deploy-app",
		"namespace":   "prod",
		"healthy":     false,
		"fault_count": 2,
		"faults": []map[string]any{
			{"code": "CRASH_LOOP_BACK_OFF", "severity": "error", "resource": "deploy-app-1", "message": "back-off restarting"},
			{"code": "REPLICAS_INSUFFICIENT", "severity": "error", "resource": "deploy-app", "message": "replicas insufficient"},
		},
	})}, testNow())
	if rep.Result != ResultFailed || len(rep.Reasons) != 1 || rep.Reasons[0].Code != ReasonDiagnosisUnhealthy {
		t.Fatalf("Result/Reasons = %s/%#v", rep.Result, rep.Reasons)
	}
	msg := rep.Reasons[0].Message
	for _, want := range []string{"2 个故障", "步骤 diagnose", "CRASH_LOOP_BACK_OFF, REPLICAS_INSUFFICIENT"} {
		if !strings.Contains(msg, want) {
			t.Errorf("reason message %q missing %q", msg, want)
		}
	}
	if len(rep.Kubernetes.Diagnosis) != 1 || len(rep.Kubernetes.Diagnosis[0].Faults) != 2 {
		t.Errorf("unexpected diagnosis summary: %#v", rep.Kubernetes.Diagnosis)
	}
	if rep.Kubernetes.Diagnosis[0].Faults[0].Message != "back-off restarting" {
		t.Errorf("fault message lost: %#v", rep.Kubernetes.Diagnosis[0].Faults[0])
	}
}

func TestBuildRunFailedAndFailedSteps(t *testing.T) {
	run := baseRun(model.StatusFailed)
	run.Steps = []model.Step{
		stepDef("readiness", ToolKubernetesReleaseCheck),
		stepDef("metrics", ToolPrometheusMetricsCheck),
	}
	steps := []model.StepRun{
		stepFailed("readiness", "get deployment: forbidden"),
		{ID: "run-1/metrics", RunID: "run-1", StepID: "metrics", Status: model.StatusPending},
	}

	rep := Build(run, steps, testNow())
	if rep.Result != ResultFailed || rep.Healthy {
		t.Fatalf("Result/Healthy = %s/%v, want failed/false", rep.Result, rep.Healthy)
	}
	if len(rep.Reasons) != 1 || rep.Reasons[0].Code != ReasonRunFailed {
		t.Fatalf("Reasons = %#v, want single run_failed", rep.Reasons)
	}
	if !strings.Contains(rep.Reasons[0].Message, "失败步骤：readiness") {
		t.Errorf("reason message = %q", rep.Reasons[0].Message)
	}
	if len(rep.FailedSteps) != 1 || rep.FailedSteps[0].StepID != "readiness" || rep.FailedSteps[0].Tool != ToolKubernetesReleaseCheck || rep.FailedSteps[0].Attempts != 2 || rep.FailedSteps[0].Error != "get deployment: forbidden" {
		t.Errorf("unexpected failed steps: %#v", rep.FailedSteps)
	}
	if rep.Kubernetes.Checked || rep.Prometheus.Checked {
		t.Errorf("checks should not be marked checked: %#v %#v", rep.Kubernetes, rep.Prometheus)
	}
	for _, reason := range rep.Reasons {
		if reason.Code == ReasonNoHealthChecks {
			t.Error("unexpected no_health_checks reason for failed run")
		}
	}
}

func TestBuildSuccessWithFailedStepIsFailed(t *testing.T) {
	// Defensive: a SUCCESS run that still carries failed steps is treated as failed.
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{
		stepDef("readiness", ToolKubernetesReleaseCheck),
		stepDef("diagnose", ToolKubernetesDiagnose),
	}
	steps := []model.StepRun{
		stepSuccess("readiness", healthyReleaseOutput()),
		stepFailed("diagnose", "forbidden"),
	}
	rep := Build(run, steps, testNow())
	if rep.Result != ResultFailed {
		t.Fatalf("Result = %s, want failed", rep.Result)
	}
	found := false
	for _, reason := range rep.Reasons {
		if reason.Code == ReasonRunFailed {
			found = true
		}
	}
	if !found {
		t.Errorf("Reasons = %#v, want run_failed", rep.Reasons)
	}
}

func TestBuildCancelled(t *testing.T) {
	run := baseRun(model.StatusCancelled)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}

	rep := Build(run, []model.StepRun{stepFailed("readiness", "context canceled")}, testNow())
	if rep.Result != ResultFailed || len(rep.Reasons) == 0 || rep.Reasons[0].Code != ReasonRunCancelled {
		t.Fatalf("Result/Reasons = %s/%#v", rep.Result, rep.Reasons)
	}
}

func TestBuildNoHealthChecks(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{
		stepDef("query", "prometheus.query"),
		stepDef("job", "jenkins.job_status"),
	}
	steps := []model.StepRun{
		stepSuccess("query", map[string]any{"query": "up", "count": 1, "result": []map[string]any{}}),
		stepSuccess("job", map[string]any{"name": "deploy-app", "color": "blue"}),
	}
	rep := Build(run, steps, testNow())
	if rep.Result != ResultFailed || rep.Healthy {
		t.Fatalf("Result/Healthy = %s/%v, want failed/false", rep.Result, rep.Healthy)
	}
	if len(rep.Reasons) != 1 || rep.Reasons[0].Code != ReasonNoHealthChecks {
		t.Fatalf("Reasons = %#v, want no_health_checks", rep.Reasons)
	}
	if rep.Kubernetes.Checked || rep.Prometheus.Checked {
		t.Error("unexpected checked flags for non-health tools")
	}
	if rep.Summary != "发布验证失败：工作流执行成功，但没有可汇总的健康检查结果" {
		t.Errorf("Summary = %q", rep.Summary)
	}
}

func TestBuildIgnoresMalformedCheckOutput(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{
		stepDef("readiness", ToolKubernetesReleaseCheck),
		stepDef("metrics", ToolPrometheusMetricsCheck),
	}
	steps := []model.StepRun{
		stepSuccess("readiness", map[string]any{"deployment": "deploy-app"}), // no healthy flag
		stepSuccess("metrics", map[string]any{"healthy": "yes"}),             // wrong type
	}
	rep := Build(run, steps, testNow())
	if len(rep.Kubernetes.Checks) != 0 || len(rep.Prometheus.Checks) != 0 {
		t.Errorf("malformed outputs must be ignored: %#v %#v", rep.Kubernetes.Checks, rep.Prometheus.Checks)
	}
	if len(rep.Reasons) != 1 || rep.Reasons[0].Code != ReasonNoHealthChecks {
		t.Errorf("Reasons = %#v, want no_health_checks", rep.Reasons)
	}
}

func TestBuildHandlesJSONRoundTripOutputs(t *testing.T) {
	// Simulates outputs loaded from PostgreSQL JSONB: numbers become float64 and
	// fault/check lists become []any.
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{
		stepDef("readiness", ToolKubernetesReleaseCheck),
		stepDef("metrics", ToolPrometheusMetricsCheck),
		stepDef("diagnose", ToolKubernetesDiagnose),
	}
	encode := func(output map[string]any) model.JSONObject {
		raw, err := json.Marshal(output)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var obj model.JSONObject
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return obj
	}
	diagnose := map[string]any{
		"deployment":  "deploy-app",
		"namespace":   "prod",
		"healthy":     false,
		"fault_count": 1,
		"faults": []map[string]any{
			{"code": "OOM_KILLED", "severity": "error", "resource": "deploy-app-1", "message": "oom"},
		},
	}
	steps := []model.StepRun{
		{ID: "run-1/readiness", RunID: "run-1", StepID: "readiness", Status: model.StatusSuccess, Output: encode(failedReleaseOutput()), Attempts: 1},
		{ID: "run-1/metrics", RunID: "run-1", StepID: "metrics", Status: model.StatusSuccess, Output: encode(failedMetricsOutput()), Attempts: 1},
		{ID: "run-1/diagnose", RunID: "run-1", StepID: "diagnose", Status: model.StatusSuccess, Output: encode(diagnose), Attempts: 1},
	}

	rep := Build(run, steps, testNow())
	if rep.Result != ResultFailed || len(rep.Reasons) != 3 {
		t.Fatalf("Result/Reasons = %s/%#v, want failed with 3 reasons", rep.Result, rep.Reasons)
	}
	if !rep.Kubernetes.Checks[0].TimedOut || rep.Kubernetes.Checks[0].Attempts != 30 {
		t.Errorf("release check numbers not parsed: %#v", rep.Kubernetes.Checks[0])
	}
	cpu := rep.Prometheus.Checks[0].Metrics[1]
	if cpu.Value == nil || *cpu.Value != 2.5 || cpu.Threshold != 1.0 {
		t.Errorf("metric numbers not parsed after JSON round trip: %#v", cpu)
	}
	if len(rep.Kubernetes.Diagnosis[0].Faults) != 1 || rep.Kubernetes.Diagnosis[0].Faults[0].Code != "OOM_KILLED" {
		t.Errorf("diagnosis faults not parsed after JSON round trip: %#v", rep.Kubernetes.Diagnosis[0])
	}
}

func TestBuildWithoutReleaseInputAndNilRun(t *testing.T) {
	if got := Build(nil, nil, testNow()); got != nil {
		t.Errorf("Build(nil) = %#v, want nil", got)
	}
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}
	run.Input = model.JSONObject{"foo": "bar"}
	rep := Build(run, []model.StepRun{stepSuccess("readiness", healthyReleaseOutput())}, testNow())
	if rep.Release != nil {
		t.Errorf("Release = %#v, want nil for manual input", rep.Release)
	}
	if rep.Result != ResultPassed {
		t.Errorf("Result = %s, want passed", rep.Result)
	}
	if rep.Summary != "发布验证通过：Kubernetes 发布检查通过（1 项）" {
		t.Errorf("Summary = %q", rep.Summary)
	}
}
