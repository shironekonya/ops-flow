// Package release extracts Jenkins publish events and triggers OpsFlow
// workflows with idempotency guarantees.
package release

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"opsflow/internal/model"
)

// webhookPayload mirrors the common fields of Jenkins webhook plugins
// (GitHub Integration Plugin, Generic Webhook Trigger, job-level webhooks).
type webhookPayload struct {
	Name        string `json:"name"`
	FullName    string `json:"full_name"`
	Job         string `json:"job"`
	JobName     string `json:"job_name"`
	BuildURL    string `json:"build_url"`
	URL         string `json:"url"`
	Application string `json:"application"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Env         string `json:"env"`
	Parameters  []struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	} `json:"parameters"`
	Build struct {
		Number     int    `json:"number"`
		Status     string `json:"status"`
		Result     string `json:"result"`
		Phase      string `json:"phase"`
		URL        string `json:"url"`
		Parameters []struct {
			Name  string `json:"name"`
			Value any    `json:"value"`
		} `json:"parameters"`
	} `json:"build"`
}

// ParseEvent decodes a Jenkins webhook payload into a ReleaseEvent.
// It is a pure function so extraction rules can be tested without HTTP.
func ParseEvent(body []byte) (*model.ReleaseEvent, error) {
	var payload webhookPayload
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode webhook payload: %w", err)
	}
	job := firstNonEmpty(payload.Name, payload.Job, payload.JobName, payload.FullName)
	if job == "" {
		return nil, errors.New("webhook payload requires a job name")
	}
	if payload.Build.Number <= 0 {
		return nil, errors.New("webhook payload requires a positive build.number")
	}

	params := make(map[string]string)
	for _, list := range [][]struct {
		Name  string `json:"name"`
		Value any    `json:"value"`
	}{payload.Parameters, payload.Build.Parameters} {
		for _, p := range list {
			if p.Name != "" {
				params[strings.ToUpper(strings.TrimSpace(p.Name))] = valueString(p.Value)
			}
		}
	}

	application := firstNonEmpty(
		payload.Application,
		payload.App,
		params["APPLICATION"],
		params["APP_NAME"],
		params["APP"],
		jobSegment(job),
	)
	environment := firstNonEmpty(
		payload.Environment,
		payload.Env,
		params["ENVIRONMENT"],
		params["ENV"],
		params["TARGET_ENV"],
		inferEnvironment(job),
	)
	status := firstNonEmpty(payload.Build.Status, payload.Build.Result, payload.Build.Phase)
	buildURL := firstNonEmpty(payload.Build.URL, payload.BuildURL, payload.URL)

	return &model.ReleaseEvent{
		DedupKey:    model.ReleaseDedupKey(job, payload.Build.Number),
		JobName:     job,
		BuildNumber: payload.Build.Number,
		Application: application,
		Environment: environment,
		Status:      status,
		BuildURL:    buildURL,
	}, nil
}

// IsSuccessful reports whether a build status denotes a successful publish.
// Unknown or empty statuses are not treated as successful.
func IsSuccessful(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "SUCCESS")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func valueString(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

// jobSegment returns the last path segment of a folder-qualified job name.
func jobSegment(job string) string {
	segments := strings.Split(strings.Trim(job, "/"), "/")
	return strings.TrimSpace(segments[len(segments)-1])
}

// inferEnvironment recognizes common environment keywords in a job name.
func inferEnvironment(job string) string {
	lower := strings.ToLower(job)
	for _, candidate := range []string{"production", "prod", "staging", "stage", "pre", "dev", "test"} {
		if strings.Contains(lower, candidate) {
			return candidate
		}
	}
	return ""
}
