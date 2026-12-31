// Package promclient is a minimal Prometheus HTTP API client.
package promclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxResponseBytes caps one API response.
const maxResponseBytes = 4 << 20

// Config describes how to reach Prometheus.
type Config struct {
	BaseURL     string
	Timeout     time.Duration
	Username    string
	Password    string
	BearerToken string
	HTTPClient  *http.Client
}

// Client queries the Prometheus HTTP API.
type Client struct {
	baseURL string
	http    *http.Client
	config  Config
}

// New validates the configuration and returns a client.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, errors.New("prometheus base URL is empty")
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil {
		return nil, fmt.Errorf("parse prometheus base URL: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("prometheus base URL %q must include scheme and host", cfg.BaseURL)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: cfg.Timeout}
	}
	return &Client{baseURL: strings.TrimRight(u.String(), "/"), http: cfg.HTTPClient, config: cfg}, nil
}

// Sample is one metric value with its label set.
type Sample struct {
	Labels    map[string]string `json:"labels"`
	Value     float64           `json:"value"`
	Timestamp time.Time         `json:"timestamp"`
}

// QueryResult is a normalised instant query result.
type QueryResult struct {
	Type    string   `json:"type"` // vector | matrix | scalar
	Samples []Sample `json:"samples"`
}

// InstantQuery evaluates a PromQL expression now via /api/v1/query.
func (c *Client) InstantQuery(ctx context.Context, query string) (*QueryResult, error) {
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("promql query is empty")
	}

	form := url.Values{}
	form.Set("query", query)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/api/v1/query", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("build prometheus request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	switch {
	case c.config.BearerToken != "":
		req.Header.Set("Authorization", "Bearer "+c.config.BearerToken)
	case c.config.Username != "":
		req.SetBasicAuth(c.config.Username, c.config.Password)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call prometheus: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read prometheus response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("prometheus returned HTTP %d: %s", resp.StatusCode, snippet(body))
	}

	var payload apiResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode prometheus response: %w", err)
	}
	if payload.Status != "success" {
		return nil, fmt.Errorf("prometheus query failed (%s): %s", payload.ErrorType, payload.Error)
	}
	return parseResult(payload.Data)
}

type apiResponse struct {
	Status    string     `json:"status"`
	Data      resultData `json:"data"`
	ErrorType string     `json:"errorType"`
	Error     string     `json:"error"`
}

type resultData struct {
	ResultType string          `json:"resultType"`
	Result     json.RawMessage `json:"result"`
}

type rawVector []struct {
	Metric map[string]string `json:"metric"`
	Value  rawPoint          `json:"value"`
	Values []rawPoint        `json:"values"`
}

// rawPoint is [unix seconds, "value"].
type rawPoint [2]json.RawMessage

func parseResult(data resultData) (*QueryResult, error) {
	out := &QueryResult{Type: data.ResultType}

	switch data.ResultType {
	case "vector", "matrix":
		var vec rawVector
		if err := json.Unmarshal(data.Result, &vec); err != nil {
			return nil, fmt.Errorf("decode %s result: %w", data.ResultType, err)
		}
		for _, series := range vec {
			points := series.Values
			if len(points) == 0 {
				points = []rawPoint{series.Value}
			}
			for _, p := range points {
				sample, err := parsePoint(p, series.Metric)
				if err != nil {
					return nil, err
				}
				out.Samples = append(out.Samples, sample)
			}
		}
	case "scalar":
		var point rawPoint
		if err := json.Unmarshal(data.Result, &point); err != nil {
			return nil, fmt.Errorf("decode scalar result: %w", err)
		}
		sample, err := parsePoint(point, nil)
		if err != nil {
			return nil, err
		}
		out.Samples = append(out.Samples, sample)
	case "string":
		return nil, errors.New("string results are not supported, query a numeric metric")
	default:
		return nil, fmt.Errorf("unsupported prometheus result type %q", data.ResultType)
	}
	return out, nil
}

func parsePoint(p rawPoint, labels map[string]string) (Sample, error) {
	var seconds float64
	if err := json.Unmarshal(p[0], &seconds); err != nil {
		return Sample{}, fmt.Errorf("decode sample timestamp: %w", err)
	}
	var raw string
	if err := json.Unmarshal(p[1], &raw); err != nil {
		return Sample{}, fmt.Errorf("decode sample value: %w", err)
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return Sample{}, fmt.Errorf("sample value %q is not a number: %w", raw, err)
	}
	if labels == nil {
		labels = map[string]string{}
	}
	return Sample{
		Labels:    labels,
		Value:     value,
		Timestamp: time.Unix(0, int64(seconds*float64(time.Second))).UTC(),
	}, nil
}

func snippet(body []byte) string {
	const limit = 200
	s := strings.TrimSpace(string(body))
	if len(s) > limit {
		return s[:limit] + "..."
	}
	return s
}
