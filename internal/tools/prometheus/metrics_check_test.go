package prometheus_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/promclient"
	"opsflow/internal/tools"
	promtools "opsflow/internal/tools/prometheus"
)

func vectorBody(values ...string) string {
	items := make([]string, 0, len(values))
	for i, value := range values {
		items = append(items, fmt.Sprintf(`{"metric":{"instance":"i%d"},"value":[1700000000,%q]}`, i, value))
	}
	return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(items, ",") + `]}}`
}

func queryMetricKind(query string) string {
	switch {
	case strings.HasPrefix(query, "up"):
		return "availability"
	case strings.Contains(query, "http_requests_total"):
		return "http_error_rate"
	case strings.Contains(query, "container_cpu_usage_seconds_total"):
		return "cpu"
	case strings.Contains(query, "container_memory_working_set_bytes"):
		return "memory"
	default:
		return "unknown"
	}
}

func newMetricsTool(t *testing.T, url string) tools.Tool {
	t.Helper()
	client, err := promclient.New(promclient.Config{URL: url, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("promclient.New: %v", err)
	}
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	tool, err := registry.Get(promtools.MetricsCheck)
	if err != nil {
		t.Fatalf("Get(%s): %v", promtools.MetricsCheck, err)
	}
	return tool
}

func metricItem(t *testing.T, out map[string]any, name string) map[string]any {
	t.Helper()
	metrics, ok := out["metrics"].([]map[string]any)
	if !ok {
		t.Fatalf("metrics type = %T, want []map[string]any", out["metrics"])
	}
	for _, item := range metrics {
		if item["name"] == name {
			return item
		}
	}
	t.Fatalf("metric %q not found in %v", name, metrics)
	return nil
}

func approx(t *testing.T, label string, got any, want float64) {
	t.Helper()
	value, ok := got.(float64)
	if !ok {
		t.Fatalf("%s type = %T, want float64", label, got)
	}
	if math.Abs(value-want) > 1e-9 {
		t.Errorf("%s = %v, want %v", label, value, want)
	}
}

func TestMetricsCheckHealthyDefaults(t *testing.T) {
	var (
		mu      sync.Mutex
		queries []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, query)
		mu.Unlock()
		switch queryMetricKind(query) {
		case "availability":
			writeJSON(w, vectorBody("1", "1"))
		case "http_error_rate":
			writeJSON(w, vectorBody("0.0125"))
		case "cpu":
			writeJSON(w, vectorBody("0.42"))
		case "memory":
			writeJSON(w, vectorBody("128"))
		default:
			t.Errorf("unexpected query %q", query)
			writeJSON(w, `{"status":"error","errorType":"bad_data","error":"unexpected"}`)
		}
	}))
	defer server.Close()

	tool := newMetricsTool(t, server.URL)
	out, err := tool.Execute(context.Background(), map[string]any{
		"namespace": "ops",
		"labels":    map[string]any{"job": "api"},
		"samples":   1,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["healthy"] != true || out["status"] != "passed" {
		t.Errorf("healthy/status = %v / %v, want true / passed", out["healthy"], out["status"])
	}
	if out["samples"] != 1 || out["attempts"] != 1 {
		t.Errorf("samples/attempts = %v / %v", out["samples"], out["attempts"])
	}
	if failed, ok := out["failed_metrics"].([]string); !ok || len(failed) != 0 {
		t.Errorf("failed_metrics = %#v, want empty", out["failed_metrics"])
	}
	if noData, ok := out["no_data_metrics"].([]string); !ok || len(noData) != 0 {
		t.Errorf("no_data_metrics = %#v, want empty", out["no_data_metrics"])
	}
	summary := out["summary"].(map[string]any)
	if summary["passed"] != 4 || summary["failed"] != 0 || summary["no_data"] != 0 {
		t.Errorf("summary = %#v", summary)
	}
	baseline := out["baseline"].(map[string]any)
	if baseline["enabled"] != false {
		t.Errorf("baseline = %#v, want disabled", baseline)
	}

	metrics := out["metrics"].([]map[string]any)
	if len(metrics) != 4 {
		t.Fatalf("metrics count = %d, want 4", len(metrics))
	}
	wantOrder := []string{"availability", "http_error_rate", "cpu", "memory"}
	for i, name := range wantOrder {
		if metrics[i]["name"] != name {
			t.Errorf("metric[%d] = %v, want %s", i, metrics[i]["name"], name)
		}
		if metrics[i]["status"] != "passed" {
			t.Errorf("metric %s status = %v, want passed (%v)", name, metrics[i]["status"], metrics[i]["message"])
		}
		if _, hasBaseline := metrics[i]["baseline"]; hasBaseline {
			t.Errorf("metric %s unexpectedly has baseline result", name)
		}
	}
	avail := metricItem(t, out, "availability")
	approx(t, "availability value", avail["value"], 1)
	approx(t, "availability threshold", avail["threshold"], 1)
	if avail["threshold_type"] != "min" || avail["unit"] != "ratio" {
		t.Errorf("availability threshold_type/unit = %v / %v", avail["threshold_type"], avail["unit"])
	}
	errorRate := metricItem(t, out, "http_error_rate")
	approx(t, "error rate value", errorRate["value"], 0.0125)
	approx(t, "error rate threshold", errorRate["threshold"], 0.05)
	cpu := metricItem(t, out, "cpu")
	approx(t, "cpu value", cpu["value"], 0.42)
	if cpu["unit"] != "cores" || cpu["threshold_type"] != "max" {
		t.Errorf("cpu unit/threshold_type = %v / %v", cpu["unit"], cpu["threshold_type"])
	}
	memory := metricItem(t, out, "memory")
	approx(t, "memory value", memory["value"], 128)
	if memory["unit"] != "MiB" {
		t.Errorf("memory unit = %v, want MiB", memory["unit"])
	}
	approx(t, "memory threshold", memory["threshold"], 512)
	if memory["query"] != `sum(container_memory_working_set_bytes{job="api",namespace="ops"}) / 1048576` {
		t.Errorf("memory query = %v", memory["query"])
	}

	if len(queries) != 4 {
		t.Fatalf("queries count = %d, want 4", len(queries))
	}
	for _, query := range queries {
		if !strings.Contains(query, `job="api"`) || !strings.Contains(query, `namespace="ops"`) {
			t.Errorf("query %q missing label filters", query)
		}
	}
}

func TestMetricsCheckThresholds(t *testing.T) {
	handlerWith := func(values map[string]string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kind := queryMetricKind(r.URL.Query().Get("query"))
			value, ok := values[kind]
			if !ok {
				t.Errorf("unexpected query %q", r.URL.Query().Get("query"))
				writeJSON(w, `{"status":"error","errorType":"bad_data","error":"unexpected"}`)
				return
			}
			if value == "" {
				writeJSON(w, vectorBody())
				return
			}
			writeJSON(w, vectorBody(value))
		}))
	}

	t.Run("cpu exceeds custom threshold", func(t *testing.T) {
		server := handlerWith(map[string]string{
			"availability":    "1",
			"http_error_rate": "0.01",
			"cpu":             "2.5",
			"memory":          "128",
		})
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples": 1,
			"labels":  model.JSONObject{"job": "api"},
			"thresholds": model.JSONObject{
				"availability_min":    1,
				"http_error_rate_max": 0.05,
				"cpu_max":             2.0,
				"memory_max_mib":      256,
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != false || out["status"] != "failed" {
			t.Errorf("healthy/status = %v / %v, want false / failed", out["healthy"], out["status"])
		}
		failed := out["failed_metrics"].([]string)
		if len(failed) != 1 || failed[0] != "cpu" {
			t.Errorf("failed_metrics = %v, want [cpu]", failed)
		}
		cpu := metricItem(t, out, "cpu")
		approx(t, "cpu threshold", cpu["threshold"], 2.0)
		approx(t, "cpu value", cpu["value"], 2.5)
		if cpu["threshold_exceeded"] != true || cpu["baseline_degraded"] != false || cpu["reason"] != "threshold_exceeded" {
			t.Errorf("cpu result = %#v", cpu)
		}
		if msg, _ := cpu["message"].(string); !strings.Contains(msg, "exceeds maximum") {
			t.Errorf("cpu message = %q", msg)
		}
		thresholds := out["thresholds"].(map[string]any)
		approx(t, "output cpu_max", thresholds["cpu_max"], 2.0)
		approx(t, "output memory_max_mib", thresholds["memory_max_mib"], 256)
		summary := out["summary"].(map[string]any)
		if summary["passed"] != 3 || summary["failed"] != 1 {
			t.Errorf("summary = %#v", summary)
		}
	})

	t.Run("availability below minimum", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch queryMetricKind(r.URL.Query().Get("query")) {
			case "availability":
				writeJSON(w, vectorBody("1", "0", "1"))
			case "http_error_rate":
				writeJSON(w, vectorBody("0.01"))
			case "cpu":
				writeJSON(w, vectorBody("0.2"))
			case "memory":
				writeJSON(w, vectorBody("100"))
			}
		}))
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{"samples": 1})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != false || out["status"] != "failed" {
			t.Errorf("healthy/status = %v / %v, want false / failed", out["healthy"], out["status"])
		}
		failed := out["failed_metrics"].([]string)
		if len(failed) != 1 || failed[0] != "availability" {
			t.Errorf("failed_metrics = %v, want [availability]", failed)
		}
		avail := metricItem(t, out, "availability")
		approx(t, "availability ratio", avail["value"], 2.0/3.0)
		if avail["threshold_exceeded"] != true || avail["reason"] != "threshold_exceeded" {
			t.Errorf("availability = %#v", avail)
		}
		if msg, _ := avail["message"].(string); !strings.Contains(msg, "below minimum") {
			t.Errorf("availability message = %q", msg)
		}
	})
}

