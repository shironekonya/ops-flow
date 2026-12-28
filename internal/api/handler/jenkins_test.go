package handler_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"opsflow/internal/api/handler"
)

func sign(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestJenkinsWebhookValidSignature(t *testing.T) {
	h := handler.NewJenkinsWebhookHandler(nil, "top-secret")
	body := []byte(`{"name":"deploy-app","build":{"number":42,"status":"SUCCESS","url":"http://jenkins/job/deploy-app/42/"}}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
	req.Header.Set(handler.JenkinsWebhookSignatureHeader, sign(body, "top-secret"))
	rec := httptest.NewRecorder()
	h.Handle(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out["received"] != true || out["job"] != "deploy-app" || out["build_number"] != float64(42) || out["status"] != "SUCCESS" {
		t.Errorf("response = %+v", out)
	}
}

func TestJenkinsWebhookRejectsInvalidSignatures(t *testing.T) {
	h := handler.NewJenkinsWebhookHandler(nil, "top-secret")
	body := []byte(`{"name":"deploy-app","build":{"number":42,"status":"SUCCESS"}}`)
	cases := []struct {
		name   string
		header string
	}{
		{"missing", ""},
		{"wrong_secret", sign(body, "other-secret")},
		{"wrong_prefix", "sha1=" + strings.TrimPrefix(sign(body, "top-secret"), "sha256=")},
		{"not_hex", "sha256=zzzz"},
		{"short_digest", "sha256=abcd"},
		{"tampered_body", sign([]byte(`{"name":"other","build":{"number":1}}`), "top-secret")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
			if tc.header != "" {
				req.Header.Set(handler.JenkinsWebhookSignatureHeader, tc.header)
			}
			rec := httptest.NewRecorder()
			h.Handle(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestJenkinsWebhookNotConfigured(t *testing.T) {
	h := handler.NewJenkinsWebhookHandler(nil, "")
	body := []byte(`{"name":"deploy-app","build":{"number":42}}`)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
	req.Header.Set(handler.JenkinsWebhookSignatureHeader, sign(body, ""))
	rec := httptest.NewRecorder()
	h.Handle(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

func TestJenkinsWebhookMethodAndPayloadValidation(t *testing.T) {
	h := handler.NewJenkinsWebhookHandler(nil, "top-secret")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/webhooks/jenkins", nil)
	rec := httptest.NewRecorder()
	h.Handle(rec, req)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Errorf("GET status = %d, Allow = %q, want 405 / POST", rec.Code, rec.Header().Get("Allow"))
	}

	invalid := []string{
		`not json`,
		`{}`,
		`{"name":"deploy-app"}`,
		`{"build":{"number":42}}`,
		`{"name":"deploy-app","build":{"number":0}}`,
	}
	for _, body := range invalid {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", strings.NewReader(body))
		req.Header.Set(handler.JenkinsWebhookSignatureHeader, sign([]byte(body), "top-secret"))
		rec := httptest.NewRecorder()
		h.Handle(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("payload %q status = %d, want 400", body, rec.Code)
		}
	}
}

func TestJenkinsWebhookBodyTooLarge(t *testing.T) {
	h := handler.NewJenkinsWebhookHandler(nil, "top-secret")
	body := bytes.Repeat([]byte("a"), (1<<20)+1)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/jenkins", bytes.NewReader(body))
	req.Header.Set(handler.JenkinsWebhookSignatureHeader, sign(body, "top-secret"))
	rec := httptest.NewRecorder()
	h.Handle(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", rec.Code)
	}
}
