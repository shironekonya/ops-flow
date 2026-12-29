package notify

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"opsflow/internal/report"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type fakeChannel struct {
	name  string
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, rep *report.Report) error
}

func (f *fakeChannel) Name() string { return f.name }

func (f *fakeChannel) Send(ctx context.Context, rep *report.Report) error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.fn != nil {
		return f.fn(ctx, rep)
	}
	return nil
}

func (f *fakeChannel) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func testReport(status string) *report.Report {
	return &report.Report{RunID: "run-1", WorkflowID: "wf-1", RunStatus: status, Result: report.ResultFailed}
}

func TestServiceNotifyFiltersByStatusAndEnabled(t *testing.T) {
	ch := &fakeChannel{name: "fake"}
	svc := &Service{
		enabled:  true,
		onStatus: map[string]struct{}{"FAILED": {}},
		timeout:  time.Second,
		channels: []Channel{ch},
		logger:   discardLogger(),
	}

	svc.Notify(context.Background(), testReport("SUCCESS"))
	if ch.Calls() != 0 {
		t.Fatalf("calls = %d, want 0 for filtered status", ch.Calls())
	}
	svc.Notify(context.Background(), testReport("FAILED"))
	if ch.Calls() != 1 {
		t.Fatalf("calls = %d, want 1", ch.Calls())
	}
	svc.Notify(context.Background(), testReport("failed")) // case-insensitive match
	if ch.Calls() != 2 {
		t.Fatalf("calls = %d, want 2", ch.Calls())
	}

	disabled := &Service{enabled: false, onStatus: map[string]struct{}{"FAILED": {}}, timeout: time.Second, channels: []Channel{ch}, logger: discardLogger()}
	disabled.Notify(context.Background(), testReport("FAILED"))
	if ch.Calls() != 2 {
		t.Fatalf("disabled service must not send, calls = %d", ch.Calls())
	}

	// nil safety
	var nilSvc *Service
	nilSvc.Notify(context.Background(), testReport("FAILED"))
	svc.Notify(context.Background(), nil)
}

func TestServiceNotifyContinuesAfterFailure(t *testing.T) {
	failing := &fakeChannel{name: "failing", fn: func(ctx context.Context, rep *report.Report) error {
		return errors.New("boom")
	}}
	ok := &fakeChannel{name: "ok"}
	svc := &Service{
		enabled:  true,
		onStatus: map[string]struct{}{"FAILED": {}},
		timeout:  time.Second,
		channels: []Channel{failing, ok},
		logger:   discardLogger(),
	}

	svc.Notify(context.Background(), testReport("FAILED"))
	if failing.Calls() != 1 || ok.Calls() != 1 {
		t.Errorf("calls = failing:%d ok:%d, want 1/1", failing.Calls(), ok.Calls())
	}
}

func TestServiceNotifyAppliesPerChannelTimeout(t *testing.T) {
	slowDone := make(chan struct{})
	slow := &fakeChannel{name: "slow", fn: func(ctx context.Context, rep *report.Report) error {
		defer close(slowDone)
		<-ctx.Done()
		return ctx.Err()
	}}
	ok := &fakeChannel{name: "ok"}
	svc := &Service{
		enabled:  true,
		onStatus: map[string]struct{}{"FAILED": {}},
		timeout:  40 * time.Millisecond,
		channels: []Channel{slow, ok},
		logger:   discardLogger(),
	}

	start := time.Now()
	svc.Notify(context.Background(), testReport("FAILED"))
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Errorf("Notify took %v, want timeout bound near 40ms", elapsed)
	}
	select {
	case <-slowDone:
	default:
		t.Error("slow channel context was not cancelled")
	}
	if ok.Calls() != 1 {
		t.Errorf("ok channel calls = %d, want 1 after slow timeout", ok.Calls())
	}
}

func TestNewValidationAndDefaults(t *testing.T) {
	t.Run("enabled without channel", func(t *testing.T) {
		if _, err := New(Config{Enabled: true}, discardLogger()); err == nil {
			t.Error("New(enabled, no channels): want error")
		}
	})
	t.Run("unsupported status", func(t *testing.T) {
		_, err := New(Config{OnStatus: []string{"RUNNING"}}, discardLogger())
		if err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Errorf("New(invalid status) error = %v", err)
		}
	})
	t.Run("empty status", func(t *testing.T) {
		_, err := New(Config{OnStatus: []string{" "}}, discardLogger())
		if err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("New(empty status) error = %v", err)
		}
	})
	t.Run("invalid webhook url", func(t *testing.T) {
		_, err := New(Config{Webhook: WebhookConfig{URL: "not-a-url"}}, discardLogger())
		if err == nil || !strings.Contains(err.Error(), "notify webhook") {
			t.Errorf("New(invalid webhook url) error = %v", err)
		}
	})
	t.Run("invalid group url", func(t *testing.T) {
		_, err := New(Config{WeComGroupURL: "ftp://example.com/hook"}, discardLogger())
		if err == nil || !strings.Contains(err.Error(), "notify wecom group") {
			t.Errorf("New(invalid group url) error = %v", err)
		}
	})
	t.Run("app credentials incomplete", func(t *testing.T) {
		_, err := New(Config{WeComApp: WeComAppConfig{CorpID: "corp"}}, discardLogger())
		if err == nil || !strings.Contains(err.Error(), "notify wecom app") {
			t.Errorf("New(incomplete app) error = %v", err)
		}
	})
	t.Run("disabled without channels is fine", func(t *testing.T) {
		svc, err := New(Config{}, discardLogger())
		if err != nil {
			t.Fatalf("New(disabled) error = %v", err)
		}
		if len(svc.channels) != 0 || svc.enabled {
			t.Errorf("unexpected service: %#v", svc)
		}
		if _, ok := svc.onStatus["SUCCESS"]; !ok {
			t.Error("default on_status should include SUCCESS")
		}
		if _, ok := svc.onStatus["FAILED"]; !ok {
			t.Error("default on_status should include FAILED")
		}
		if svc.timeout != 10*time.Second {
			t.Errorf("default timeout = %v, want 10s", svc.timeout)
		}
	})
}
