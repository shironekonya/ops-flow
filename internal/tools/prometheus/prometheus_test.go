package prometheus_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/promclient"
	"opsflow/internal/tools"
	promtools "opsflow/internal/tools/prometheus"
)

func TestRegisterAllAndToolNames(t *testing.T) {
	client, err := promclient.New(promclient.Config{URL: "http://127.0.0.1:9090"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	want := []string{promtools.MetricsCheck, promtools.Query, promtools.QueryRange}
	got := registry.Names()
	if len(got) != len(want) {
		t.Fatalf("registered tools = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tool[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if err := promtools.RegisterAll(nil, client); err == nil {
		t.Error("RegisterAll(nil, client): got nil error")
	}
	if err := promtools.RegisterAll(registry, nil); err == nil {
		t.Error("RegisterAll(registry, nil): got nil error")
	}
}

func TestTemplatesRender(t *testing.T) {
	cases := []struct {
		name string
		vars map[string]string
		want string
	}{
		{"up", nil, "up"},
		{"up", map[string]string{"job": "api"}, `up{job="api"}`},
		{"up", map[string]string{"job": "api", "namespace": "ops"}, `up{job="api",namespace="ops"}`},
		{
			"http_error_rate",
			nil,
			`sum(rate(http_requests_total{status=~"5.."}[5m])) / clamp_min(sum(rate(http_requests_total[5m])), 1e-9)`,
		},
		{
			"http_error_rate",
			map[string]string{"namespace": "ops"},
			`sum(rate(http_requests_total{status=~"5..",namespace="ops"}[5m])) / clamp_min(sum(rate(http_requests_total{namespace="ops"}[5m])), 1e-9)`,
		},
		{"container_cpu_usage", nil, `sum(rate(container_cpu_usage_seconds_total[5m]))`},
		{"container_cpu_usage", map[string]string{"namespace": "ops", "pod": "api-1"}, `sum(rate(container_cpu_usage_seconds_total{namespace="ops",pod="api-1"}[5m]))`},
		{"container_memory_usage", nil, `sum(container_memory_working_set_bytes) / 1048576`},
		{"container_memory_usage", map[string]string{"namespace": "ops", "pod": "api-1"}, `sum(container_memory_working_set_bytes{namespace="ops",pod="api-1"}) / 1048576`},
	}
	for _, tc := range cases {
		got, err := promtools.Render(tc.name, tc.vars)
		if err != nil {
			t.Errorf("Render(%q, %v): %v", tc.name, tc.vars, err)
			continue
		}
		if got != tc.want {
			t.Errorf("Render(%q, %v) = %q, want %q", tc.name, tc.vars, got, tc.want)
		}
	}

	if _, err := promtools.Render("unknown", nil); err == nil {
		t.Error("Render(unknown): got nil error")
	}
	if _, err := promtools.Render("up", map[string]string{"bad-name": "x"}); err == nil {
		t.Error("Render with invalid label name: got nil error")
	}
	escaped, err := promtools.Render("up", map[string]string{"pod": `a"b\c`})
	if err != nil {
		t.Fatalf("Render with special chars: %v", err)
	}
	if escaped != `up{pod="a\"b\\c"}` {
		t.Errorf("escaped promql = %q", escaped)
	}
	if len(promtools.Templates()) != 4 {
		t.Errorf("Templates() count = %d, want 4", len(promtools.Templates()))
	}
}

func TestFocusMetricsQueries(t *testing.T) {
	var gotQueries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		gotQueries = append(gotQueries, query)
		switch query {
		case "up":
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"api"},"value":[1700000000,"1"]}]}}`)
		case `sum(rate(http_requests_total{status=~"5.."}[5m])) / clamp_min(sum(rate(http_requests_total[5m])), 1e-9)`:
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"0.0125"]}]}}`)
		case `sum(rate(container_cpu_usage_seconds_total[5m]))`:
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"0.42"]}]}}`)
		default:
			t.Errorf("unexpected query %q", query)
			writeJSON(w, `{"status":"error","errorType":"bad_data","error":"unexpected"}`)
		}
	}))
	defer server.Close()

	client, _ := promclient.New(promclient.Config{URL: server.URL})
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	queryTool, err := registry.Get(promtools.Query)
	if err != nil {
		t.Fatalf("Get(query): %v", err)
	}

	wants := []struct {
		name  string
		vars  map[string]any
		value float64
	}{
		{"up", map[string]any{"template": "up"}, 1},
		{"http_error_rate", map[string]any{"template": "http_error_rate"}, 0.0125},
		{"container_cpu_usage", map[string]any{"template": "container_cpu_usage"}, 0.42},
	}
	for _, want := range wants {
		out, err := queryTool.Execute(context.Background(), want.vars)
		if err != nil {
			t.Fatalf("Execute(%s): %v", want.name, err)
		}
		if out["count"] != 1 {
			t.Errorf("%s count = %v, want 1", want.name, out["count"])
		}
		series, ok := out["result"].([]map[string]any)
		if !ok {
			t.Fatalf("%s result type = %T", want.name, out["result"])
		}
		points := series[0]["values"].([]map[string]any)
		if points[0]["value"] != want.value {
			t.Errorf("%s value = %v, want %v", want.name, points[0]["value"], want.value)
		}
	}
	if len(gotQueries) != 3 {
		t.Errorf("server received %d queries, want 3", len(gotQueries))
	}
}

func TestQueryToolInputAndOptions(t *testing.T) {
	var gotTime string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTime = r.URL.Query().Get("time")
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up"},"value":[1700000000,"NaN"]}]}}`)
	}))
	defer server.Close()
	client, _ := promclient.New(promclient.Config{URL: server.URL})
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	queryTool, _ := registry.Get(promtools.Query)

	out, err := queryTool.Execute(context.Background(), map[string]any{
		"query":           "up",
		"time":            "2023-11-14T22:13:20Z",
		"timeout_seconds": 3,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if gotTime != "1700000000" {
		t.Errorf("time param = %q, want 1700000000", gotTime)
	}
	series := out["result"].([]map[string]any)
	points := series[0]["values"].([]map[string]any)
	if points[0]["value"] != "NaN" {
		t.Errorf("non-finite sample = %v, want string NaN", points[0]["value"])
	}
	// Ensure the output is JSON-serializable even with NaN samples.
	if _, err := json.Marshal(out); err != nil {
		t.Errorf("marshal output with NaN: %v", err)
	}

	invalid := []map[string]any{
		{},
		{"query": "up", "template": "up"},
		{"template": "missing"},
		{"template": "up", "template_vars": map[string]any{"bad-key": "x"}},
		{"template": "up", "template_vars": map[string]any{"pod": 123}},
		{"query": "up", "time": "not-a-time"},
		{"query": "up", "timeout_seconds": 0},
		{"query": "up", "timeout_seconds": "3"},
	}
	for _, input := range invalid {
		if _, err := queryTool.Execute(context.Background(), input); !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("Execute(%v) error = %v, want ErrInvalidInput", input, err)
		}
	}
}

