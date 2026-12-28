package promclient_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"opsflow/internal/promclient"
	"opsflow/internal/tools"
)

func TestConfigValidate(t *testing.T) {
	valid := []promclient.Config{
		{URL: "http://127.0.0.1:9090"},
		{URL: "https://prom.example.com/"},
		{URL: "http://127.0.0.1:9090", Username: "opsflow", Password: "secret"},
		{URL: "http://127.0.0.1:9090", BearerToken: "token"},
	}
	for _, cfg := range valid {
		if err := cfg.Validate(); err != nil {
			t.Errorf("Validate(%+v) = %v, want nil", cfg, err)
		}
	}
	invalid := []promclient.Config{
		{URL: ""},
		{URL: "ftp://127.0.0.1:9090"},
		{URL: "http://"},
		{URL: "http://127.0.0.1:9090", Username: "u", BearerToken: "t"},
	}
	for _, cfg := range invalid {
		if err := cfg.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", cfg)
		}
	}
	if _, err := promclient.New(promclient.Config{URL: "invalid"}); err == nil {
		t.Error("New with invalid url: got nil error")
	}
}

func TestQueryVectorAndParams(t *testing.T) {
	var gotQuery, gotTime string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			t.Errorf("path = %q", r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("query")
		gotTime = r.URL.Query().Get("time")
		writeJSON(w, http.StatusOK, `{
			"status":"success",
			"data":{"resultType":"vector","result":[
				{"metric":{"__name__":"up","job":"api"},"value":[1700000000,"1"]},
				{"metric":{"__name__":"up","job":"db"},"value":[1700000000,"0"]}
			]}
		}`)
	}))
	defer server.Close()

	client, err := promclient.New(promclient.Config{URL: server.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	at := time.Unix(1700000000, 0).UTC()
	result, err := client.Query(context.Background(), "up", at)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if gotQuery != "up" || gotTime != "1700000000" {
		t.Errorf("query params = %q / %q, want up / 1700000000", gotQuery, gotTime)
	}
	if result.ResultType != "vector" || len(result.Series) != 2 {
		t.Fatalf("result = %+v, want vector with 2 series", result)
	}
	if result.Series[0].Metric["job"] != "api" || result.Series[0].Points[0].Value != 1 {
		t.Errorf("series[0] = %+v", result.Series[0])
	}
	if result.Series[1].Points[0].Value != 0 {
		t.Errorf("series[1] = %+v", result.Series[1])
	}
}

func TestQueryScalarAndEmptyVector(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("query") {
		case "scalar":
			writeJSON(w, http.StatusOK, `{"status":"success","data":{"resultType":"scalar","result":[1700000000,"0.25"]}}`)
		case "empty":
			writeJSON(w, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		case "string":
			writeJSON(w, http.StatusOK, `{"status":"success","data":{"resultType":"string","result":[1700000000,"hello"]}}`)
		default:
			t.Errorf("unexpected query %q", r.URL.Query().Get("query"))
		}
	}))
	defer server.Close()

	client, _ := promclient.New(promclient.Config{URL: server.URL})
	scalar, err := client.Query(context.Background(), "scalar", time.Time{})
	if err != nil {
		t.Fatalf("scalar Query: %v", err)
	}
	if scalar.ResultType != "scalar" || len(scalar.Series) != 1 || scalar.Series[0].Points[0].Value != 0.25 {
		t.Errorf("scalar result = %+v", scalar)
	}
	empty, err := client.Query(context.Background(), "empty", time.Time{})
	if err != nil {
		t.Fatalf("empty Query: %v", err)
	}
	if len(empty.Series) != 0 {
		t.Errorf("empty result series = %+v", empty.Series)
	}
	str, err := client.Query(context.Background(), "string", time.Time{})
	if err != nil {
		t.Fatalf("string Query: %v", err)
	}
	if len(str.Strings) != 1 || str.Strings[0].Value != "hello" {
		t.Errorf("string result = %+v", str)
	}
}

func TestQueryRangeMatrix(t *testing.T) {
	var gotStart, gotEnd, gotStep, gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			t.Errorf("path = %q", r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("query")
		gotStart = r.URL.Query().Get("start")
		gotEnd = r.URL.Query().Get("end")
		gotStep = r.URL.Query().Get("step")
		writeJSON(w, http.StatusOK, `{
			"status":"success",
			"data":{"resultType":"matrix","result":[
				{"metric":{"pod":"api-1"},"values":[[1700000000,"1"],[1700000015,"2"]]}
			]}
		}`)
	}))
	defer server.Close()

	client, _ := promclient.New(promclient.Config{URL: server.URL})
	start := time.Unix(1700000000, 0).UTC()
	end := time.Unix(1700000015, 0).UTC()
	result, err := client.QueryRange(context.Background(), "up", start, end, "15s")
	if err != nil {
		t.Fatalf("QueryRange: %v", err)
	}
	if gotQuery != "up" || gotStart != "1700000000" || gotEnd != "1700000015" || gotStep != "15s" {
		t.Errorf("range params = %q %q %q %q", gotQuery, gotStart, gotEnd, gotStep)
	}
	if result.ResultType != "matrix" || len(result.Series) != 1 || len(result.Series[0].Points) != 2 {
		t.Fatalf("result = %+v", result)
	}
	if result.Series[0].Points[1].Value != 2 {
		t.Errorf("second point = %+v", result.Series[0].Points[1])
	}
}

