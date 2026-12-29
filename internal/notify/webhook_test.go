package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWebhookChannelSendWithSignature(t *testing.T) {
	var (
		mu      sync.Mutex
		payload webhookPayload
		rawBody []byte
		headers http.Header
		path    string
		method  string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded webhookPayload
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Errorf("decode webhook payload: %v", err)
		}
		mu.Lock()
		payload = decoded
		rawBody = body
		headers = r.Header.Clone()
		path = r.URL.Path
		method = r.Method
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	channel, err := newWebhookChannel(server.URL+"/hooks/opsflow", "top-secret", server.Client())
	if err != nil {
		t.Fatalf("newWebhookChannel: %v", err)
	}
	if channel.Name() != "webhook" {
		t.Errorf("Name() = %q, want webhook", channel.Name())
	}
	rep := sampleReport()
	if err := channel.Send(context.Background(), rep); err != nil {
		t.Fatalf("Send: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if method != http.MethodPost || path != "/hooks/opsflow" {
		t.Errorf("request = %s %s, want POST /hooks/opsflow", method, path)
	}
	if got := headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	if payload.Event != "workflow.report" || payload.Result != "failed" {
		t.Errorf("payload envelope = %#v", payload)
	}
	if payload.Title != "OpsFlow 发布验证失败 - deploy-app" {
		t.Errorf("payload.Title = %q", payload.Title)
	}
	if payload.Summary != rep.Summary {
		t.Errorf("payload.Summary = %q", payload.Summary)
	}
	if payload.SentAt.IsZero() || time.Since(payload.SentAt) > time.Minute {
		t.Errorf("payload.SentAt = %v", payload.SentAt)
	}
	if payload.Report == nil || payload.Report.RunID != "run-1" || len(payload.Report.Reasons) != len(rep.Reasons) {
		t.Errorf("payload.Report = %#v", payload.Report)
	}
	if payload.Report.Kubernetes.Checks[0].FailedChecks[0] != "pods_ready" {
		t.Errorf("nested report details lost: %#v", payload.Report.Kubernetes.Checks[0])
	}

	mac := hmac.New(sha256.New, []byte("top-secret"))
	_, _ = mac.Write(rawBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if got := headers.Get(HeaderWebhookSignature); got != wantSig {
		t.Errorf("%s = %q, want %q", HeaderWebhookSignature, got, wantSig)
	}
}

func TestWebhookChannelWithoutSecretOmitsSignature(t *testing.T) {
	var signature string
	var hasHeader bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasHeader = r.Header[http.CanonicalHeaderKey(HeaderWebhookSignature)]
		signature = r.Header.Get(HeaderWebhookSignature)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	channel, err := newWebhookChannel(server.URL, "", server.Client())
	if err != nil {
		t.Fatalf("newWebhookChannel: %v", err)
	}
	if err := channel.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if hasHeader || signature != "" {
		t.Errorf("unexpected signature header: present=%v value=%q", hasHeader, signature)
	}
}

func TestWebhookChannelErrors(t *testing.T) {
	if _, err := newWebhookChannel("not-a-url", "", nil); err == nil {
		t.Error("newWebhookChannel(invalid url): want error")
	}

	channel, err := newWebhookChannel("https://example.invalid", "", nil)
	if err != nil {
		t.Fatalf("newWebhookChannel: %v", err)
	}
	if err := channel.Send(context.Background(), nil); err == nil {
		t.Error("Send(nil report): want error")
	}

	t.Run("non-2xx response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal error"))
		}))
		defer server.Close()
		ch, err := newWebhookChannel(server.URL, "", server.Client())
		if err != nil {
			t.Fatalf("newWebhookChannel: %v", err)
		}
		err = ch.Send(context.Background(), sampleReport())
		if err == nil || !strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "internal error") {
			t.Errorf("Send error = %v, want HTTP 500 details", err)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()
		ch, err := newWebhookChannel(server.URL, "", server.Client())
		if err != nil {
			t.Fatalf("newWebhookChannel: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		start := time.Now()
		if err := ch.Send(ctx, sampleReport()); err == nil {
			t.Error("Send with expired context: want error")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Errorf("Send should return on context timeout, took %v", elapsed)
		}
	})
}
