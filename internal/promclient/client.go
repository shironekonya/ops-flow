// Package promclient wraps the Prometheus HTTP API for read-only queries.
package promclient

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
	defaultTimeout  = 10 * time.Second
	maxResponseSize = 4 << 20 // 4 MiB
)

// Config configures the Prometheus HTTP API client.
type Config struct {
	URL         string
	Username    string
	Password    string
	BearerToken string
	Timeout     time.Duration
}

func (c Config) withDefaults() Config {
	c.URL = strings.TrimSpace(c.URL)
	c.Username = strings.TrimSpace(c.Username)
	c.BearerToken = strings.TrimSpace(c.BearerToken)
	if c.Timeout <= 0 {
		c.Timeout = defaultTimeout
	}
	return c
}

// Validate checks the configuration without contacting the server.
func (c Config) Validate() error {
	parsed, err := url.Parse(c.URL)
	if err != nil {
		return fmt.Errorf("invalid prometheus url %q: %w", c.URL, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("prometheus url %q must use http or https", c.URL)
	}
	if parsed.Host == "" {
		return fmt.Errorf("prometheus url %q is missing a host", c.URL)
	}
	if c.Username != "" && c.BearerToken != "" {
		return errors.New("prometheus username and bearer_token are mutually exclusive")
	}
	return nil
}

// Client queries a Prometheus server over HTTP.
type Client struct {
	baseURL     string
	httpClient  *http.Client
	username    string
	password    string
	bearerToken string
	timeout     time.Duration
}

// New builds a Client from cfg. It validates the URL but does not dial the server.
func New(cfg Config) (*Client, error) {
	cfg = cfg.withDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Client{
		baseURL:     strings.TrimRight(cfg.URL, "/"),
		httpClient:  &http.Client{},
		username:    cfg.Username,
		password:    cfg.Password,
		bearerToken: cfg.BearerToken,
		timeout:     cfg.Timeout,
	}, nil
}

// Timeout returns the configured per-query timeout.
func (c *Client) Timeout() time.Duration { return c.timeout }

// Point is one (timestamp, value) sample of a series.
type Point struct {
	Timestamp float64 `json:"timestamp"`
	Value     float64 `json:"value"`
}

// StringPoint is one sample of a string-typed expression.
type StringPoint struct {
	Timestamp float64 `json:"timestamp"`
	Value     string  `json:"value"`
}

// Series holds a label set and its ordered samples. Vector results have one
// point per series; matrix results have multiple points per series.
type Series struct {
	Metric map[string]string `json:"metric"`
	Points []Point           `json:"points"`
}

// Result is a normalized Prometheus query result.
type Result struct {
	ResultType string        `json:"result_type"`
	Series     []Series      `json:"series"`
	Strings    []StringPoint `json:"strings,omitempty"`
	Warnings   []string      `json:"warnings,omitempty"`
}

// Query executes an instant query at the given time. A zero at means "now".
func (c *Client) Query(ctx context.Context, promql string, at time.Time) (*Result, error) {
	params := url.Values{}
	params.Set("query", promql)
	if !at.IsZero() {
		params.Set("time", strconv.FormatFloat(float64(at.UnixNano())/1e9, 'f', -1, 64))
	}
	return c.do(ctx, "/api/v1/query", params)
}

// QueryRange executes a range query over [start, end] with the given step.
func (c *Client) QueryRange(ctx context.Context, promql string, start, end time.Time, step string) (*Result, error) {
	params := url.Values{}
	params.Set("query", promql)
	params.Set("start", strconv.FormatFloat(float64(start.UnixNano())/1e9, 'f', -1, 64))
	params.Set("end", strconv.FormatFloat(float64(end.UnixNano())/1e9, 'f', -1, 64))
	params.Set("step", step)
	return c.do(ctx, "/api/v1/query_range", params)
}

// apiResponse mirrors Prometheus's standard JSON response envelope.
type apiResponse struct {
	Status    string   `json:"status"`
	Data      *apiData `json:"data"`
	ErrorType string   `json:"errorType"`
	Error     string   `json:"error"`
	Warnings  []string `json:"warnings"`
}

type apiData struct {
	ResultType string          `json:"resultType"`
	Result     json.RawMessage `json:"result"`
	Warnings   []string        `json:"warnings"`
}

type apiSample struct {
	Metric map[string]string   `json:"metric"`
	Value  []json.RawMessage   `json:"value"`
	Values [][]json.RawMessage `json:"values"`
}

type apiError struct {
	status    int
	errorType string
	message   string
}

func (e *apiError) Error() string {
	if e.message != "" {
		return fmt.Sprintf("prometheus api (status %d, %s): %s", e.status, e.errorType, e.message)
	}
	return fmt.Sprintf("prometheus api status %d", e.status)
}

func (c *Client) do(ctx context.Context, endpoint string, params url.Values) (*Result, error) {
	// Apply the configured timeout only when the caller has not set a more
	// specific deadline, so a tool-level timeout_seconds override can win.
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	target := c.baseURL + endpoint
	if encoded := params.Encode(); encoded != "" {
		target += "?" + encoded
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("create prometheus request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	switch {
	case c.bearerToken != "":
		req.Header.Set("Authorization", "Bearer "+c.bearerToken)
	case c.username != "":
		req.SetBasicAuth(c.username, c.password)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("read prometheus response: %w", err)
	}

	var apiResp apiResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &apiError{status: resp.StatusCode, message: strings.TrimSpace(string(body))}
		}
		return nil, fmt.Errorf("decode prometheus response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || apiResp.Status == "error" {
		return nil, &apiError{status: resp.StatusCode, errorType: apiResp.ErrorType, message: apiResp.Error}
	}
	if apiResp.Data == nil {
		return nil, errors.New("prometheus response missing data")
	}
	return normalizeResult(apiResp.Data, apiResp.Warnings)
}

func normalizeResult(data *apiData, warnings []string) (*Result, error) {
	result := &Result{ResultType: data.ResultType, Warnings: append([]string(nil), warnings...)}
	result.Warnings = append(result.Warnings, data.Warnings...)

	switch data.ResultType {
	case "vector", "matrix":
		var samples []apiSample
		if err := json.Unmarshal(data.Result, &samples); err != nil {
			return nil, fmt.Errorf("decode %s result: %w", data.ResultType, err)
		}
		result.Series = make([]Series, 0, len(samples))
		for _, sample := range samples {
			series := Series{Metric: sample.Metric}
			if data.ResultType == "vector" {
				point, err := parsePoint(sample.Value)
				if err != nil {
					return nil, err
				}
				series.Points = []Point{point}
			} else {
				series.Points = make([]Point, 0, len(sample.Values))
				for _, raw := range sample.Values {
					point, err := parsePoint(raw)
					if err != nil {
						return nil, err
					}
					series.Points = append(series.Points, point)
				}
			}
			result.Series = append(result.Series, series)
		}
	case "scalar":
		var raw []json.RawMessage
		if err := json.Unmarshal(data.Result, &raw); err != nil {
			return nil, fmt.Errorf("decode scalar result: %w", err)
		}
		point, err := parsePoint(raw)
		if err != nil {
			return nil, err
		}
		result.Series = []Series{{Metric: map[string]string{}, Points: []Point{point}}}
	case "string":
		var raw []json.RawMessage
		if err := json.Unmarshal(data.Result, &raw); err != nil {
			return nil, fmt.Errorf("decode string result: %w", err)
		}
		point, err := parseStringPoint(raw)
		if err != nil {
			return nil, err
		}
		result.Strings = []StringPoint{point}
	default:
		return nil, fmt.Errorf("unsupported prometheus result type %q", data.ResultType)
	}
	return result, nil
}

func parsePoint(raw []json.RawMessage) (Point, error) {
	if len(raw) != 2 {
		return Point{}, fmt.Errorf("expected [timestamp, value] pair, got %d elements", len(raw))
	}
	var timestamp float64
	if err := json.Unmarshal(raw[0], &timestamp); err != nil {
		return Point{}, fmt.Errorf("parse sample timestamp: %w", err)
	}
	var valueText string
	if err := json.Unmarshal(raw[1], &valueText); err != nil {
		var numeric float64
		if numErr := json.Unmarshal(raw[1], &numeric); numErr != nil {
			return Point{}, fmt.Errorf("parse sample value: %w", err)
		}
		valueText = strconv.FormatFloat(numeric, 'f', -1, 64)
	}
	value, err := strconv.ParseFloat(valueText, 64)
	if err != nil {
		return Point{}, fmt.Errorf("parse sample value %q: %w", valueText, err)
	}
	return Point{Timestamp: timestamp, Value: value}, nil
}

func parseStringPoint(raw []json.RawMessage) (StringPoint, error) {
	if len(raw) != 2 {
		return StringPoint{}, fmt.Errorf("expected [timestamp, string] pair, got %d elements", len(raw))
	}
	var timestamp float64
	if err := json.Unmarshal(raw[0], &timestamp); err != nil {
		return StringPoint{}, fmt.Errorf("parse sample timestamp: %w", err)
	}
	var value string
	if err := json.Unmarshal(raw[1], &value); err != nil {
		return StringPoint{}, fmt.Errorf("parse string sample value: %w", err)
	}
	return StringPoint{Timestamp: timestamp, Value: value}, nil
}

// WrapError maps a Prometheus API error to a categorized *tools.ToolError.
// Bad data and permission failures are business errors (not retried); timeouts
// and server errors are transient system failures (retried by the executor).
func (c *Client) WrapError(tool, resource string, err error) error {
	if err == nil {
		return nil
	}
	var toolErr *tools.ToolError
	if errors.As(err, &toolErr) {
		return toolErr
	}
	message := "prometheus query failed"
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
			return &tools.ToolError{Category: tools.CategoryInvalidInput, Tool: tool, Message: message + ": bad data", Err: err}
		case apiErr.status == http.StatusUnauthorized, apiErr.status == http.StatusForbidden:
			return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": permission denied", Err: err}
		case apiErr.status == http.StatusNotFound:
			return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": endpoint not found", Err: err}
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
