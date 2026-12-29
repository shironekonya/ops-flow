package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"opsflow/internal/report"
)

const (
	defaultWeComBaseURL = "https://qyapi.weixin.qq.com"
	wecomTokenMargin    = 5 * time.Minute
)

// WeComAppChannel sends markdown messages through a WeCom self-built app.
// The access token is cached in memory and refreshed once when WeCom reports an
// expired or invalid token.
type WeComAppChannel struct {
	baseURL    string
	corpID     string
	corpSecret string
	agentID    int
	toUser     string
	toParty    string
	toTag      string
	client     *http.Client
	now        func() time.Time

	mu          sync.Mutex
	token       string
	tokenExpiry time.Time
}

type wecomTokenResponse struct {
	ErrCode     int    `json:"errcode"`
	ErrMsg      string `json:"errmsg"`
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
}

func newWeComAppChannel(cfg WeComAppConfig, baseURL string, client *http.Client) (*WeComAppChannel, error) {
	cfg.CorpID = strings.TrimSpace(cfg.CorpID)
	cfg.CorpSecret = strings.TrimSpace(cfg.CorpSecret)
	cfg.ToUser = strings.TrimSpace(cfg.ToUser)
	cfg.ToParty = strings.TrimSpace(cfg.ToParty)
	cfg.ToTag = strings.TrimSpace(cfg.ToTag)
	if cfg.CorpID == "" || cfg.CorpSecret == "" {
		return nil, errors.New("wecom app requires corp_id and corp_secret")
	}
	if cfg.AgentID <= 0 {
		return nil, errors.New("wecom app requires a positive agent_id")
	}
	if cfg.ToUser == "" && cfg.ToParty == "" && cfg.ToTag == "" {
		cfg.ToUser = "@all"
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultWeComBaseURL
	}
	if err := validateURL(baseURL); err != nil {
		return nil, err
	}
	if client == nil {
		client = &http.Client{}
	}
	return &WeComAppChannel{
		baseURL:    baseURL,
		corpID:     cfg.CorpID,
		corpSecret: cfg.CorpSecret,
		agentID:    cfg.AgentID,
		toUser:     cfg.ToUser,
		toParty:    cfg.ToParty,
		toTag:      cfg.ToTag,
		client:     client,
		now:        time.Now,
	}, nil
}

// Name returns the channel name used in logs.
func (c *WeComAppChannel) Name() string { return "wecom_app" }

// Send sends one markdown app message. An expired cached token triggers one
// forced refresh and retry.
func (c *WeComAppChannel) Send(ctx context.Context, rep *report.Report) error {
	if rep == nil {
		return errors.New("report is nil")
	}
	content := renderMarkdown(rep, wecomAppMarkdownLimit)
	token, err := c.accessToken(ctx, false)
	if err != nil {
		return err
	}
	err = c.sendMessage(ctx, token, content)
	if err != nil && isWeComTokenError(err) {
		token, refreshErr := c.accessToken(ctx, true)
		if refreshErr != nil {
			return refreshErr
		}
		err = c.sendMessage(ctx, token, content)
	}
	return err
}

func (c *WeComAppChannel) accessToken(ctx context.Context, force bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !force && c.token != "" && c.now().Before(c.tokenExpiry) {
		return c.token, nil
	}

	endpoint := fmt.Sprintf("%s/cgi-bin/gettoken?corpid=%s&corpsecret=%s",
		c.baseURL, url.QueryEscape(c.corpID), url.QueryEscape(c.corpSecret))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build wecom gettoken request: %w", err)
	}
	req.Header.Set("User-Agent", "opsflow-notify")
	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("wecom gettoken request failed: %w", err)
	}
	raw, readErr := readLimitedResponse(resp)
	if readErr != nil {
		return "", fmt.Errorf("wecom gettoken read response: %w", readErr)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fmt.Errorf("wecom gettoken returned HTTP %d", resp.StatusCode)
	}
	var result wecomTokenResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("wecom gettoken invalid response: %w", err)
	}
	if result.ErrCode != 0 {
		return "", &wecomAPIError{Op: "gettoken", Code: result.ErrCode, Message: result.ErrMsg}
	}
	if result.AccessToken == "" {
		return "", errors.New("wecom gettoken response is missing access_token")
	}

	ttl := time.Duration(result.ExpiresIn)*time.Second - wecomTokenMargin
	if ttl <= 0 {
		ttl = time.Duration(result.ExpiresIn) * time.Second / 2
	}
	if ttl <= 0 {
		ttl = time.Minute
	}
	c.token = result.AccessToken
	c.tokenExpiry = c.now().Add(ttl)
	return c.token, nil
}

func (c *WeComAppChannel) sendMessage(ctx context.Context, token, content string) error {
	payload := map[string]any{
		"touser":  c.toUser,
		"toparty": c.toParty,
		"totag":   c.toTag,
		"msgtype": "markdown",
		"agentid": c.agentID,
		"markdown": map[string]string{
			"content": content,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode wecom app payload: %w", err)
	}
	endpoint := fmt.Sprintf("%s/cgi-bin/message/send?access_token=%s", c.baseURL, url.QueryEscape(token))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build wecom app request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "opsflow-notify")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("wecom app send request failed: %w", err)
	}
	raw, readErr := readLimitedResponse(resp)
	if readErr != nil {
		return fmt.Errorf("wecom app read response: %w", readErr)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("wecom app send returned HTTP %d", resp.StatusCode)
	}
	var result wecomResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("wecom app invalid response: %w", err)
	}
	if result.ErrCode != 0 {
		return &wecomAPIError{Op: "message/send", Code: result.ErrCode, Message: result.ErrMsg}
	}
	return nil
}

func isWeComTokenError(err error) bool {
	var apiErr *wecomAPIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == 40014 || apiErr.Code == 42001
	}
	return false
}