func TestMetricsCheckMultipleSamplesResistSpike(t *testing.T) {
	newSpikeServer := func(cpuSamples ...string) (*httptest.Server, func() int) {
		var (
			mu       sync.Mutex
			cpuCalls int
		)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kind := queryMetricKind(r.URL.Query().Get("query"))
			if kind == "cpu" {
				mu.Lock()
				index := cpuCalls
				cpuCalls++
				mu.Unlock()
				if index >= len(cpuSamples) {
					index = len(cpuSamples) - 1
				}
				writeJSON(w, vectorBody(cpuSamples[index]))
				return
			}
			switch kind {
			case "availability":
				writeJSON(w, vectorBody("1"))
			case "http_error_rate":
				writeJSON(w, vectorBody("0.01"))
			case "memory":
				writeJSON(w, vectorBody("100"))
			default:
				t.Errorf("unexpected query %q", r.URL.Query().Get("query"))
			}
		}))
		return server, func() int {
			mu.Lock()
			defer mu.Unlock()
			return cpuCalls
		}
	}

	t.Run("single spike ignored by median", func(t *testing.T) {
		server, cpuCalls := newSpikeServer("3.0", "0.5", "0.5")
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":                 3,
			"sample_interval_seconds": 0.001,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != true || out["status"] != "passed" {
			t.Errorf("healthy/status = %v / %v, want true / passed (%v)", out["healthy"], out["status"], out["reason"])
		}
		if out["attempts"] != 3 {
			t.Errorf("attempts = %v, want 3", out["attempts"])
		}
		if cpuCalls() != 3 {
			t.Errorf("cpu queries = %d, want 3", cpuCalls())
		}
		cpu := metricItem(t, out, "cpu")
		samples := cpu["sample_values"].([]float64)
		if len(samples) != 3 || samples[0] != 3.0 || samples[1] != 0.5 || samples[2] != 0.5 {
			t.Errorf("cpu sample_values = %v", samples)
		}
		approx(t, "cpu median", cpu["median"], 0.5)
		approx(t, "cpu max", cpu["max"], 3.0)
		approx(t, "cpu min", cpu["min"], 0.5)
		approx(t, "cpu mean", cpu["mean"], 4.0/3.0)
		if cpu["data_points"] != 3 || cpu["missing_samples"] != 0 {
			t.Errorf("data_points/missing = %v / %v", cpu["data_points"], cpu["missing_samples"])
		}
		if cpu["threshold_exceeded"] != false || cpu["status"] != "passed" {
			t.Errorf("cpu result = %#v, want passed", cpu)
		}
	})

	t.Run("majority above threshold fails", func(t *testing.T) {
		server, _ := newSpikeServer("0.5", "3.0", "3.0")
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":                 3,
			"sample_interval_seconds": 0.001,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != false || out["status"] != "failed" {
			t.Errorf("healthy/status = %v / %v, want false / failed", out["healthy"], out["status"])
		}
		failed := out["failed_metrics"].([]string)
		if len(failed) != 1 || failed[0] != "cpu" {
			t.Errorf("failed_metrics = %v, want [cpu]", failed)
		}
		cpu := metricItem(t, out, "cpu")
		approx(t, "cpu median", cpu["median"], 3.0)
		if cpu["threshold_exceeded"] != true {
			t.Errorf("cpu = %#v, want threshold_exceeded", cpu)
		}
	})

	t.Run("even sample count uses average of middle two", func(t *testing.T) {
		server, _ := newSpikeServer("0.5", "1.5")
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":                 2,
			"sample_interval_seconds": 0.001,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		cpu := metricItem(t, out, "cpu")
		approx(t, "cpu median", cpu["median"], 1.0)
		if out["healthy"] != true {
			t.Errorf("healthy = %v, want true (median exactly at threshold)", out["healthy"])
		}
	})
}

