package integration_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"opsflow/internal/model"
)

const metricsCheckWorkflowYAML = `
name: metrics-check
steps:
  - id: prom-metrics-check
    tool: prometheus.metrics_check
    timeout: 5s
    config:
      namespace: default
      labels:
        job: api
      samples: 3
      sample_interval_seconds: 0.01
      thresholds:
        cpu_max: 1.5
        memory_max_mib: 256
      baseline_lookback_seconds: 60
      baseline_tolerance: 0.5
`

func TestMetricsCheckThroughWorkflow(t *testing.T) {
	b := newTestbed(t)
	if err := b.runYAML(t, "metrics-check-1", metricsCheckWorkflowYAML, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	run, ok := b.store.run("metrics-check-1")
	if !ok || run.Status != model.StatusSuccess {
		t.Fatalf("run = %+v, want SUCCESS", run)
	}
	step, ok := b.store.step(fmtStepID("metrics-check-1", "prom-metrics-check"))
	if !ok || step.Status != model.StatusSuccess || step.Attempts != 1 {
		t.Fatalf("step = %+v", step)
	}
	out := step.Output
	if out["healthy"] != true || out["status"] != "passed" {
		t.Errorf("healthy/status = %v / %v, want true / passed (%v)", out["healthy"], out["status"], out["reason"])
	}
	if out["samples"] != 3 || out["attempts"] != 3 {
		t.Errorf("samples/attempts = %v / %v, want 3 / 3", out["samples"], out["attempts"])
	}
	failed, ok := out["failed_metrics"].([]string)
	if !ok || len(failed) != 0 {
		t.Errorf("failed_metrics = %#v, want empty", out["failed_metrics"])
	}
	metrics, ok := out["metrics"].([]map[string]any)
	if !ok || len(metrics) != 4 {
		t.Fatalf("metrics = %#v, want 4 items", out["metrics"])
	}
	cpu := metrics[2]
	if cpu["name"] != "cpu" || cpu["status"] != "passed" {
		t.Errorf("cpu metric = %#v", cpu)
	}
	if cpu["threshold"] != 1.5 {
		t.Errorf("cpu threshold = %v (%T), want 1.5", cpu["threshold"], cpu["threshold"])
	}
	if cpu["data_points"] != 3 || cpu["value"] != 0.42 {
		t.Errorf("cpu data_points/value = %v / %v", cpu["data_points"], cpu["value"])
	}
	memory := metrics[3]
	if memory["threshold"] != 256.0 || memory["value"] != 128.0 {
		t.Errorf("memory threshold/value = %v / %v", memory["threshold"], memory["value"])
	}
	baseline, ok := out["baseline"].(map[string]any)
	if !ok || baseline["enabled"] != true || baseline["evaluated"] != true {
		t.Errorf("baseline = %#v, want enabled and evaluated", out["baseline"])
	}
	if timeText, ok := baseline["time"].(string); !ok || timeText == "" {
		t.Errorf("baseline time = %v, want RFC3339", baseline["time"])
	}
	cpuBaseline, ok := cpu["baseline"].(map[string]any)
	if !ok || cpuBaseline["status"] != "ok" || cpuBaseline["degraded"] != false {
		t.Errorf("cpu baseline = %#v, want ok and not degraded", cpu["baseline"])
	}
	summary, ok := out["summary"].(map[string]any)
	if !ok || summary["passed"] != 4 || summary["failed"] != 0 || summary["no_data"] != 0 {
		t.Errorf("summary = %#v", summary)
	}
	if _, err := json.Marshal(out); err != nil {
		t.Errorf("marshal output: %v", err)
	}
}

func TestMetricsCheckFailureThroughWorkflow(t *testing.T) {
	b := newTestbed(t)
	b.setPromHandler(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		switch {
		case strings.HasPrefix(query, "up"):
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"api"},"value":[1700000000,"1"]}]}}`)
		case strings.Contains(query, "http_requests_total"):
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"0.01"]}]}}`)
		case strings.Contains(query, "container_cpu_usage_seconds_total"):
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"2.5"]}]}}`)
		default:
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		}
	})

	steps := []model.Step{{
		ID:      "prom-metrics-check",
		Type:    "prometheus.metrics_check",
		Timeout: model.Duration(5 * time.Second),
		Config: model.JSONObject{
			"samples":                 2,
			"sample_interval_seconds": 0.01,
			"thresholds":              model.JSONObject{"cpu_max": 1.0},
		},
	}}
	if err := b.runSteps(t, "metrics-check-fail", steps, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	step, ok := b.store.step(fmtStepID("metrics-check-fail", "prom-metrics-check"))
	if !ok || step.Status != model.StatusSuccess {
		t.Fatalf("step = %+v, want SUCCESS with structured failure result", step)
	}
	out := step.Output
	if out["healthy"] != false || out["status"] != "failed" {
		t.Errorf("healthy/status = %v / %v, want false / failed", out["healthy"], out["status"])
	}
	failed, ok := out["failed_metrics"].([]string)
	if !ok || len(failed) != 1 || failed[0] != "cpu" {
		t.Errorf("failed_metrics = %#v, want [cpu]", out["failed_metrics"])
	}
	noData, ok := out["no_data_metrics"].([]string)
	if !ok || len(noData) != 1 || noData[0] != "memory" {
		t.Errorf("no_data_metrics = %#v, want [memory]", out["no_data_metrics"])
	}
	metrics := out["metrics"].([]map[string]any)
	cpu := metrics[2]
	if cpu["status"] != "failed" || cpu["threshold_exceeded"] != true || cpu["reason"] != "threshold_exceeded" {
		t.Errorf("cpu metric = %#v, want threshold_exceeded", cpu)
	}
	if cpu["value"] != 2.5 {
		t.Errorf("cpu value = %v, want 2.5", cpu["value"])
	}
	memory := metrics[3]
	if memory["status"] != "no_data" || memory["value"] != nil {
		t.Errorf("memory metric = %#v, want no_data", memory)
	}
	if !strings.Contains(out["reason"].(string), "cpu") || !strings.Contains(out["reason"].(string), "memory") {
		t.Errorf("reason = %q, want failed and no_data mentions", out["reason"])
	}
}
