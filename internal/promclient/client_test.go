package promclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/promclient"
)

func newClient(t *testing.T, handler http.HandlerFunc) *promclient.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := promclient.New(promclient.Config{BaseURL: srv.URL, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c
}

func TestInstantQueryVector(t *testing.T) {
	var gotQuery string
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_ = r.ParseForm()
		gotQuery = r.PostForm.Get("query")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[
			{"metric":{"__name__":"up","instance":"10.0.0.1:9100","job":"node"},"value":[1735632000.123,"1"]},
			{"metric":{"__name__":"up","instance":"10.0.0.2:9100","job":"node"},"value":[1735632000.123,"0"]}
		]}}`))
	})

	res, err := c.InstantQuery(context.Background(), `up{job="node"}`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if gotQuery != `up{job="node"}` {
		t.Fatalf("query sent = %q", gotQuery)
	}
	if res.Type != "vector" || len(res.Samples) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	first := res.Samples[0]
	if first.Value != 1 || first.Labels["instance"] != "10.0.0.1:9100" || first.Labels["__name__"] != "up" {
		t.Fatalf("unexpected sample: %+v", first)
	}
	if first.Timestamp.Unix() != 1735632000 {
		t.Fatalf("timestamp = %s", first.Timestamp)
	}
	if res.Samples[1].Value != 0 {
		t.Fatalf("second sample = %+v", res.Samples[1])
	}
}

func TestInstantQueryMatrixIsFlattened(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"job":"api"},"values":[[1735632000,"0.5"],[1735632060,"0.75"]]}
		]}}`))
	})

	res, err := c.InstantQuery(context.Background(), "rate(http_requests_total[1m])")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(res.Samples) != 2 || res.Samples[0].Value != 0.5 || res.Samples[1].Value != 0.75 {
		t.Fatalf("unexpected samples: %+v", res.Samples)
	}
}

func TestInstantQueryScalar(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"scalar","result":[1735632000,"42"]}}`))
	})

	res, err := c.InstantQuery(context.Background(), "scalar(up)")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(res.Samples) != 1 || res.Samples[0].Value != 42 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestInstantQueryReportsPrometheusError(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","errorType":"bad_data","error":"parse error: unexpected end of input"}`))
	})

	_, err := c.InstantQuery(context.Background(), "up{")
	if err == nil || !strings.Contains(err.Error(), "bad_data") {
		t.Fatalf("err = %v, want bad_data", err)
	}
}

func TestInstantQueryReportsHTTPError(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream timeout", http.StatusBadGateway)
	})

	_, err := c.InstantQuery(context.Background(), "up")
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("err = %v, want HTTP 502", err)
	}
}

func TestInstantQueryRejectsEmptyQuery(t *testing.T) {
	c := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("server should not be called")
	})
	if _, err := c.InstantQuery(context.Background(), "  "); err == nil {
		t.Fatal("empty query should be rejected")
	}
}

func TestNewRejectsBadBaseURL(t *testing.T) {
	if _, err := promclient.New(promclient.Config{}); err == nil {
		t.Fatal("empty base URL should be rejected")
	}
	if _, err := promclient.New(promclient.Config{BaseURL: "localhost:9090"}); err == nil {
		t.Fatal("base URL without scheme should be rejected")
	}
}

func TestInstantQuerySendsBearerToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer srv.Close()

	c, err := promclient.New(promclient.Config{BaseURL: srv.URL, BearerToken: "secret-token"})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	res, err := c.InstantQuery(context.Background(), "up")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(res.Samples) != 0 {
		t.Fatalf("expected no samples, got %+v", res.Samples)
	}
}