func TestMetricsCheckNoData(t *testing.T) {
	t.Run("missing and NaN metrics reported as no_data", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch queryMetricKind(r.URL.Query().Get("query")) {
			case "availability":
				writeJSON(w, vectorBody("1"))
			case "http_error_rate":
				writeJSON(w, vectorBody("0.01"))
			case "cpu":
				writeJSON(w, vectorBody("NaN"))
			case "memory":
				writeJSON(w, vectorBody())
			default:
				t.Errorf("unexpected query %q", r.URL.Query().Get("query"))
			}
		}))
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{"samples": 1})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != false || out["status"] != "no_data" {
			t.Errorf("healthy/status = %v / %v, want false / no_data", out["healthy"], out["status"])
		}
		if failed := out["failed_metrics"].([]string); len(failed) != 0 {
			t.Errorf("failed_metrics = %v, want empty", failed)
		}
		noData := out["no_data_metrics"].([]string)
		if len(noData) != 2 || noData[0] != "cpu" || noData[1] != "memory" {
			t.Errorf("no_data_metrics = %v, want [cpu memory]", noData)
		}
		for _, name := range []string{"cpu", "memory"} {
			item := metricItem(t, out, name)
			if item["status"] != "no_data" || item["reason"] != "no_data" || item["value"] != nil {
				t.Errorf("%s item = %#v, want no_data with nil value", name, item)
			}
			if item["data_points"] != 0 || item["missing_samples"] != 1 {
				t.Errorf("%s data_points/missing = %v / %v", name, item["data_points"], item["missing_samples"])
			}
			if values, ok := item["sample_values"].([]float64); !ok || len(values) != 0 {
				t.Errorf("%s sample_values = %#v", name, item["sample_values"])
			}
			if item["threshold_exceeded"] != false || item["baseline_degraded"] != false {
				t.Errorf("%s flags = %#v", name, item)
			}
		}
		if !strings.Contains(out["reason"].(string), "no metric data") {
			t.Errorf("reason = %q", out["reason"])
		}
		// No NaN may leak into the output; it must stay JSON-serializable.
		if _, err := json.Marshal(out); err != nil {
			t.Errorf("marshal output: %v", err)
		}
	})

	t.Run("failed metric reports no_data alongside", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch queryMetricKind(r.URL.Query().Get("query")) {
			case "availability":
				writeJSON(w, vectorBody("1"))
			case "http_error_rate":
				writeJSON(w, vectorBody("0.01"))
			case "cpu":
				writeJSON(w, vectorBody("3.0"))
			case "memory":
				writeJSON(w, vectorBody())
			}
		}))
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{"samples": 1})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["status"] != "failed" || out["healthy"] != false {
			t.Errorf("status/healthy = %v / %v, want failed / false", out["status"], out["healthy"])
		}
		if failed := out["failed_metrics"].([]string); len(failed) != 1 || failed[0] != "cpu" {
			t.Errorf("failed_metrics = %v, want [cpu]", failed)
		}
		if noData := out["no_data_metrics"].([]string); len(noData) != 1 || noData[0] != "memory" {
			t.Errorf("no_data_metrics = %v, want [memory]", noData)
		}
		if !strings.Contains(out["reason"].(string), "cpu") || !strings.Contains(out["reason"].(string), "memory") {
			t.Errorf("reason = %q, want both failed and no_data mentions", out["reason"])
		}
	})

	t.Run("all metrics missing", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, vectorBody())
		}))
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{"samples": 2, "sample_interval_seconds": 0.001})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != false || out["status"] != "no_data" {
			t.Errorf("healthy/status = %v / %v, want false / no_data", out["healthy"], out["status"])
		}
		if len(out["no_data_metrics"].([]string)) != 4 {
			t.Errorf("no_data_metrics = %v, want 4 items", out["no_data_metrics"])
		}
	})
}