func TestQueryRangeTool(t *testing.T) {
	var gotPath, gotStep string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotStep = r.URL.Query().Get("step")
		writeJSON(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"api-1"},"values":[[1700000000,"1"],[1700000015,"0"]]}]}}`)
	}))
	defer server.Close()
	client, _ := promclient.New(promclient.Config{URL: server.URL})
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	rangeTool, _ := registry.Get(promtools.QueryRange)

	out, err := rangeTool.Execute(context.Background(), map[string]any{
		"template":      "up",
		"template_vars": map[string]any{"pod": "api-1"},
		"start":         1700000000,
		"end":           1700000015,
		"step":          "15s",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if gotPath != "/api/v1/query_range" || gotStep != "15s" {
		t.Errorf("path/step = %q / %q", gotPath, gotStep)
	}
	if out["query"] != `up{pod="api-1"}` {
		t.Errorf("resolved query = %v", out["query"])
	}
	series := out["result"].([]map[string]any)
	points := series[0]["values"].([]map[string]any)
	if len(points) != 2 || points[1]["value"] != float64(0) {
		t.Errorf("points = %+v", points)
	}

	invalid := []map[string]any{
		{"query": "up", "end": 1700000015, "step": "15s"},
		{"query": "up", "start": 1700000000, "step": "15s"},
		{"query": "up", "start": 1700000015, "end": 1700000000, "step": "15s"},
		{"query": "up", "start": 1700000000, "end": 1700000015},
		{"query": "up", "start": 1700000000, "end": 1700000015, "step": "0s"},
		{"query": "up", "start": 1700000000, "end": 1700000015, "step": "5x"},
	}
	for _, input := range invalid {
		if _, err := rangeTool.Execute(context.Background(), input); !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("Execute(%v) error = %v, want ErrInvalidInput", input, err)
		}
	}
}

func TestToolErrorCategories(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		category tools.ErrorCategory
	}{
		{"bad_promql", http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"parse error"}`, tools.CategoryInvalidInput},
		{"unauthorized", http.StatusUnauthorized, `{"status":"error","errorType":"unauthorized","error":"no token"}`, tools.CategoryExecution},
		{"server_error", http.StatusInternalServerError, `{"status":"error","errorType":"execution","error":"boom"}`, tools.CategoryInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			client, _ := promclient.New(promclient.Config{URL: server.URL})
			registry := tools.NewToolRegistry(0)
			if err := promtools.RegisterAll(registry, client); err != nil {
				t.Fatalf("RegisterAll: %v", err)
			}
			queryTool, _ := registry.Get(promtools.Query)
			_, err := queryTool.Execute(context.Background(), map[string]any{"query": "up"})
			if err == nil {
				t.Fatal("Execute: got nil error")
			}
			var toolErr *tools.ToolError
			if !errors.As(err, &toolErr) || toolErr.Category != tc.category {
				t.Errorf("error = %v, want category %q", err, tc.category)
			}
		})
	}
}

