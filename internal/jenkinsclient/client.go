// Package jenkinsclient is a minimal Jenkins remote API client covering what the
// platform needs: trigger a build, follow its queue item, read the build result.
package jenkinsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxResponseBytes caps one API response.
const maxResponseBytes = 1 << 20

// Config describes how to reach Jenkins.
type Config struct {
	BaseURL    string
	User       string
	APIToken   string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// Client talks to the Jenkins remote API.
type Client struct {
	baseURL string
	user    string
	token   string
	http    *http.Client
}

// New validates the configuration and returns a client.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, errors.New("jenkins base URL is empty")
	}
	u, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil {
		return nil, fmt.Errorf("parse jenkins base URL: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("jenkins base URL %q must include scheme and host", cfg.BaseURL)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{
			Timeout: cfg.Timeout,
			// Jenkins 用 302 指向 queue item，需要拿到 Location 而不是跟随跳转。
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Client{
		baseURL: strings.TrimRight(u.String(), "/"),
		user:    cfg.User,
		token:   cfg.APIToken,
		http:    cfg.HTTPClient,
	}, nil
}

// TriggerBuild queues a build and returns the queue item URL reported by Jenkins.
// Parameterised jobs are always triggered through buildWithParameters, because
// Jenkins answers /build with HTTP 400 "Nothing is submitted" for them.
func (c *Client) TriggerBuild(ctx context.Context, job string, params map[string]string) (string, error) {
	if strings.TrimSpace(job) == "" {
		return "", errors.New("job name is empty")
	}

	parameterised := len(params) > 0
	if !parameterised {
		meta, err := c.GetJob(ctx, job)
		if err != nil {
			return "", err
		}
		parameterised = len(meta.Parameters) > 0
	}

	endpoint := c.baseURL + c.jobPath(job)
	if parameterised {
		form := url.Values{}
		for k, v := range params {
			form.Set(k, v)
		}
		endpoint += "/buildWithParameters"
		if encoded := form.Encode(); encoded != "" {
			endpoint += "?" + encoded
		}
	} else {
		endpoint += "/build"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("build trigger request: %w", err)
	}
	c.auth(req)
	if crumb, field := c.crumb(ctx); crumb != "" {
		req.Header.Set(field, crumb)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("call jenkins: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("jenkins rejected the build with HTTP %d: %s", resp.StatusCode, snippet(body))
	}

	location := resp.Header.Get("Location")
	if location == "" {
		return "", errors.New("jenkins returned no queue location, check the job name and permissions")
	}
	return location, nil
}

// JobParameter is one parameter definition of a job.
type JobParameter struct {
	Name         string
	Type         string
	Description  string
	DefaultValue string
}

// Job is the metadata the client needs before triggering a build.
type Job struct {
	Name       string
	URL        string
	Buildable  bool
	Parameters []JobParameter
}

// GetJob reads job metadata, including parameter definitions.
func (c *Client) GetJob(ctx context.Context, job string) (*Job, error) {
	tree := url.QueryEscape("name,url,buildable,property[parameterDefinitions[name,type,description,defaultParameterValue[value]]]")
	endpoint := fmt.Sprintf("%s%s/api/json?tree=%s", c.baseURL, c.jobPath(job), tree)

	var raw struct {
		Name      string `json:"name"`
		URL       string `json:"url"`
		Buildable bool   `json:"buildable"`
		Property  []struct {
			ParameterDefinitions []struct {
				Name                  string `json:"name"`
				Type                  string `json:"type"`
				Description           string `json:"description"`
				DefaultParameterValue *struct {
					Value any `json:"value"`
				} `json:"defaultParameterValue"`
			} `json:"parameterDefinitions"`
		} `json:"property"`
	}
	if err := c.getJSON(ctx, endpoint, &raw); err != nil {
		return nil, err
	}

	out := &Job{Name: raw.Name, URL: raw.URL, Buildable: raw.Buildable}
	for _, prop := range raw.Property {
		for _, def := range prop.ParameterDefinitions {
			param := JobParameter{Name: def.Name, Type: def.Type, Description: def.Description}
			if def.DefaultParameterValue != nil {
				param.DefaultValue = fmt.Sprint(def.DefaultParameterValue.Value)
			}
			out.Parameters = append(out.Parameters, param)
		}
	}
	return out, nil
}

// QueueItem is the state of a queued build.
type QueueItem struct {
	ID          int
	Cancelled   bool
	Why         string
	BuildNumber int
	BuildURL    string
}

// GetQueueItem reads the state of one queue item.
func (c *Client) GetQueueItem(ctx context.Context, queueURL string) (*QueueItem, error) {
	endpoint, err := c.resolve(queueURL)
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID         int    `json:"id"`
		Cancelled  bool   `json:"cancelled"`
		Why        string `json:"why"`
		Executable *struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		} `json:"executable"`
	}
	if err := c.getJSON(ctx, endpoint, &raw); err != nil {
		return nil, err
	}

	item := &QueueItem{ID: raw.ID, Cancelled: raw.Cancelled, Why: raw.Why}
	if raw.Executable != nil {
		item.BuildNumber = raw.Executable.Number
		item.BuildURL = raw.Executable.URL
	}
	return item, nil
}

