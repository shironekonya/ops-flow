package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

const testEnvelope = `{"event":"workflow.report","title":"OpsFlow 发布验证通过 - deploy-app","result":"passed","summary":"all good","report":{"run_id":"run-1"}}`

func fixedNow() time.Time {
	return time.Date(2026, 12, 28, 23, 30, 0, 0, time.UTC)
}

func TestHandlerAcceptsValidSignature(t *testing.T) {
	var out bytes.Buffer
	handler := newHandler("/hook", "test-secret", &out, fixedNow, false)
	req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(testEnvelope))
	req.Header.Set("X-OpsFlow-Signature", signBody("test-secret", []byte(testEnvelope)))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"received":true`) {
		t.Errorf("response = %q, want received true", rec.Body.String())
	}
	printed := out.String()
	for _, want := range []string{"signature=valid", "event=workflow.report", "result=passed", "title=OpsFlow 发布验证通过 - deploy-app", `"run_id": "run-1"`} {
		if !strings.Contains(printed, want) {
			t.Errorf("output missing %q:\n%s", want, printed)
		}
	}
}

func TestHandlerRejectsInvalidSignature(t *testing.T) {
	var out bytes.Buffer
	handler := newHandler("/hook", "test-secret", &out, fixedNow, false)
	req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(testEnvelope))
	req.Header.Set("X-OpsFlow-Signature", "sha256=deadbeef")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if !strings.Contains(out.String(), "signature=INVALID") {
		t.Errorf("output missing INVALID marker:\n%s", out.String())
	}
}

func TestHandlerWithoutSecretAcceptsUnsigned(t *testing.T) {
	var out bytes.Buffer
	handler := newHandler("/hook", "", &out, fixedNow, true)
	req := httptest.NewRequest(http.MethodPost, "/hook", strings.NewReader(testEnvelope))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	printed := out.String()
	if !strings.Contains(printed, "signature=ignored") {
		t.Errorf("output missing ignored marker:\n%s", printed)
	}
	if !strings.Contains(printed, "event=workflow.report") {
		t.Errorf("output missing summary line:\n%s", printed)
	}
	if strings.Contains(printed, `"run_id"`) {
		t.Errorf("quiet mode printed full payload:\n%s", printed)
	}
}

func TestHandlerRejectsNonPost(t *testing.T) {
	var out bytes.Buffer
	handler := newHandler("/hook", "", &out, fixedNow, false)
	req := httptest.NewRequest(http.MethodGet, "/hook", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
	if rec.Header().Get("Allow") != http.MethodPost {
		t.Errorf("Allow = %q, want POST", rec.Header().Get("Allow"))
	}
}
