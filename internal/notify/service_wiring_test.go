package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"opsflow/internal/report"
)

func TestNewBuildsChannelsAndNotifies(t *testing.T) {
	var (
		mu     sync.Mutex
		counts = map[string]int{}
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		counts[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/webhook":
			w.WriteHeader(http.StatusOK)
		case "/group":
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		case "/wecom/cgi-bin/gettoken":
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","access_token":"token-1","expires_in":7200}`))
		case "/wecom/cgi-bin/message/send":
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	svc, err := New(Config{
		Enabled:       true,
		OnStatus:      []string{"FAILED"},
		Timeout:       2 * time.Second,
		Webhook:       WebhookConfig{URL: server.URL + "/webhook", Secret: "secret"},
		WeComGroupURL: server.URL + "/group",
		WeComApp: WeComAppConfig{
			CorpID:     "corp",
			CorpSecret: "corp-secret",
			AgentID:    1000002,
			ToUser:     "@all",
		},
		WeComBaseURL: server.URL + "/wecom",
	}, discardLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(svc.channels) != 3 {
		t.Fatalf("channels = %d, want 3", len(svc.channels))
	}

	// SUCCESS is filtered out by on_status; nothing should be delivered.
	success := sampleReport()
	success.RunStatus = "SUCCESS"
	success.Result = report.ResultPassed
	svc.Notify(context.Background(), success)
	mu.Lock()
	if len(counts) != 0 {
		t.Errorf("unexpected requests for filtered status: %#v", counts)
	}
	mu.Unlock()

	svc.Notify(context.Background(), sampleReport())
	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/webhook", "/group", "/wecom/cgi-bin/gettoken", "/wecom/cgi-bin/message/send"} {
		if counts[path] != 1 {
			t.Errorf("requests to %s = %d, want 1 (all=%#v)", path, counts[path], counts)
		}
	}
}
