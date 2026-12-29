package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type appTestServer struct {
	t           *testing.T
	mu          sync.Mutex
	tokenCalls  int
	sendCalls   int
	getTokenFn  func(w http.ResponseWriter, r *http.Request)
	sendFn      func(w http.ResponseWriter, r *http.Request, body map[string]any) (int, string)
	lastSend    map[string]any
	sendTokens  []string
	gotTokenReq map[string]string
	server      *httptest.Server
}

func newAppTestServer(t *testing.T) *appTestServer {
	t.Helper()
	ts := &appTestServer{t: t, sendFn: func(w http.ResponseWriter, r *http.Request, body map[string]any) (int, string) {
		return http.StatusOK, `{"errcode":0,"errmsg":"ok"}`
	}}
	ts.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			ts.mu.Lock()
			ts.tokenCalls++
			ts.gotTokenReq = map[string]string{
				"corpid":     r.URL.Query().Get("corpid"),
				"corpsecret": r.URL.Query().Get("corpsecret"),
			}
			fn := ts.getTokenFn
			ts.mu.Unlock()
			if fn != nil {
				fn(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok","access_token":"token-1","expires_in":7200}`))
		case "/cgi-bin/message/send":
			raw, _ := io.ReadAll(r.Body)
			var body map[string]any
			if err := json.Unmarshal(raw, &body); err != nil {
				ts.t.Errorf("decode message/send body: %v", err)
			}
			ts.mu.Lock()
			ts.sendCalls++
			ts.lastSend = body
			ts.sendTokens = append(ts.sendTokens, r.URL.Query().Get("access_token"))
			fn := ts.sendFn
			ts.mu.Unlock()
			status, respBody := fn(w, r, body)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(respBody))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.server.Close)
	return ts
}

func TestWeComAppSendCachesTokenAndRefreshesOnExpiry(t *testing.T) {
	ts := newAppTestServer(t)
	ts.getTokenFn = func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		token := fmt.Sprintf("token-%d", ts.tokenCalls)
		ts.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"errcode":0,"errmsg":"ok","access_token":%q,"expires_in":7200}`, token)
	}

	channel, err := newWeComAppChannel(WeComAppConfig{
		CorpID:     "corp-1",
		CorpSecret: "secret-1",
		AgentID:    1000002,
		ToUser:     "alice",
		ToParty:    "2",
		ToTag:      "ops",
	}, ts.server.URL, ts.server.Client())
	if err != nil {
		t.Fatalf("newWeComAppChannel: %v", err)
	}
	if channel.Name() != "wecom_app" {
		t.Errorf("Name() = %q, want wecom_app", channel.Name())
	}
	current := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	channel.now = func() time.Time { return current }

	if err := channel.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if err := channel.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("second Send: %v", err)
	}
	ts.mu.Lock()
	if ts.tokenCalls != 1 {
		t.Errorf("tokenCalls = %d, want 1 (cached)", ts.tokenCalls)
	}
	if ts.sendCalls != 2 {
		t.Errorf("sendCalls = %d, want 2", ts.sendCalls)
	}
	if ts.gotTokenReq["corpid"] != "corp-1" || ts.gotTokenReq["corpsecret"] != "secret-1" {
		t.Errorf("gettoken query = %#v", ts.gotTokenReq)
	}
	for i, token := range ts.sendTokens {
		if token != "token-1" {
			t.Errorf("sendTokens[%d] = %q, want token-1", i, token)
		}
	}
	body := ts.lastSend
	ts.mu.Unlock()

	if body["touser"] != "alice" || body["toparty"] != "2" || body["totag"] != "ops" {
		t.Errorf("recipients = %#v", body)
	}
	if body["msgtype"] != "markdown" {
		t.Errorf("msgtype = %v, want markdown", body["msgtype"])
	}
	if agent, ok := body["agentid"].(float64); !ok || int(agent) != 1000002 {
		t.Errorf("agentid = %#v, want 1000002", body["agentid"])
	}
	markdown, ok := body["markdown"].(map[string]any)
	if !ok {
		t.Fatalf("markdown = %#v", body["markdown"])
	}
	content, _ := markdown["content"].(string)
	for _, want := range []string{"OpsFlow 发布验证失败", "run-1", "pods_ready"} {
		if !strings.Contains(content, want) {
			t.Errorf("markdown content missing %q", want)
		}
	}
	if len(content) > wecomAppMarkdownLimit {
		t.Errorf("content size = %d, want <= %d", len(content), wecomAppMarkdownLimit)
	}

	// Advancing past the 7200s expiry (minus margin) forces a new token fetch.
	current = current.Add(2 * time.Hour)
	ts.mu.Lock()
	ts.mu.Unlock()
	if err := channel.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("third Send after expiry: %v", err)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.tokenCalls != 2 {
		t.Errorf("tokenCalls = %d, want 2 after expiry", ts.tokenCalls)
	}
	if ts.sendCalls != 3 || ts.sendTokens[2] != "token-2" {
		t.Errorf("sendCalls = %d tokens=%#v, want 3 with token-2", ts.sendCalls, ts.sendTokens)
	}
}

func TestWeComAppRetriesOnceOnExpiredToken(t *testing.T) {
	ts := newAppTestServer(t)
	ts.getTokenFn = func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		token := fmt.Sprintf("token-%d", ts.tokenCalls)
		ts.mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"errcode":0,"errmsg":"ok","access_token":%q,"expires_in":7200}`, token)
	}
	ts.sendFn = func(w http.ResponseWriter, r *http.Request, body map[string]any) (int, string) {
		if r.URL.Query().Get("access_token") == "token-1" {
			return http.StatusOK, `{"errcode":42001,"errmsg":"access_token expired"}`
		}
		return http.StatusOK, `{"errcode":0,"errmsg":"ok"}`
	}

	channel, err := newWeComAppChannel(WeComAppConfig{CorpID: "corp", CorpSecret: "secret", AgentID: 1}, ts.server.URL, ts.server.Client())
	if err != nil {
		t.Fatalf("newWeComAppChannel: %v", err)
	}
	if err := channel.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.tokenCalls != 2 {
		t.Errorf("tokenCalls = %d, want 2", ts.tokenCalls)
	}
	if ts.sendCalls != 2 {
		t.Errorf("sendCalls = %d, want 2", ts.sendCalls)
	}
	if len(ts.sendTokens) != 2 || ts.sendTokens[0] != "token-1" || ts.sendTokens[1] != "token-2" {
		t.Errorf("sendTokens = %#v, want [token-1 token-2]", ts.sendTokens)
	}
	if ts.lastSend["touser"] != "@all" {
		t.Errorf("default touser = %v, want @all", ts.lastSend["touser"])
	}
}

