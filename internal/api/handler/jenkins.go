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
)

const (
	// JenkinsWebhookSignatureHeader is the HMAC-SHA256 signature header used by
	// Jenkins webhook plugins (e.g. GitHub Integration Plugin).
	JenkinsWebhookSignatureHeader = "X-Hub-Signature-256"
	jenkinsWebhookSignaturePrefix = "sha256="
	maxWebhookBodyBytes           = 1 << 20 // 1 MiB
)

// JenkinsWebhookHandler receives Jenkins webhook events and verifies their
// origin with an HMAC-SHA256 shared secret. It only accepts events and never
// triggers Jenkins jobs or persists data.
type JenkinsWebhookHandler struct {
	logger *slog.Logger
	secret string
}

// NewJenkinsWebhookHandler creates a webhook handler. An empty secret disables
// the endpoint (all requests respond 503).
func NewJenkinsWebhookHandler(logger *slog.Logger, secret string) *JenkinsWebhookHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &JenkinsWebhookHandler{logger: logger, secret: strings.TrimSpace(secret)}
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

	var payload struct {
		Name     string `json:"name"`
		Job      string `json:"job"`
		BuildURL string `json:"build_url"`
		Build    struct {
			Number int    `json:"number"`
			Status string `json:"status"`
			Result string `json:"result"`
			Phase  string `json:"phase"`
			URL    string `json:"url"`
		} `json:"build"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "invalid webhook payload"})
		return
	}
	job := firstNonEmpty(payload.Name, payload.Job)
	if job == "" || payload.Build.Number <= 0 {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "webhook payload requires job name and build.number"})
		return
	}
	status := firstNonEmpty(payload.Build.Status, payload.Build.Result, payload.Build.Phase)
	url := firstNonEmpty(payload.Build.URL, payload.BuildURL)

	h.logger.Info("received jenkins webhook", "job", job, "build_number", payload.Build.Number, "status", status)
	writeJSONResponse(w, http.StatusOK, map[string]any{
		"received":     true,
		"job":          job,
		"build_number": payload.Build.Number,
		"status":       status,
		"url":          url,
	})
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func writeJSONResponse(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