func TestMetricsCheckBaselineComparison(t *testing.T) {
	type responseSet map[string][]string
	// baseline and current handlers are keyed by metric kind; current may be a
	// function of the call index so multi-sample scenarios can vary values.
	newBaselineServer := func(current responseSet, baseline responseSet, calls *int, baselineCalls *int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			kind := queryMetricKind(r.URL.Query().Get("query"))
			if r.URL.Query().Get("time") != "" {
				if baselineCalls != nil {
					*baselineCalls = *baselineCalls + 1
				}
				values, ok := baseline[kind]
				if !ok {
					t.Errorf("unexpected baseline query kind %q", kind)
					writeJSON(w, vectorBody())
					return
				}
				writeJSON(w, vectorBody(values...))
				return
			}
			if calls != nil {
				*calls = *calls + 1
			}
			values, ok := current[kind]
			if !ok {
				t.Errorf("unexpected current query kind %q", kind)
				writeJSON(w, vectorBody())
				return
			}
			writeJSON(w, vectorBody(values...))
		}))
	}

	t.Run("cpu degradation beyond tolerance fails", func(t *testing.T) {
		current := responseSet{"availability": {"1", "1"}, "http_error_rate": {"0.0125"}, "cpu": {"0.8"}, "memory": {"200"}}
		baseline := responseSet{"availability": {"1", "1"}, "http_error_rate": {"0.01"}, "cpu": {"0.4"}, "memory": {"200"}}
		currentCalls, baselineCalls := 0, 0
		server := newBaselineServer(current, baseline, &currentCalls, &baselineCalls)
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		baselineAt := "2026-12-28T10:00:00Z"
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":            1,
			"baseline_time":      baselineAt,
			"baseline_tolerance": 0.5,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if currentCalls != 4 || baselineCalls != 4 {
			t.Errorf("query calls current/baseline = %d / %d, want 4 / 4", currentCalls, baselineCalls)
		}
		summary := out["baseline"].(map[string]any)
		if summary["enabled"] != true || summary["time"] != baselineAt || summary["evaluated"] != true {
			t.Errorf("baseline summary = %#v", summary)
		}
		approx(t, "baseline tolerance output", summary["tolerance"], 0.5)
		if out["healthy"] != false || out["status"] != "failed" {
			t.Errorf("healthy/status = %v / %v, want false / failed", out["healthy"], out["status"])
		}
		failed := out["failed_metrics"].([]string)
		if len(failed) != 1 || failed[0] != "cpu" {
			t.Errorf("failed_metrics = %v, want [cpu]", failed)
		}
		cpu := metricItem(t, out, "cpu")
		if cpu["threshold_exceeded"] != false || cpu["baseline_degraded"] != true || cpu["reason"] != "baseline_degraded" {
			t.Errorf("cpu result = %#v", cpu)
		}
		if msg, _ := cpu["message"].(string); !strings.Contains(msg, "degraded against baseline") {
			t.Errorf("cpu message = %q", msg)
		}
		base := cpu["baseline"].(map[string]any)
		if base["status"] != "ok" || base["evaluated"] != true || base["degraded"] != true {
			t.Errorf("cpu baseline = %#v", base)
		}
		approx(t, "cpu baseline value", base["value"], 0.4)
		approx(t, "cpu baseline delta", base["delta"], 0.4)
		approx(t, "cpu baseline change_ratio", base["change_ratio"], 1.0)

		errorBase := metricItem(t, out, "http_error_rate")["baseline"].(map[string]any)
		if errorBase["evaluated"] != true || errorBase["degraded"] != false {
			t.Errorf("error rate baseline = %#v, want evaluated but not degraded", errorBase)
		}
		approx(t, "error rate change_ratio", errorBase["change_ratio"], 0.25)
	})

	t.Run("within tolerance passes", func(t *testing.T) {
		current := responseSet{"availability": {"1"}, "http_error_rate": {"0.0125"}, "cpu": {"0.8"}, "memory": {"200"}}
		baseline := responseSet{"availability": {"1"}, "http_error_rate": {"0.01"}, "cpu": {"0.4"}, "memory": {"200"}}
		server := newBaselineServer(current, baseline, nil, nil)
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":                 1,
			"baseline_time":           time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC).Unix(),
			"baseline_tolerance":      2.0,
			"sample_interval_seconds": 0.001,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != true || out["status"] != "passed" {
			t.Errorf("healthy/status = %v / %v, want true / passed (%v)", out["healthy"], out["status"], out["reason"])
		}
		cpu := metricItem(t, out, "cpu")
		base := cpu["baseline"].(map[string]any)
		if base["evaluated"] != true || base["degraded"] != false {
			t.Errorf("cpu baseline = %#v, want evaluated and not degraded", base)
		}
		if cpu["baseline_degraded"] != false || cpu["status"] != "passed" {
			t.Errorf("cpu = %#v, want passed", cpu)
		}
	})

	t.Run("availability drop against baseline fails", func(t *testing.T) {
		current := responseSet{"availability": {"1", "0"}, "http_error_rate": {"0.01"}, "cpu": {"0.4"}, "memory": {"200"}}
		baseline := responseSet{"availability": {"1", "1"}, "http_error_rate": {"0.01"}, "cpu": {"0.4"}, "memory": {"200"}}
		server := newBaselineServer(current, baseline, nil, nil)
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":            1,
			"baseline_time":      "2026-12-28T10:00:00Z",
			"baseline_tolerance": 0.2,
			"thresholds":         model.JSONObject{"availability_min": 0.4},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != false || out["status"] != "failed" {
			t.Errorf("healthy/status = %v / %v, want false / failed", out["healthy"], out["status"])
		}
		failed := out["failed_metrics"].([]string)
		if len(failed) != 1 || failed[0] != "availability" {
			t.Errorf("failed_metrics = %v, want [availability]", failed)
		}
		avail := metricItem(t, out, "availability")
		approx(t, "availability value", avail["value"], 0.5)
		if avail["threshold_exceeded"] != false || avail["baseline_degraded"] != true || avail["reason"] != "baseline_degraded" {
			t.Errorf("availability = %#v", avail)
		}
		base := avail["baseline"].(map[string]any)
		approx(t, "availability baseline", base["value"], 1.0)
		approx(t, "availability delta", base["delta"], -0.5)
		if base["degraded"] != true {
			t.Errorf("availability baseline = %#v, want degraded", base)
		}
	})

	t.Run("baseline missing data is informational", func(t *testing.T) {
		current := responseSet{"availability": {"1"}, "http_error_rate": {"0.01"}, "cpu": {"0.5"}, "memory": {"200"}}
		baseline := responseSet{"availability": {"1"}, "http_error_rate": {"0.01"}, "cpu": {}, "memory": {"200"}}
		server := newBaselineServer(current, baseline, nil, nil)
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":            1,
			"baseline_time":      "2026-12-28T10:00:00Z",
			"baseline_tolerance": 0.5,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != true || out["status"] != "passed" {
			t.Errorf("healthy/status = %v / %v, want true / passed (%v)", out["healthy"], out["status"], out["reason"])
		}
		cpu := metricItem(t, out, "cpu")
		base := cpu["baseline"].(map[string]any)
		if base["status"] != "no_data" || base["value"] != nil || base["evaluated"] != false || base["degraded"] != false {
			t.Errorf("cpu baseline = %#v, want no_data informational", base)
		}
		if cpu["baseline_degraded"] != false || cpu["status"] != "passed" {
			t.Errorf("cpu = %#v, want passed", cpu)
		}
	})

	t.Run("zero baseline skips relative gate", func(t *testing.T) {
		current := responseSet{"availability": {"1"}, "http_error_rate": {"0.01"}, "cpu": {"0.2"}, "memory": {"0"}}
		baseline := responseSet{"availability": {"1"}, "http_error_rate": {"0.01"}, "cpu": {"0"}, "memory": {"0"}}
		server := newBaselineServer(current, baseline, nil, nil)
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":            1,
			"baseline_time":      "2026-12-28T10:00:00Z",
			"baseline_tolerance": 0.1,
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != true || out["status"] != "passed" {
			t.Errorf("healthy/status = %v / %v, want true / passed (%v)", out["healthy"], out["status"], out["reason"])
		}
		cpu := metricItem(t, out, "cpu")
		base := cpu["baseline"].(map[string]any)
		if base["status"] != "ok" || base["evaluated"] != false || base["degraded"] != false {
			t.Errorf("cpu baseline = %#v, want ok but not evaluated", base)
		}
		approx(t, "cpu baseline value", base["value"], 0)
		approx(t, "cpu baseline delta", base["delta"], 0.2)
		if base["change_ratio"] != nil {
			t.Errorf("change_ratio = %v, want nil for zero baseline", base["change_ratio"])
		}
	})

	t.Run("tolerance omitted reports comparison without gating", func(t *testing.T) {
		current := responseSet{"availability": {"1"}, "http_error_rate": {"0.04"}, "cpu": {"0.9"}, "memory": {"200"}}
		baseline := responseSet{"availability": {"1"}, "http_error_rate": {"0.01"}, "cpu": {"0.1"}, "memory": {"200"}}
		server := newBaselineServer(current, baseline, nil, nil)
		defer server.Close()
		tool := newMetricsTool(t, server.URL)
		out, err := tool.Execute(context.Background(), map[string]any{
			"samples":       1,
			"baseline_time": "2026-12-28T10:00:00Z",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if out["healthy"] != true {
			t.Errorf("healthy = %v, want true (informational baseline)", out["healthy"])
		}
		summary := out["baseline"].(map[string]any)
		if summary["evaluated"] != false || summary["tolerance"] != nil {
			t.Errorf("baseline summary = %#v", summary)
		}
		cpu := metricItem(t, out, "cpu")
		base := cpu["baseline"].(map[string]any)
		if base["status"] != "ok" || base["evaluated"] != false || base["degraded"] != false {
			t.Errorf("cpu baseline = %#v, want informational", base)
		}
		approx(t, "cpu change_ratio", base["change_ratio"], 8.0)
	})
}

func TestMetricsCheckBaselineLookback(t *testing.T) {
	var (
		mu             sync.Mutex
		baselineTimes  []string
		currentQueries int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := queryMetricKind(r.URL.Query().Get("query"))
		if value := r.URL.Query().Get("time"); value != "" {
			mu.Lock()
			baselineTimes = append(baselineTimes, value)
			mu.Unlock()
		} else {
			mu.Lock()
			currentQueries++
			mu.Unlock()
		}
		switch kind {
		case "availability":
			writeJSON(w, vectorBody("1"))
		case "http_error_rate":
			writeJSON(w, vectorBody("0.01"))
		case "cpu":
			writeJSON(w, vectorBody("0.3"))
		case "memory":
			writeJSON(w, vectorBody("100"))
		default:
			t.Errorf("unexpected query %q", r.URL.Query().Get("query"))
		}
	}))
	defer server.Close()

	before := time.Now()
	tool := newMetricsTool(t, server.URL)
	out, err := tool.Execute(context.Background(), map[string]any{
		"samples":                   1,
		"baseline_lookback_seconds": 300,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["healthy"] != true {
		t.Errorf("healthy = %v, want true", out["healthy"])
	}
	if currentQueries != 4 || len(baselineTimes) != 4 {
		t.Errorf("current/baseline queries = %d / %d, want 4 / 4", currentQueries, len(baselineTimes))
	}
	expected := before.Add(-300 * time.Second).Unix()
	for _, raw := range baselineTimes {
		seconds, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			t.Errorf("baseline time %q: %v", raw, err)
			continue
		}
		if diff := math.Abs(seconds - float64(expected)); diff > 5 {
			t.Errorf("baseline time %v differs from expected %d by %.1fs", seconds, expected, diff)
		}
	}
	summary := out["baseline"].(map[string]any)
	parsed, err := time.Parse(time.RFC3339, summary["time"].(string))
	if err != nil {
		t.Fatalf("baseline time %v: %v", summary["time"], err)
	}
	if age := time.Since(parsed); age < 295*time.Second || age > 305*time.Second {
		t.Errorf("baseline age = %s, want ~5m", age)
	}
}