// Build is one Jenkins build.
type Build struct {
	Number          int    `json:"number"`
	Building        bool   `json:"building"`
	Result          string `json:"result"`
	DurationMS      int64  `json:"duration"`
	URL             string `json:"url"`
	FullDisplayName string `json:"fullDisplayName"`
}

// GetBuild reads the current state of a build.
func (c *Client) GetBuild(ctx context.Context, job string, number int) (*Build, error) {
	if number <= 0 {
		return nil, fmt.Errorf("build number must be positive, got %d", number)
	}
	endpoint := fmt.Sprintf("%s%s/%d/api/json", c.baseURL, c.jobPath(job), number)
	var b Build
	if err := c.getJSON(ctx, endpoint, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// WaitForBuild polls the queue item until Jenkins assigns a build number.
func (c *Client) WaitForBuild(ctx context.Context, queueURL string, poll time.Duration) (*QueueItem, error) {
	if poll <= 0 {
		poll = 2 * time.Second
	}
	for {
		item, err := c.GetQueueItem(ctx, queueURL)
		if err != nil {
			return nil, err
		}
		if item.Cancelled {
			return nil, fmt.Errorf("build was cancelled while queued: %s", item.Why)
		}
		if item.BuildNumber > 0 {
			return item, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for build to start: %w", ctx.Err())
		case <-time.After(poll):
		}
	}
}

// WaitFinish polls a build until it stops building.
func (c *Client) WaitFinish(ctx context.Context, job string, number int, poll time.Duration) (*Build, error) {
	if poll <= 0 {
		poll = 2 * time.Second
	}
	for {
		b, err := c.GetBuild(ctx, job, number)
		if err != nil {
			return nil, err
		}
		if !b.Building {
			return b, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for build #%d to finish: %w", number, ctx.Err())
		case <-time.After(poll):
		}
	}
}

// TriggerAndWait triggers a build and follows it to its final result.
func (c *Client) TriggerAndWait(ctx context.Context, job string, params map[string]string, poll time.Duration) (*Build, error) {
	queueURL, err := c.TriggerBuild(ctx, job, params)
	if err != nil {
		return nil, err
	}
	item, err := c.WaitForBuild(ctx, queueURL, poll)
	if err != nil {
		return nil, err
	}
	return c.WaitFinish(ctx, job, item.BuildNumber, poll)
}

func (c *Client) jobPath(job string) string {
	segments := strings.Split(strings.Trim(strings.TrimSpace(job), "/"), "/")
	for i, segment := range segments {
		segments[i] = "job/" + url.PathEscape(segment)
	}
	return "/" + strings.Join(segments, "/")
}

// resolve turns a queue item URL (absolute or relative to Jenkins) into an api/json URL.
func (c *Client) resolve(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("queue URL is empty")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse queue URL %q: %w", rawURL, err)
	}
	base := strings.TrimRight(rawURL, "/")
	if !u.IsAbs() {
		base = c.baseURL + "/" + strings.TrimLeft(rawURL, "/")
		base = strings.TrimRight(base, "/")
	}
	return base + "/api/json", nil
}

func (c *Client) getJSON(ctx context.Context, endpoint string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("build jenkins request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	c.auth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("call jenkins: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read jenkins response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jenkins returned HTTP %d for %s: %s", resp.StatusCode, endpoint, snippet(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode jenkins response from %s: %w", endpoint, err)
	}
	return nil
}

func (c *Client) auth(req *http.Request) {
	if c.user != "" {
		req.SetBasicAuth(c.user, c.token)
	}
}

// crumb fetches the CSRF crumb when the instance requires one; failures are not fatal.
func (c *Client) crumb(ctx context.Context) (value, field string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/crumbIssuer/api/json", nil)
	if err != nil {
		return "", ""
	}
	c.auth(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}

	var payload struct {
		Crumb             string `json:"crumb"`
		CrumbRequestField string `json:"crumbRequestField"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&payload); err != nil {
		return "", ""
	}
	if payload.CrumbRequestField == "" {
		payload.CrumbRequestField = "Jenkins-Crumb"
	}
	return payload.Crumb, payload.CrumbRequestField
}

func snippet(body []byte) string {
	const limit = 300
	s := strings.TrimSpace(string(body))
	if len(s) > limit {
		return s[:limit] + "..."
	}
	return s
}
