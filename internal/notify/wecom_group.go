package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"opsflow/internal/report"
)

// wecomResponse is the common JSON envelope returned by WeCom APIs.
type wecomResponse struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

// wecomAPIError is returned when a WeCom API reports a non-zero errcode.
type wecomAPIError struct {
	Op      string
	Code    int
	Message string
}

func (e *wecomAPIError) Error() string {
	return fmt.Sprintf("wecom %s error %d: %s", e.Op, e.Code, e.Message)
}

// WeComGroupChannel sends markdown messages through a WeCom group robot
// webhook URL.
type WeComGroupChannel struct {
	url    string
	client *http.Client
}

func newWeComGroupChannel(rawURL string, client *http.Client) (*WeComGroupChannel, error) {
	rawURL = strings.TrimSpace(rawURL)
	if err := validateURL(rawURL); err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{}
	}
	return &WeComGroupChannel{url: rawURL, client: client}, nil
}

// Name returns the channel name used in logs.
func (c *WeComGroupChannel) Name() string { return "wecom_group" }

// Send posts a markdown message to the group robot and checks the errcode.
func (c *WeComGroupChannel) Send(ctx context.Context, rep *report.Report) error {
	if rep == nil {
		return errors.New("report is nil")
	}
	content := renderMarkdown(rep, wecomGroupMarkdownLimit)
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"content": content},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode wecom group payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build wecom group request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "opsflow-notify")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("wecom group robot request failed: %w", err)
	}
	raw, readErr := readLimitedResponse(resp)
	if readErr != nil {
		return fmt.Errorf("wecom group robot read response: %w", readErr)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("wecom group robot returned HTTP %d", resp.StatusCode)
	}
	var result wecomResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("wecom group robot invalid response: %w", err)
	}
	if result.ErrCode != 0 {
		return &wecomAPIError{Op: "group robot", Code: result.ErrCode, Message: result.ErrMsg}
	}
	return nil
}
