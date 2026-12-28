package jenkins_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"opsflow/internal/jenkinsclient"
	"opsflow/internal/tools"
	jenkinstools "opsflow/internal/tools/jenkins"
)

func TestRegisterAllAndToolNames(t *testing.T) {
	client, err := jenkinsclient.New(jenkinsclient.Config{URL: "http://127.0.0.1:8080"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	registry := tools.NewToolRegistry(0)
	if err := jenkinstools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	want := []string{jenkinstools.BuildLog, jenkinstools.BuildStatus, jenkinstools.JobStatus}
	got := registry.Names()
	if len(got) != len(want) {
		t.Fatalf("registered tools = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tool[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if err := jenkinstools.RegisterAll(nil, client); err == nil {
		t.Error("RegisterAll(nil, client): got nil error")
	}
	if err := jenkinstools.RegisterAll(registry, nil); err == nil {
		t.Error("RegisterAll(registry, nil): got nil error")
	}
}

func newTestRegistry(t *testing.T, handler http.HandlerFunc) *tools.ToolRegistry {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := jenkinsclient.New(jenkinsclient.Config{URL: server.URL, MaxLogBytes: 16})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	registry := tools.NewToolRegistry(0)
	if err := jenkinstools.RegisterAll(registry, client); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	return registry
}

func TestJobStatusTool(t *testing.T) {
	registry := newTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/job/deploy-app/api/json" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"name":"deploy-app","fullName":"deploy-app","color":"blue","buildable":true,"lastBuildNumber":42,"lastCompletedBuildNumber":42,"lastSuccessfulBuildNumber":42,"builds":[{"number":42,"url":"http://j/42/"}]}`)
	})
	tool, _ := registry.Get(jenkinstools.JobStatus)
	out, err := tool.Execute(context.Background(), map[string]any{"job": "deploy-app"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["job"] != "deploy-app" || out["last_build_number"] != 42 || out["color"] != "blue" {
		t.Errorf("output = %+v", out)
	}
	builds := out["builds"].([]map[string]any)
	if len(builds) != 1 || builds[0]["number"] != 42 {
		t.Errorf("builds = %+v", builds)
	}
}

func TestBuildStatusAutoResolvesLatestBuild(t *testing.T) {
	var paths []string
	registry := newTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/job/deploy-app/api/json":
			fmt.Fprint(w, `{"name":"deploy-app","lastBuildNumber":42}`)
		case "/job/deploy-app/42/api/json":
			fmt.Fprint(w, `{"number":42,"result":"SUCCESS","building":false,"duration":900,"timestamp":1700000000000,"actions":[{"parameters":[{"name":"env","value":"prod"}]}]}`)
		case "/job/deploy-app/41/api/json":
			fmt.Fprint(w, `{"number":41,"result":"FAILURE","building":false}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	tool, _ := registry.Get(jenkinstools.BuildStatus)
	out, err := tool.Execute(context.Background(), map[string]any{"job": "deploy-app"})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out["job"] != "deploy-app" || out["number"] != 42 || out["result"] != "SUCCESS" || out["building"] != false || out["duration_ms"] != int64(900) {
		t.Errorf("output = %+v", out)
	}
	params := out["parameters"].(map[string]any)
	if params["env"] != "prod" {
		t.Errorf("parameters = %+v", params)
	}
	wantPaths := []string{"/job/deploy-app/api/json", "/job/deploy-app/42/api/json"}
	if len(paths) != 2 || paths[0] != wantPaths[0] || paths[1] != wantPaths[1] {
		t.Errorf("paths = %v, want %v", paths, wantPaths)
	}
	// Explicit build number should skip job lookup.
	paths = nil
	out, err = tool.Execute(context.Background(), map[string]any{"job": "deploy-app", "build_number": "41"})
	if err != nil {
		t.Fatalf("Execute explicit: %v", err)
	}
	if len(paths) != 1 || paths[0] != "/job/deploy-app/41/api/json" {
		t.Errorf("explicit paths = %v", paths)
	}
	_ = out
}

func TestBuildLogTruncation(t *testing.T) {
	full := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	registry := newTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/deploy-app/api/json":
			fmt.Fprint(w, `{"name":"deploy-app","lastBuildNumber":42}`)
		case "/job/deploy-app/42/consoleText":
			fmt.Fprint(w, full)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	tool, _ := registry.Get(jenkinstools.BuildLog)
	// client default MaxLogBytes is 16
	out, err := tool.Execute(context.Background(), map[string]any{"job": "deploy-app"})
	if err != nil {
		t.Fatalf("Execute default limit: %v", err)
	}
	if out["log"] != full[len(full)-16:] || out["truncated"] != true || out["total_bytes"] != len(full) || out["returned_bytes"] != 16 {
		t.Errorf("default limit output = %+v", out)
	}

	// Explicit max_bytes smaller than default
	out, err = tool.Execute(context.Background(), map[string]any{"job": "deploy-app", "build_number": 42, "max_bytes": 5})
	if err != nil {
		t.Fatalf("Execute explicit limit: %v", err)
	}
	if out["log"] != full[len(full)-5:] || out["truncated"] != true || out["returned_bytes"] != 5 {
		t.Errorf("explicit limit output = %+v", out)
	}

	// Large max_bytes returns full log without truncation
	out, err = tool.Execute(context.Background(), map[string]any{"job": "deploy-app", "build_number": 42, "max_bytes": 100})
	if err != nil {
		t.Fatalf("Execute large limit: %v", err)
	}
	if out["log"] != full || out["truncated"] != false || out["total_bytes"] != len(full) {
		t.Errorf("large limit output = %+v", out)
	}
}

func TestInputValidation(t *testing.T) {
	registry := newTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %q", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	})
	cases := []struct {
		name  string
		input map[string]any
	}{
		{jenkinstools.JobStatus, map[string]any{}},
		{jenkinstools.JobStatus, map[string]any{"job": "  "}},
		{jenkinstools.BuildStatus, map[string]any{"job": "app", "build_number": 0}},
		{jenkinstools.BuildStatus, map[string]any{"job": "app", "build_number": "abc"}},
		{jenkinstools.BuildLog, map[string]any{"job": "app", "max_bytes": 0}},
		{jenkinstools.BuildLog, map[string]any{"job": "app", "max_bytes": "10"}},
	}
	for _, tc := range cases {
		tool, _ := registry.Get(tc.name)
		if _, err := tool.Execute(context.Background(), tc.input); !errors.Is(err, tools.ErrInvalidInput) {
			t.Errorf("%s Execute(%v) error = %v, want ErrInvalidInput", tc.name, tc.input, err)
		}
	}
}

func TestCredentialErrorAndCategories(t *testing.T) {
	cases := []struct {
		status   int
		category tools.ErrorCategory
	}{
		{http.StatusUnauthorized, tools.CategoryExecution},
		{http.StatusForbidden, tools.CategoryExecution},
		{http.StatusNotFound, tools.CategoryExecution},
		{http.StatusInternalServerError, tools.CategoryInternal},
	}
	for _, tc := range cases {
		registry := newTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		})
		tool, _ := registry.Get(jenkinstools.BuildStatus)
		_, err := tool.Execute(context.Background(), map[string]any{"job": "app", "build_number": 1})
		var toolErr *tools.ToolError
		if !errors.As(err, &toolErr) || toolErr.Category != tc.category {
			t.Errorf("status %d error = %v, want category %q", tc.status, err, tc.category)
		}
	}
}

func TestMalformedJSON(t *testing.T) {
	registry := newTestRegistry(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "not json")
	})
	tool, _ := registry.Get(jenkinstools.JobStatus)
	_, err := tool.Execute(context.Background(), map[string]any{"job": "app"})
	if err == nil {
		t.Fatal("Execute: got nil error, want decode error")
	}
	var toolErr *tools.ToolError
	if !errors.As(err, &toolErr) || toolErr.Category != tools.CategoryInternal {
		t.Errorf("error = %v, want CategoryInternal", err)
	}
	if strings.Contains(toolErr.Error(), "api-token") {
		t.Errorf("error leaked credential: %v", toolErr)
	}
}
