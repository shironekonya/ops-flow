// Package jenkinsclient wraps the Jenkins REST API for read-only Job and Build
// queries used by OpsFlow tools.
package jenkinsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"opsflow/internal/tools"
)

const (
	defaultTimeout    = 10 * time.Second
	maxResponseSize   = 8 << 20  // 8 MiB
	defaultMaxLogSize = 64 << 10 // 64 KiB
	maxAllowedLogSize = 1 << 20  // 1 MiB
)

// Config configures the Jenkins HTTP API client.
type Config struct {
	URL           string
	Username      string
	APIToken      string
	WebhookSecret string
	Timeout       time.Duration
	MaxLogBytes   int
}

func (c Config) withDefaults() Config {
	c.URL = strings.TrimSpace(c.URL)
	c.Username = strings.TrimSpace(c.Username)
	c.WebhookSecret = strings.TrimSpace(c.WebhookSecret)
	if c.Timeout <= 0 {
		c.Timeout = defaultTimeout
	}
	if c.MaxLogBytes <= 0 {
		c.MaxLogBytes = defaultMaxLogSize
	}
	if c.MaxLogBytes > maxAllowedLogSize {
		c.MaxLogBytes = maxAllowedLogSize
	}
	return c
}

// Validate checks the configuration without contacting the server.
func (c Config) Validate() error {
	parsed, err := url.Parse(c.URL)
	if err != nil {
		return fmt.Errorf("invalid jenkins url %q: %w", c.URL, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("jenkins url %q must use http or https", c.URL)
	}
	if parsed.Host == "" {
		return fmt.Errorf("jenkins url %q is missing a host", c.URL)
	}
	if (c.Username == "") != (c.APIToken == "") {
		return errors.New("jenkins username and api_token must both be set or both be empty")
	}
	return nil
}

// Client queries a Jenkins server over HTTP.
type Client struct {
	baseURL       string
	httpClient    *http.Client
	username      string
	apiToken      string
	webhookSecret string
	timeout       time.Duration
	maxLogBytes   int
}

// New builds a Client from cfg. It validates the URL but does not dial the server.
// Credentials are never included in error messages or logs.
func New(cfg Config) (*Client, error) {
	cfg = cfg.withDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Client{
		baseURL:       strings.TrimRight(cfg.URL, "/"),
		httpClient:    &http.Client{},
		username:      cfg.Username,
		apiToken:      cfg.APIToken,
		webhookSecret: cfg.WebhookSecret,
		timeout:       cfg.Timeout,
		maxLogBytes:   cfg.MaxLogBytes,
	}, nil
}

// Timeout returns the configured default per-request timeout.
func (c *Client) Timeout() time.Duration { return c.timeout }

// MaxLogBytes returns the configured console log limit.
func (c *Client) MaxLogBytes() int { return c.maxLogBytes }

// WebhookSecret returns the configured shared secret for webhook verification.
func (c *Client) WebhookSecret() string { return c.webhookSecret }

// Job describes a Jenkins Job from /job/<path>/api/json.
type Job struct {
	Name                      string     `json:"name"`
	FullName                  string     `json:"fullName"`
	URL                       string     `json:"url"`
	Color                     string     `json:"color"`
	Buildable                 bool       `json:"buildable"`
	InQueue                   bool       `json:"inQueue"`
	LastBuildNumber           int        `json:"lastBuildNumber"`
	LastCompletedBuildNumber  int        `json:"lastCompletedBuildNumber"`
	LastSuccessfulBuildNumber int        `json:"lastSuccessfulBuildNumber"`
	LastFailedBuildNumber     int        `json:"lastFailedBuildNumber"`
	LastBuildResult           string     `json:"lastBuildResult"`
	Builds                    []BuildRef `json:"builds"`
}

// BuildRef is a compact reference to a build inside a Job response.
type BuildRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// Build describes a Jenkins Build from /job/<path>/<number>/api/json.
type Build struct {
	Number      int      `json:"number"`
	DisplayName string   `json:"displayName"`
	Result      string   `json:"result"`
	Building    bool     `json:"building"`
	Duration    int64    `json:"duration"`
	Timestamp   int64    `json:"timestamp"`
	URL         string   `json:"url"`
	Actions     []Action `json:"actions"`
}

// Action holds build parameters extracted from Jenkins actions.
type Action struct {
	Parameters []Parameter `json:"parameters"`
}

// Parameter is a single build parameter.
type Parameter struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

// ConsoleLog holds a bounded tail of a build's console output.
type ConsoleLog struct {
	Text       string
	TotalBytes int
	Truncated  bool
}

type apiError struct {
	status int
}

func (e *apiError) Error() string {
	return fmt.Sprintf("jenkins api status %d", e.status)
}

// Job fetches the metadata of a Job. The name may contain folder segments
// separated by "/", e.g. "folder/app".
func (c *Client) Job(ctx context.Context, name string) (*Job, error) {
	var job Job
	if err := c.getJSON(ctx, jobPath(name)+"/api/json", &job); err != nil {
		return nil, err
	}
	return &job, nil
}

// Build fetches the metadata of a specific build number.
func (c *Client) Build(ctx context.Context, name string, number int) (*Build, error) {
	var build Build
	path := fmt.Sprintf("%s/%d/api/json", jobPath(name), number)
	if err := c.getJSON(ctx, path, &build); err != nil {
		return nil, err
	}
	return &build, nil
}

// ConsoleText fetches a build's console log, bounded to the configured
// MaxLogBytes. When the log exceeds the limit, only the last MaxLogBytes bytes
// are kept.
func (c *Client) ConsoleText(ctx context.Context, name string, number int) (*ConsoleLog, error) {
	return c.ConsoleTextWithLimit(ctx, name, number, c.maxLogBytes)
}

// ConsoleTextWithLimit fetches a build's console log bounded to maxBytes. A
// non-positive maxBytes falls back to the configured MaxLogBytes.
func (c *Client) ConsoleTextWithLimit(ctx context.Context, name string, number int, maxBytes int) (*ConsoleLog, error) {
	if maxBytes <= 0 {
		maxBytes = c.maxLogBytes
	}
	if maxBytes > maxAllowedLogSize {
		maxBytes = maxAllowedLogSize
	}
	path := fmt.Sprintf("%s/%d/consoleText", jobPath(name), number)
	body, err := c.getBytes(ctx, path)
	if err != nil {
		return nil, err
	}
	result := &ConsoleLog{TotalBytes: len(body)}
	if len(body) > maxBytes {
		result.Truncated = true
		body = body[len(body)-maxBytes:]
	}
	result.Text = string(body)
	return result, nil
}

func jobPath(name string) string {
	segments := strings.Split(strings.Trim(strings.TrimSpace(name), "/"), "/")
	parts := make([]string, 0, len(segments))
	for _, seg := range segments {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		parts = append(parts, "job/"+url.PathEscape(seg))
	}
	return strings.Join(parts, "/")
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	body, err := c.getBytes(ctx, path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode jenkins response: %w", err)
	}
	return nil
}

func (c *Client) getBytes(ctx context.Context, path string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	target := c.baseURL + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("create jenkins request: %w", err)
	}
	req.Header.Set("Accept", "application/json, text/plain")
	if c.username != "" {
		req.SetBasicAuth(c.username, c.apiToken)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("read jenkins response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &apiError{status: resp.StatusCode}
	}
	return body, nil
}

// WrapError maps a Jenkins API error to a categorized *tools.ToolError.
// Bad data, credential failures and missing resources are business errors
// (not retried); timeouts and server errors are transient system failures.
func (c *Client) WrapError(tool, resource string, err error) error {
	if err == nil {
		return nil
	}
	var toolErr *tools.ToolError
	if errors.As(err, &toolErr) {
		return toolErr
	}
	message := "jenkins query failed"
	if resource != "" {
		message = fmt.Sprintf("%s query failed", resource)
	}
	var apiErr *apiError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &tools.ToolError{Category: tools.CategoryTimeout, Tool: tool, Message: message + ": timeout", Err: err}
	case errors.Is(err, context.Canceled):
		return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": canceled", Err: err}
	case errors.As(err, &apiErr):
		switch {
		case apiErr.status == http.StatusBadRequest:
			return &tools.ToolError{Category: tools.CategoryInvalidInput, Tool: tool, Message: message + ": bad request", Err: err}
		case apiErr.status == http.StatusUnauthorized, apiErr.status == http.StatusForbidden:
			return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": authentication or permission denied", Err: err}
		case apiErr.status == http.StatusNotFound:
			return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": resource not found", Err: err}
		case apiErr.status == http.StatusRequestTimeout, apiErr.status == http.StatusGatewayTimeout:
			return &tools.ToolError{Category: tools.CategoryTimeout, Tool: tool, Message: message + ": server timeout", Err: err}
		case apiErr.status == http.StatusTooManyRequests || apiErr.status >= 500:
			return &tools.ToolError{Category: tools.CategoryInternal, Tool: tool, Message: message + ": server error", Err: err}
		default:
			return &tools.ToolError{Category: tools.CategoryInternal, Tool: tool, Message: message, Err: err}
		}
	default:
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return &tools.ToolError{Category: tools.CategoryTimeout, Tool: tool, Message: message + ": timeout", Err: err}
		}
		return &tools.ToolError{Category: tools.CategoryInternal, Tool: tool, Message: message, Err: err}
	}
}

// ParseBuildNumber parses a positive integer build number from a numeric value
// or a numeric string.
func ParseBuildNumber(raw any) (int, error) {
	switch v := raw.(type) {
	case int:
		if v > 0 {
			return v, nil
		}
	case int64:
		if v > 0 && v <= int64(^uint(0)>>1) {
			return int(v), nil
		}
	case float64:
		if v > 0 && v == float64(int(v)) && v <= float64(^uint(0)>>1) {
			return int(v), nil
		}
	case json.Number:
		n, err := v.Int64()
		if err == nil && n > 0 && n <= int64(^uint(0)>>1) {
			return int(n), nil
		}
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil && n > 0 {
			return n, nil
		}
	}
	return 0, fmt.Errorf("build_number must be a positive integer")
}
