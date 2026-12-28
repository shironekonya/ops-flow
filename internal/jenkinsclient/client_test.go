package jenkinsclient_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"opsflow/internal/jenkinsclient"
	"opsflow/internal/tools"
)

func TestConfigValidate(t *testing.T) {
	valid := []jenkinsclient.Config{
		{URL: "http://127.0.0.1:8080"},
		{URL: "https://jenkins.example.com/"},
		{URL: "http://127.0.0.1:8080", Username: "opsflow", APIToken: "secret"},
	}
	for _, cfg := range valid {
		if err := cfg.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", cfg, err)
		}
	}
	invalid := []jenkinsclient.Config{
		{URL: ""},
		{URL: "ftp://127.0.0.1:8080"},
		{URL: "http://"},
		{URL: "http://127.0.0.1:8080", Username: "opsflow"},
		{URL: "http://127.0.0.1:8080", APIToken: "secret"},
	}
	for _, cfg := range invalid {
		if err := cfg.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", cfg)
		}
	}
	if _, err := jenkinsclient.New(invalid[0]); err == nil {
		t.Error("New with invalid url: got nil error")
	}
}

func TestJobBuildAndFolderEscaping(t *testing.T) {
	var paths []string
	var authUser, authToken string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		authUser, authToken, _ = r.BasicAuth()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/job/folder/job/deploy-app/api/json":
			fmt.Fprint(w, `{"name":"deploy-app","fullName":"folder/deploy-app","color":"blue","buildable":true,"lastBuildNumber":42,"lastCompletedBuildNumber":42,"lastSuccessfulBuildNumber":42,"lastFailedBuildNumber":40,"builds":[{"number":42,"url":"http://jenkins/job/folder/job/deploy-app/42/"}]}`)
		case "/job/folder/job/deploy-app/42/api/json":
			fmt.Fprint(w, `{"number":42,"displayName":"#42","result":"SUCCESS","building":false,"duration":12345,"timestamp":1700000000000,"url":"http://jenkins/job/folder/job/deploy-app/42/","actions":[{"parameters":[{"name":"version","value":"1.2.3"}]}]}`)
		case "/job/folder/job/deploy-app/42/consoleText":
			fmt.Fprint(w, "line1\nline2\n")
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := jenkinsclient.New(jenkinsclient.Config{URL: server.URL, Username: "opsflow", APIToken: "api-token-xyz"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	job, err := client.Job(context.Background(), "folder/deploy-app")
	if err != nil {
		t.Fatalf("Job: %v", err)
	}
	if job.Name != "deploy-app" || job.FullName != "folder/deploy-app" || job.LastBuildNumber != 42 {
		t.Errorf("job = %+v", job)
	}
	if len(job.Builds) != 1 || job.Builds[0].Number != 42 {
		t.Errorf("job builds = %+v", job.Builds)
	}
	build, err := client.Build(context.Background(), "folder/deploy-app", 42)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if build.Number != 42 || build.Result != "SUCCESS" || build.Building || build.Duration != 12345 {
		t.Errorf("build = %+v", build)
	}
	if len(build.Actions) != 1 || build.Actions[0].Parameters[0].Value != "1.2.3" {
		t.Errorf("build actions = %+v", build.Actions)
	}
	log, err := client.ConsoleText(context.Background(), "folder/deploy-app", 42)
	if err != nil {
		t.Fatalf("ConsoleText: %v", err)
	}
	if log.Text != "line1\nline2\n" || log.Truncated || log.TotalBytes != len("line1\nline2\n") {
		t.Errorf("log = %+v", log)
	}
	if authUser != "opsflow" || authToken != "api-token-xyz" {
		t.Errorf("basic auth = %q / %q", authUser, authToken)
	}
	wantPaths := []string{
		"/job/folder/job/deploy-app/api/json",
		"/job/folder/job/deploy-app/42/api/json",
		"/job/folder/job/deploy-app/42/consoleText",
	}
	if len(paths) != len(wantPaths) {
		t.Fatalf("paths = %v, want %v", paths, wantPaths)
	}
	for i := range wantPaths {
		if paths[i] != wantPaths[i] {
			t.Errorf("path[%d] = %q, want %q", i, paths[i], wantPaths[i])
		}
	}
}

func TestConsoleTextTruncationKeepsTail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "0123456789")
	}))
	defer server.Close()

	client, _ := jenkinsclient.New(jenkinsclient.Config{URL: server.URL, MaxLogBytes: 4})
	log, err := client.ConsoleText(context.Background(), "app", 7)
	if err != nil {
		t.Fatalf("ConsoleText: %v", err)
	}
	if log.Text != "6789" || !log.Truncated || log.TotalBytes != 10 {
		t.Errorf("log = %+v, want tail 6789 truncated", log)
	}
}

func TestParseBuildNumber(t *testing.T) {
	for _, valid := range []any{1, int64(2), float64(3), "42", " 43 "} {
		if _, err := jenkinsclient.ParseBuildNumber(valid); err != nil {
			t.Errorf("ParseBuildNumber(%v) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range []any{0, -1, float64(1.5), "abc", "", nil, true} {
		if _, err := jenkinsclient.ParseBuildNumber(invalid); err == nil {
			t.Errorf("ParseBuildNumber(%v) = nil, want error", invalid)
		}
	}
}

func TestErrorCategories(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		delay    time.Duration
		category tools.ErrorCategory
	}{
		{"bad_request", http.StatusBadRequest, 0, tools.CategoryInvalidInput},
		{"unauthorized", http.StatusUnauthorized, 0, tools.CategoryExecution},
		{"forbidden", http.StatusForbidden, 0, tools.CategoryExecution},
		{"not_found", http.StatusNotFound, 0, tools.CategoryExecution},
		{"server_timeout", http.StatusGatewayTimeout, 0, tools.CategoryTimeout},
		{"too_many_requests", http.StatusTooManyRequests, 0, tools.CategoryInternal},
		{"server_error", http.StatusInternalServerError, 0, tools.CategoryInternal},
		{"client_timeout", http.StatusOK, 200 * time.Millisecond, tools.CategoryTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.delay > 0 {
					select {
					case <-time.After(tc.delay):
					case <-r.Context().Done():
						return
					}
				}
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			client, _ := jenkinsclient.New(jenkinsclient.Config{URL: server.URL, Timeout: 50 * time.Millisecond})
			_, err := client.Job(context.Background(), "app")
			if err == nil {
				t.Fatal("Job: got nil error")
			}
			wrapped := client.WrapError(jenkinstoolsJobStatus, "app", err)
			var toolErr *tools.ToolError
			if !errors.As(wrapped, &toolErr) {
				t.Fatalf("WrapError = %v, want *tools.ToolError", wrapped)
			}
			if toolErr.Category != tc.category {
				t.Errorf("category = %q, want %q", toolErr.Category, tc.category)
			}
			// Credentials must never appear in wrapped error text.
			if strings.Contains(wrapped.Error(), "api-token") {
				t.Errorf("error leaked credential: %v", wrapped)
			}
		})
	}
}

func TestContextDeadlineOverridesDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(120 * time.Millisecond):
			fmt.Fprint(w, `{"name":"app"}`)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	client, _ := jenkinsclient.New(jenkinsclient.Config{URL: server.URL, Timeout: 50 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := client.Job(ctx, "app"); err != nil {
		t.Fatalf("Job with longer deadline: %v", err)
	}
}

const jenkinstoolsJobStatus = "jenkins.job_status"