func TestToolTimeoutOverride(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(1500 * time.Millisecond):
			writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	client, _ := promclient.New(promclient.Config{URL: server.URL, Timeout: 5 * time.Second})
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	queryTool, _ := registry.Get(promtools.Query)
	_, err := queryTool.Execute(context.Background(), map[string]any{
		"query":           "up",
		"timeout_seconds": 1,
	})
	if err == nil {
		t.Fatal("Execute: got nil error, want timeout")
	}
	if !errors.Is(err, tools.ErrTimeout) {
		t.Errorf("error = %v, want ErrTimeout", err)
	}
}

func TestTemplateVarsAcceptsJSONObject(t *testing.T) {
	// YAML-decoded workflow configs carry nested template_vars as model.JSONObject.
	var gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("query")
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()
	client, _ := promclient.New(promclient.Config{URL: server.URL})
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	_, err := registry.Execute(context.Background(), promtools.Query, map[string]any{
		"template":      "http_error_rate",
		"template_vars": model.JSONObject{"namespace": "ops"},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	want := `sum(rate(http_requests_total{status=~"5..",namespace="ops"}[5m])) / clamp_min(sum(rate(http_requests_total{namespace="ops"}[5m])), 1e-9)`
	if gotQuery != want {
		t.Errorf("query = %q, want %q", gotQuery, want)
	}
}

func TestTemplateVarsDisallowInjection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		if !strings.Contains(query, `namespace="ops\" or up"`) {
			t.Errorf("unexpected escaped query %q", query)
		}
		writeJSON(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()
	client, _ := promclient.New(promclient.Config{URL: server.URL})
	registry := tools.NewToolRegistry(0)
	if err := promtools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	queryTool, _ := registry.Get(promtools.Query)
	_, err := queryTool.Execute(context.Background(), map[string]any{
		"template":      "up",
		"template_vars": map[string]any{"namespace": `ops" or up`},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(body))
}