func TestAuthHeaders(t *testing.T) {
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		writeJSON(w, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()

	basic, _ := promclient.New(promclient.Config{URL: server.URL, Username: "opsflow", Password: "secret"})
	if _, err := basic.Query(context.Background(), "up", time.Time{}); err != nil {
		t.Fatalf("basic Query: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "Basic ") {
		t.Errorf("Authorization = %q, want Basic", gotAuth)
	}
	bearer, _ := promclient.New(promclient.Config{URL: server.URL, BearerToken: "my-token"})
	if _, err := bearer.Query(context.Background(), "up", time.Time{}); err != nil {
		t.Fatalf("bearer Query: %v", err)
	}
	if gotAuth != "Bearer my-token" {
		t.Errorf("Authorization = %q, want Bearer my-token", gotAuth)
	}
}

func TestTimeoutAndErrorCategories(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		body     string
		delay    time.Duration
		category tools.ErrorCategory
	}{
		{"bad_data", http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"parse error"}`, 0, tools.CategoryInvalidInput},
		{"unauthorized", http.StatusUnauthorized, `{"status":"error","errorType":"unauthorized","error":"no token"}`, 0, tools.CategoryExecution},
		{"forbidden", http.StatusForbidden, `{"status":"error","errorType":"forbidden","error":"denied"}`, 0, tools.CategoryExecution},
		{"not_found", http.StatusNotFound, "", 0, tools.CategoryExecution},
		{"server_timeout", http.StatusGatewayTimeout, `{"status":"error","errorType":"timeout","error":"slow"}`, 0, tools.CategoryTimeout},
		{"too_many_requests", http.StatusTooManyRequests, `{"status":"error","errorType":"execution","error":"rate limited"}`, 0, tools.CategoryInternal},
		{"server_error", http.StatusInternalServerError, `{"status":"error","errorType":"execution","error":"boom"}`, 0, tools.CategoryInternal},
		{"plain_500", http.StatusInternalServerError, "internal failure", 0, tools.CategoryInternal},
		{"error_status_400", http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"bad"}`, 0, tools.CategoryInvalidInput},
		{"client_timeout", http.StatusOK, "", 300 * time.Millisecond, tools.CategoryTimeout},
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
				if tc.body == "" {
					w.WriteHeader(tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()

			client, _ := promclient.New(promclient.Config{URL: server.URL, Timeout: 50 * time.Millisecond})
			_, err := client.Query(context.Background(), "up", time.Time{})
			if err == nil {
				t.Fatal("Query: got nil error, want error")
			}
			wrapped := client.WrapError(promtoolsQuery, "up", err)
			var toolErr *tools.ToolError
			if !errors.As(wrapped, &toolErr) {
				t.Fatalf("WrapError = %v, want *tools.ToolError", wrapped)
			}
			if toolErr.Category != tc.category {
				t.Errorf("category = %q, want %q (err: %v)", toolErr.Category, tc.category, err)
			}
			if toolErr.Tool != promtoolsQuery {
				t.Errorf("tool = %q, want %q", toolErr.Tool, promtoolsQuery)
			}
		})
	}
}

func TestContextCancelPreserved(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client, _ := promclient.New(promclient.Config{URL: server.URL, Timeout: 5 * time.Second})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.Query(ctx, "up", time.Time{})
	if err == nil {
		t.Fatal("Query: got nil error, want error")
	}
	wrapped := client.WrapError(promtoolsQuery, "up", err)
	var toolErr *tools.ToolError
	if !errors.As(wrapped, &toolErr) || toolErr.Category != tools.CategoryExecution {
		t.Errorf("cancel classification = %v, want CategoryExecution", wrapped)
	}
}

func TestContextDeadlineOverridesDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(120 * time.Millisecond):
			writeJSON(w, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()

	client, _ := promclient.New(promclient.Config{URL: server.URL, Timeout: 50 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := client.Query(ctx, "up", time.Time{}); err != nil {
		t.Fatalf("Query with longer caller deadline: %v", err)
	}
}

func TestMalformedResponse(t *testing.T) {
	cases := []string{
		`not json`,
		`{"status":"success"}`,
		`{"status":"success","data":{"resultType":"vector","result":"bad"}}`,
		`{"status":"success","data":{"resultType":"unknown","result":[]}}`,
		`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"not-a-number"]}]}}`,
	}
	for _, body := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, body)
		}))
		client, _ := promclient.New(promclient.Config{URL: server.URL})
		if _, err := client.Query(context.Background(), "up", time.Time{}); err == nil {
			t.Errorf("Query(%s): got nil error, want error", body)
		}
		server.Close()
	}
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

const promtoolsQuery = "prometheus.query"
