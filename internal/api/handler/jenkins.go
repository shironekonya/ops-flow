package handler

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"opsflow/internal/release"
)

const (
	// JenkinsWebhookSignatureHeader is the HMAC-SHA256 signature header used by
	// Jenkins webhook plugins (e.g. GitHub Integration Plugin).
	JenkinsWebhookSignatureHeader = "X-Hub-Signature-256"
	jenkinsWebhookSignaturePrefix = "sha256="
	maxWebhookBodyBytes           = 1 << 20 // 1 MiB
)

// JenkinsWebhookHandler receives Jenkins webhook events, verifies their origin
// with an HMAC-SHA256 shared secret, and optionally triggers an OpsFlow workflow
// via a release.Trigger. It never triggers Jenkins jobs.
type JenkinsWebhookHandler struct {
	logger  *slog.Logger
	secret  string
	trigger *release.Trigger
}

// NewJenkinsWebhookHandler creates a webhook handler. An empty secret disables
// the endpoint (all requests respond 503). Without a trigger the endpoint only
// acknowledges events.
func NewJenkinsWebhookHandler(logger *slog.Logger, secret string) *JenkinsWebhookHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &JenkinsWebhookHandler{logger: logger, secret: strings.TrimSpace(secret)}
}

// WithTrigger attaches a release trigger to the handler and returns it.
func (h *JenkinsWebhookHandler) WithTrigger(trigger *release.Trigger) *JenkinsWebhookHandler {
	h.trigger = trigger
	return h
}

// Handle receives POST /api/v1/webhooks/jenkins.
func (h *JenkinsWebhookHandler) Handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONResponse(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if h.secret == "" {
		writeJSONResponse(w, http.StatusServiceUnavailable, map[string]string{"error": "jenkins webhook is not configured"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBodyBytes+1))
	if err != nil {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	if len(body) > maxWebhookBodyBytes {
		writeJSONResponse(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
		return
	}
	if !h.verifySignature(r.Header.Get(JenkinsWebhookSignatureHeader), body) {
		h.logger.Warn("rejected jenkins webhook with invalid signature")
		writeJSONResponse(w, http.StatusUnauthorized, map[string]string{"error": "invalid webhook signature"})
		return
	}

	event, err := release.ParseEvent(body)
	if err != nil {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "invalid webhook payload: " + err.Error()})
		return
	}

	h.logger.Info("received jenkins webhook",
		"job", event.JobName,
		"build_number", event.BuildNumber,
		"status", event.Status,
		"application", event.Application,
		"environment", event.Environment,
	)
	response := map[string]any{
		"received":     true,
		"job":          event.JobName,
		"build_number": event.BuildNumber,
		"status":       event.Status,
		"url":          event.BuildURL,
		"application":  event.Application,
		"environment":  event.Environment,
		"dedup_key":    event.DedupKey,
	}
	if h.trigger != nil {
		result, err := h.trigger.Handle(r.Context(), event)
		if err != nil {
			h.logger.Error("trigger workflow from release event", "dedup_key", event.DedupKey, "error", err)
			writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": "failed to trigger workflow"})
			return
		}
		response["triggered"] = result.Triggered
		response["duplicate"] = result.Duplicate
		if result.WorkflowID != "" {
			response["workflow_id"] = result.WorkflowID
		}
		if result.RunID != "" {
			response["run_id"] = result.RunID
		}
		if result.Reason != "" {
			response["reason"] = result.Reason
		}
	}
	writeJSONResponse(w, http.StatusOK, response)
}

// verifySignature checks the HMAC-SHA256 signature of the raw body using a
// constant-time comparison. Credentials and secret values are never logged.
func (h *JenkinsWebhookHandler) verifySignature(header string, body []byte) bool {
	if !strings.HasPrefix(header, jenkinsWebhookSignaturePrefix) {
		return false
	}
	got, err := hex.DecodeString(strings.TrimPrefix(header, jenkinsWebhookSignaturePrefix))
	if err != nil || len(got) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(h.secret))
	_, _ = mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