func TestMetricsCheckInvalidInput(t *testing.T) {
	tool := newMetricsTool(t, "http://127.0.0.1:9090")
	invalid := []map[string]any{
		{"thresholds": "fast"},
		{"thresholds": []any{1}},
		{"thresholds": map[string]any{"cpu_limit": 1}},
		{"thresholds": map[string]any{"cpu_max": -1}},
		{"thresholds": map[string]any{"availability_min": 1.5}},
		{"thresholds": map[string]any{"cpu_max": "1"}},
		{"thresholds": map[string]any{"cpu_max": nil}},
		{"samples": 0},
		{"samples": 21},
		{"samples": 1.5},
		{"samples": "3"},
		{"sample_interval_seconds": 0},
		{"sample_interval_seconds": -1},
		{"sample_interval_seconds": 0.0001},
		{"sample_interval_seconds": 3601},
		{"sample_interval_seconds": "2"},
		{"labels": "ops"},
		{"labels": map[string]any{"bad-name": "x"}},
		{"labels": map[string]any{"pod": 123}},
		{"namespace": "ops", "labels": map[string]any{"namespace": "other"}},
		{"baseline_time": "not-a-time"},
		{"baseline_time": "2026-12-28T10:00:00Z", "baseline_lookback_seconds": 60},
		{"baseline_lookback_seconds": 0},
		{"baseline_lookback_seconds": -5},
		{"baseline_tolerance": -0.1, "baseline_time": "2026-12-28T10:00:00Z"},
		{"baseline_tolerance": 0.2},
		{"timeout_seconds": 0},
	}
	for _, input := range invalid {
		if _, err := tool.Execute(context.Background(), input); !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("Execute(%v) error = %v, want ErrInvalidInput", input, err)
		}
	}
}

func TestMetricsCheckAPIErrorCategory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"status":"error","errorType":"execution","error":"boom"}`)
	}))
	defer server.Close()
	tool := newMetricsTool(t, server.URL)
	out, err := tool.Execute(context.Background(), map[string]any{"samples": 1})
	if err == nil {
		t.Fatal("Execute: got nil error")
	}
	if out != nil {
		t.Errorf("output = %v, want nil on API error", out)
	}
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) || toolErr.Category != tools.CategoryInternal {
		t.Errorf("error = %v, want CategoryInternal", err)
	}
}
