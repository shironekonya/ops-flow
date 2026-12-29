package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"opsflow/internal/report"
)

func TestWeComGroupSend(t *testing.T) {
	var (
		mu       sync.Mutex
		msgType  string
		content  string
		reqCount int
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			MsgType  string `json:"msgtype"`
			Markdown struct {
				Content string `json:"content"`
			} `json:"markdown"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("decode group payload: %v", err)
		}
		mu.Lock()
		reqCount++
		msgType = payload.MsgType
		content = payload.Markdown.Content
		mu.Unlock()
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer server.Close()

	channel, err := newWeComGroupChannel(server.URL+"/cgi-bin/webhook/send?key=test", server.Client())
	if err != nil {
		t.Fatalf("newWeComGroupChannel: %v", err)
	}
	if channel.Name() != "wecom_group" {
		t.Errorf("Name() = %q, want wecom_group", channel.Name())
	}

	rep := sampleReport()
	if err := channel.Send(context.Background(), rep); err != nil {
		t.Fatalf("Send: %v", err)
	}
	mu.Lock()
	if msgType != "markdown" {
		t.Errorf("msgtype = %q, want markdown", msgType)
	}
	for _, want := range []string{"## OpsFlow 发布验证失败 - deploy-app", "run-1", "pods_ready", "cpu=2.5 cores"} {
		if !strings.Contains(content, want) {
			t.Errorf("markdown content missing %q\n%s", want, content)
		}
	}
	mu.Unlock()

	// Oversized report content must stay within the WeCom group limit.
	longRep := sampleReport()
	longRep.Reasons = []report.Reason{{Code: report.ReasonRunFailed, Message: strings.Repeat("原因很长", 2000)}}
	if err := channel.Send(context.Background(), longRep); err != nil {
		t.Fatalf("Send(long): %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if reqCount != 2 {
		t.Errorf("request count = %d, want 2", reqCount)
	}
	if len(content) > wecomGroupMarkdownLimit {
		t.Errorf("content size = %d, want <= %d", len(content), wecomGroupMarkdownLimit)
	}
	if !utf8.ValidString(content) {
		t.Error("content is not valid UTF-8")
	}
}

func TestWeComGroupErrors(t *testing.T) {
	if _, err := newWeComGroupChannel("bad-url", nil); err == nil {
		t.Error("newWeComGroupChannel(invalid url): want error")
	}

	channel, err := newWeComGroupChannel("https://example.invalid", nil)
	if err != nil {
		t.Fatalf("newWeComGroupChannel: %v", err)
	}
	if err := channel.Send(context.Background(), nil); err == nil {
		t.Error("Send(nil report): want error")
	}

	t.Run("errcode", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"errcode":93000,"errmsg":"invalid webhook url"}`))
		}))
		defer server.Close()
		ch, err := newWeComGroupChannel(server.URL, server.Client())
		if err != nil {
			t.Fatalf("newWeComGroupChannel: %v", err)
		}
		err = ch.Send(context.Background(), sampleReport())
		if err == nil || !strings.Contains(err.Error(), "93000") || !strings.Contains(err.Error(), "group robot") {
			t.Errorf("Send error = %v, want errcode 93000", err)
		}
	})

	t.Run("http error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer server.Close()
		ch, err := newWeComGroupChannel(server.URL, server.Client())
		if err != nil {
			t.Fatalf("newWeComGroupChannel: %v", err)
		}
		err = ch.Send(context.Background(), sampleReport())
		if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
			t.Errorf("Send error = %v, want HTTP 502", err)
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`not-json`))
		}))
		defer server.Close()
		ch, err := newWeComGroupChannel(server.URL, server.Client())
		if err != nil {
			t.Fatalf("newWeComGroupChannel: %v", err)
		}
		if err := ch.Send(context.Background(), sampleReport()); err == nil {
			t.Error("Send(invalid response): want error")
		}
	})
}
