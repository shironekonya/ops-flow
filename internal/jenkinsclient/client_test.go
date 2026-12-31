package jenkinsclient_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ops-platform/internal/jenkinsclient"
)

// mockJenkins imitates the parts of the Jenkins remote API the client uses.
type mockJenkins struct {
	baseURL string

	mu               sync.Mutex
	queuePolls       int
	queueReadyAfter  int
	buildPolls       int
	buildRunningFor  int
	result           string
	cancelled        bool
	parameterized    bool
	triggerPath      string
	triggerParams    url.Values
	crumb            string
	user             string
	token            string
	locationAbsolute bool
}

func (m *mockJenkins) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// EscapedPath 保留原始编码，用来验证客户端对非 ASCII job 名的转义。
	path := r.URL.EscapedPath()
	switch {
	case path == "/crumbIssuer/api/json":
		writeJSON(w, http.StatusOK, map[string]string{"crumb": "crumb-value", "crumbRequestField": "Jenkins-Crumb"})

	case path == "/queue/item/1/api/json":
		m.queuePolls++
		switch {
		case m.queuePolls < m.queueReadyAfter:
			writeJSON(w, http.StatusOK, map[string]any{"id": 1, "why": "waiting for next available executor"})
		case m.cancelled:
			writeJSON(w, http.StatusOK, map[string]any{"id": 1, "cancelled": true, "why": "aborted by user"})
		default:
			writeJSON(w, http.StatusOK, map[string]any{
				"id":         1,
				"executable": map[string]any{"number": 7, "url": m.baseURL + "/job/mock-job/7/"},
			})
		}

	case strings.HasSuffix(path, "/build") && r.Method == http.MethodPost,
		strings.HasSuffix(path, "/buildWithParameters") && r.Method == http.MethodPost:
		if !m.authorized(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		m.triggerPath = path
		m.crumb = r.Header.Get("Jenkins-Crumb")
		if err := r.ParseForm(); err == nil {
			// 参数走 query string，Form 同时包含 query 与 body。
			m.triggerParams = r.Form
		}
		location := "/queue/item/1/"
		if m.locationAbsolute {
			location = m.baseURL + "/queue/item/1/"
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusCreated)

	case strings.HasSuffix(path, "/api/json"):
		segments := strings.Split(strings.Trim(path, "/"), "/")
		// /job/<name>/<build>/api/json 的最后第三段是构建号
		_, err := strconv.Atoi(segments[len(segments)-3])
		if err != nil {
			// job metadata
			payload := map[string]any{"name": "mock-job", "url": m.baseURL + "/job/mock-job/", "buildable": true, "property": []any{}}
			if m.parameterized {
				payload["property"] = []any{map[string]any{
					"_class": "hudson.model.ParametersDefinitionProperty",
					"parameterDefinitions": []any{
						map[string]any{
							"_class":                "hudson.model.ChoiceParameterDefinition",
							"name":                  "ENVIRONMENT",
							"type":                  "ChoiceParameterDefinition",
							"description":           "target environment",
							"defaultParameterValue": map[string]any{"value": "prod"},
						},
					},
				}}
			}
			writeJSON(w, http.StatusOK, payload)
			return
		}

		m.buildPolls++
		if m.buildPolls <= m.buildRunningFor {
			writeJSON(w, http.StatusOK, map[string]any{
				"number": 7, "building": true, "result": nil,
				"url": m.baseURL + "/job/mock-job/7/",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"number": 7, "building": false, "result": m.result, "duration": 1234,
			"url": m.baseURL + "/job/mock-job/7/", "fullDisplayName": "mock-job #7",
		})

	default:
		http.NotFound(w, r)
	}
}

func (m *mockJenkins) authorized(r *http.Request) bool {
	if m.user == "" {
		return true
	}
	user, token, ok := r.BasicAuth()
	return ok && user == m.user && token == m.token
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func newMock(t *testing.T, setup func(*mockJenkins)) (*mockJenkins, *jenkinsclient.Client) {
	t.Helper()
	mock := &mockJenkins{result: "SUCCESS", queueReadyAfter: 2, buildRunningFor: 2, locationAbsolute: true}
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	mock.baseURL = srv.URL
	if setup != nil {
		setup(mock)
	}

	client, err := jenkinsclient.New(jenkinsclient.Config{
		BaseURL:  srv.URL,
		User:     mock.user,
		APIToken: mock.token,
		Timeout:  5 * time.Second,
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return mock, client
}

func TestTriggerAndWaitSuccess(t *testing.T) {
	mock, client := newMock(t, nil)

	build, err := client.TriggerAndWait(context.Background(), "mock-job",
		map[string]string{"BRANCH": "main", "IMAGE": "nginx:1.26"}, time.Millisecond)
	if err != nil {
		t.Fatalf("trigger and wait: %v", err)
	}

	if build.Number != 7 || build.Result != "SUCCESS" || build.Building {
		t.Fatalf("unexpected build: %+v", build)
	}
	if mock.triggerPath != "/job/mock-job/buildWithParameters" {
		t.Fatalf("trigger path = %q", mock.triggerPath)
	}
	if mock.triggerParams.Get("BRANCH") != "main" || mock.triggerParams.Get("IMAGE") != "nginx:1.26" {
		t.Fatalf("params = %v", mock.triggerParams)
	}
	if mock.crumb != "crumb-value" {
		t.Fatalf("csrf crumb header = %q", mock.crumb)
	}
}

func TestTriggerPlainBuildAndRelativeQueueURL(t *testing.T) {
	mock, client := newMock(t, func(m *mockJenkins) {
		m.locationAbsolute = false // 相对 Location，验证 resolve()
		m.queueReadyAfter = 1
	})

	queueURL, err := client.TriggerBuild(context.Background(), "mock-job", nil)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if mock.triggerPath != "/job/mock-job/build" {
		t.Fatalf("trigger path = %q", mock.triggerPath)
	}
	if queueURL != "/queue/item/1/" {
		t.Fatalf("queue URL = %q", queueURL)
	}

	item, err := client.WaitForBuild(context.Background(), queueURL, time.Millisecond)
	if err != nil {
		t.Fatalf("wait for build: %v", err)
	}
	if item.BuildNumber != 7 {
		t.Fatalf("build number = %d", item.BuildNumber)
	}
}

func TestWaitForBuildReportsCancellation(t *testing.T) {
	mock, client := newMock(t, func(m *mockJenkins) {
		m.queueReadyAfter = 100
		m.cancelled = true
	})

	_, err := client.WaitForBuild(context.Background(), mock.baseURL+"/queue/item/1/", time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v, want cancellation", err)
	}
}

func TestTriggerBuildRejected(t *testing.T) {
	mock, client := newMock(t, func(m *mockJenkins) {
		m.user = "ops"
		m.token = "token"
	})

	// 未提供凭据的客户端会被 401 拒绝。
	bad, err := jenkinsclient.New(jenkinsclient.Config{BaseURL: mock.baseURL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	_, err = bad.TriggerBuild(context.Background(), "mock-job", nil)
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("err = %v, want HTTP 401", err)
	}

	// 带正确凭据的客户端可以触发。
	if _, err := client.TriggerBuild(context.Background(), "mock-job", nil); err != nil {
		t.Fatalf("authorised trigger failed: %v", err)
	}
}

func TestTriggerFolderJobPath(t *testing.T) {
	mock, client := newMock(t, nil)

	if _, err := client.TriggerBuild(context.Background(), "folder/deploy-job", nil); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if mock.triggerPath != "/job/folder/job/deploy-job/build" {
		t.Fatalf("trigger path = %q", mock.triggerPath)
	}
}

func TestTriggerNonASCIIJobName(t *testing.T) {
	mock, client := newMock(t, nil)

	if _, err := client.TriggerBuild(context.Background(), "部署任务", nil); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if mock.triggerPath != "/job/%E9%83%A8%E7%BD%B2%E4%BB%BB%E5%8A%A1/build" {
		t.Fatalf("trigger path = %q", mock.triggerPath)
	}
}

func TestTriggerParameterisedJobWithoutParams(t *testing.T) {
	mock, client := newMock(t, func(m *mockJenkins) {
		m.parameterized = true
	})

	meta, err := client.GetJob(context.Background(), "mock-job")
	if err != nil {
		t.Fatalf("get job: %v", err)
	}
	if len(meta.Parameters) != 1 || meta.Parameters[0].Name != "ENVIRONMENT" || meta.Parameters[0].DefaultValue != "prod" {
		t.Fatalf("unexpected parameters: %+v", meta.Parameters)
	}

	if _, err := client.TriggerBuild(context.Background(), "mock-job", nil); err != nil {
		t.Fatalf("trigger: %v", err)
	}
	if mock.triggerPath != "/job/mock-job/buildWithParameters" {
		t.Fatalf("parameterised job should use buildWithParameters, got %q", mock.triggerPath)
	}
}

func TestWaitFinishReportsFailure(t *testing.T) {
	mock, client := newMock(t, func(m *mockJenkins) {
		m.result = "FAILURE"
		m.buildRunningFor = 1
	})

	build, err := client.WaitFinish(context.Background(), "mock-job", 7, time.Millisecond)
	if err != nil {
		t.Fatalf("wait finish: %v", err)
	}
	if build.Result != "FAILURE" {
		t.Fatalf("result = %q, want FAILURE", build.Result)
	}
	if mock.buildPolls < 2 {
		t.Fatalf("expected polling while building, polls = %d", mock.buildPolls)
	}
}

func TestGetBuildRejectsBadNumber(t *testing.T) {
	_, client := newMock(t, nil)
	if _, err := client.GetBuild(context.Background(), "mock-job", 0); err == nil {
		t.Fatal("build number 0 should be rejected")
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	if _, err := jenkinsclient.New(jenkinsclient.Config{}); err == nil {
		t.Fatal("empty base URL should be rejected")
	}
	if _, err := jenkinsclient.New(jenkinsclient.Config{BaseURL: "jenkins.local"}); err == nil {
		t.Fatal("base URL without scheme should be rejected")
	}
}
