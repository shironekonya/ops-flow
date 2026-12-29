package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"opsflow/internal/report"
)

// HeaderWebhookSignature carries the optional HMAC-SHA256 signature of the raw
// webhook body in the form "sha256=<hex>".
const HeaderWebhookSignature = "X-OpsFlow-Signature"

// webhookPayload is the JSON body posted to the generic webhook channel.
type webhookPayload struct {
	Event   string         `json:"event"`
	SentAt  time.Time      `json:"sent_at"`
	Title   string         `json:"title"`
	Result  string         `json:"result"`
	Summary string         `json:"summary"`
	Report  *report.Report `json:"report"`
}

// WebhookChannel posts the structured report as JSON to an arbitrary URL.
type WebhookChannel struct {
	url    string
	secret string
	client *http.Client
}

func newWebhookChannel(rawURL, secret string, client *http.Client) (*WebhookChannel, error) {
	rawURL = strings.TrimSpace(rawURL)
	if err := validateURL(rawURL); err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{}
	}
	return &WebhookChannel{url: rawURL, secret: secret, client: client}, nil
}

// Name returns the channel name used in logs.
func (c *WebhookChannel) Name() string { return "webhook" }

// Send posts the report payload and requires a 2xx response.
func (c *WebhookChannel) Send(ctx context.Context, rep *report.Report) error {
	if rep == nil {
		return errors.New("report is nil")
	}
	payload := webhookPayload{
		Event:   "workflow.report",
		SentAt:  time.Now().UTC(),
		Title:   reportTitle(rep),
		Result:  rep.Result,
		Summary: rep.Summary,
		Report:  rep,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode webhook payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "opsflow-notify")
	if c.secret != "" {
		mac := hmac.New(sha256.New, []byte(c.secret))
		_, _ = mac.Write(body)
		req.Header.Set(HeaderWebhookSignature, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("webhook request failed: %w", err)
	}
	raw, readErr := readLimitedResponse(resp)
	if readErr != nil {
		return fmt.Errorf("webhook read response: %w", readErr)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("webhook returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// readLimitedResponse drains and closes the response body, returning at most
// 4 KiB for error messages.
func readLimitedResponse(resp *http.Response) ([]byte, error) {
	if resp == nil || resp.Body == nil {
		return nil, nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return nil, err
	}
	return body, nil
}