func TestWeComAppRetryFailureAndNonTokenError(t *testing.T) {
	t.Run("retry also fails", func(t *testing.T) {
		ts := newAppTestServer(t)
		ts.sendFn = func(w http.ResponseWriter, r *http.Request, body map[string]any) (int, string) {
			return http.StatusOK, `{"errcode":40014,"errmsg":"invalid access_token"}`
		}
		channel, err := newWeComAppChannel(WeComAppConfig{CorpID: "corp", CorpSecret: "secret", AgentID: 1}, ts.server.URL, ts.server.Client())
		if err != nil {
			t.Fatalf("newWeComAppChannel: %v", err)
		}
		err = channel.Send(context.Background(), sampleReport())
		if err == nil || !strings.Contains(err.Error(), "40014") {
			t.Errorf("Send error = %v, want errcode 40014", err)
		}
		ts.mu.Lock()
		defer ts.mu.Unlock()
		if ts.tokenCalls != 2 || ts.sendCalls != 2 {
			t.Errorf("tokenCalls/sendCalls = %d/%d, want 2/2", ts.tokenCalls, ts.sendCalls)
		}
	})

	t.Run("non token error is not retried", func(t *testing.T) {
		ts := newAppTestServer(t)
		ts.sendFn = func(w http.ResponseWriter, r *http.Request, body map[string]any) (int, string) {
			return http.StatusOK, `{"errcode":81013,"errmsg":"userid not found"}`
		}
		channel, err := newWeComAppChannel(WeComAppConfig{CorpID: "corp", CorpSecret: "secret", AgentID: 1}, ts.server.URL, ts.server.Client())
		if err != nil {
			t.Fatalf("newWeComAppChannel: %v", err)
		}
		err = channel.Send(context.Background(), sampleReport())
		if err == nil || !strings.Contains(err.Error(), "81013") {
			t.Errorf("Send error = %v, want errcode 81013", err)
		}
		ts.mu.Lock()
		defer ts.mu.Unlock()
		if ts.tokenCalls != 1 || ts.sendCalls != 1 {
			t.Errorf("tokenCalls/sendCalls = %d/%d, want 1/1", ts.tokenCalls, ts.sendCalls)
		}
	})
}

func TestWeComAppGetTokenError(t *testing.T) {
	ts := newAppTestServer(t)
	ts.getTokenFn = func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errcode":40001,"errmsg":"invalid credential"}`))
	}
	channel, err := newWeComAppChannel(WeComAppConfig{CorpID: "corp", CorpSecret: "wrong", AgentID: 1}, ts.server.URL, ts.server.Client())
	if err != nil {
		t.Fatalf("newWeComAppChannel: %v", err)
	}
	err = channel.Send(context.Background(), sampleReport())
	if err == nil || !strings.Contains(err.Error(), "40001") || !strings.Contains(err.Error(), "gettoken") {
		t.Errorf("Send error = %v, want gettoken errcode 40001", err)
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.sendCalls != 0 {
		t.Errorf("sendCalls = %d, want 0 when token fetch fails", ts.sendCalls)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("error must not leak corp_secret: %v", err)
	}
}

func TestWeComAppValidation(t *testing.T) {
	if _, err := newWeComAppChannel(WeComAppConfig{CorpSecret: "s", AgentID: 1}, "", nil); err == nil {
		t.Error("missing corp_id: want error")
	}
	if _, err := newWeComAppChannel(WeComAppConfig{CorpID: "c", AgentID: 1}, "", nil); err == nil {
		t.Error("missing corp_secret: want error")
	}
	if _, err := newWeComAppChannel(WeComAppConfig{CorpID: "c", CorpSecret: "s"}, "", nil); err == nil {
		t.Error("missing agent_id: want error")
	}
	if _, err := newWeComAppChannel(WeComAppConfig{CorpID: "c", CorpSecret: "s", AgentID: 1}, "ftp://bad", nil); err == nil {
		t.Error("invalid base URL: want error")
	}

	channel, err := newWeComAppChannel(WeComAppConfig{CorpID: "c", CorpSecret: "s", AgentID: 1}, "", nil)
	if err != nil {
		t.Fatalf("newWeComAppChannel(default base URL): %v", err)
	}
	if channel.baseURL != defaultWeComBaseURL {
		t.Errorf("baseURL = %q, want %q", channel.baseURL, defaultWeComBaseURL)
	}
	if channel.toUser != "@all" {
		t.Errorf("default toUser = %q, want @all", channel.toUser)
	}
	if err := channel.Send(context.Background(), nil); err == nil {
		t.Error("Send(nil report): want error")
	}
}
