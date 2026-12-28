// Package jenkins implements read-only Jenkins Job and Build tools on top of
// the unified tools.Tool interface.
package jenkins

import (
	"context"
	"fmt"
	"strings"

	"opsflow/internal/jenkinsclient"
	"opsflow/internal/tools"
)

// ToolNames are the tool names exposed by this package.
const (
	JobStatus   = "jenkins.job_status"
	BuildStatus = "jenkins.build_status"
	BuildLog    = "jenkins.build_log"
)

// runFunc is the implementation of one Jenkins tool.
type runFunc func(ctx context.Context, client *jenkinsclient.Client, input map[string]any) (map[string]any, error)

// Tool adapts a Jenkins query function to tools.Tool and tools.InputValidator.
type Tool struct {
	name     string
	desc     string
	client   *jenkinsclient.Client
	validate func(map[string]any) error
	run      runFunc
}

var (
	_ tools.Tool           = (*Tool)(nil)
	_ tools.InputValidator = (*Tool)(nil)
)

func (t *Tool) Name() string        { return t.name }
func (t *Tool) Description() string { return t.desc }

// ValidateInput checks tool-specific inputs.
func (t *Tool) ValidateInput(input map[string]any) error {
	if t.validate != nil {
		return t.validate(input)
	}
	return nil
}

// Execute runs the tool with a timeout-bounded context and maps API errors to
// categorized ToolErrors.
func (t *Tool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	if err := t.ValidateInput(input); err != nil {
		return nil, invalidInput(t.name, err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, t.client.Timeout())
	defer cancel()
	output, err := t.run(ctx, t.client, input)
	if err != nil {
		return nil, t.client.WrapError(t.name, t.name, err)
	}
	return output, nil
}

// RegisterAll registers all Jenkins tools in registry.
func RegisterAll(registry *tools.ToolRegistry, client *jenkinsclient.Client) error {
	if registry == nil {
		return fmt.Errorf("register jenkins tools: registry is nil")
	}
	if client == nil {
		return fmt.Errorf("register jenkins tools: client is nil")
	}
	all := []*Tool{
		{name: JobStatus, desc: "Get Jenkins Job status and recent build summary", client: client, validate: validateJobStatus, run: jobStatus},
		{name: BuildStatus, desc: "Get Jenkins Build status and result", client: client, validate: validateBuildStatus, run: buildStatus},
		{name: BuildLog, desc: "Get a bounded tail of a Jenkins Build console log", client: client, validate: validateBuildLog, run: buildLog},
	}
	for _, tool := range all {
		if err := registry.Register(tool); err != nil {
			return err
		}
	}
	return nil
}

func invalidInput(tool, message string) error {
	return &tools.ToolError{
		Category: tools.CategoryInvalidInput,
		Tool:     tool,
		Message:  message,
	}
}

func requiredJob(input map[string]any) (string, error) {
	raw, ok := input["job"]
	if !ok || raw == nil {
		return "", fmt.Errorf("job is required")
	}
	name, ok := raw.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("job must be a non-empty string")
	}
	return strings.TrimSpace(name), nil
}

// resolveBuildNumber returns the explicit build_number, or 0 when omitted so
// the caller can resolve the job's latest build number.
func resolveBuildNumber(input map[string]any) (int, error) {
	raw, ok := input["build_number"]
	if !ok || raw == nil {
		return 0, nil
	}
	return jenkinsclient.ParseBuildNumber(raw)
}

// latestBuildNumber fetches a job and returns its lastBuildNumber.
func latestBuildNumber(ctx context.Context, client *jenkinsclient.Client, job string) (int, error) {
	info, err := client.Job(ctx, job)
	if err != nil {
		return 0, err
	}
	if info.LastBuildNumber <= 0 {
		return 0, fmt.Errorf("job %q has no builds", job)
	}
	return info.LastBuildNumber, nil
}

func jobToMap(job *jenkinsclient.Job) map[string]any {
	builds := make([]map[string]any, 0, len(job.Builds))
	for _, b := range job.Builds {
		builds = append(builds, map[string]any{"number": b.Number, "url": b.URL})
	}
	return map[string]any{
		"name":                         job.Name,
		"full_name":                    job.FullName,
		"url":                          job.URL,
		"color":                        job.Color,
		"buildable":                    job.Buildable,
		"in_queue":                     job.InQueue,
		"last_build_number":            job.LastBuildNumber,
		"last_completed_build_number":  job.LastCompletedBuildNumber,
		"last_successful_build_number": job.LastSuccessfulBuildNumber,
		"last_failed_build_number":     job.LastFailedBuildNumber,
		"builds":                       builds,
	}
}

func buildToMap(build *jenkinsclient.Build) map[string]any {
	params := map[string]any{}
	for _, action := range build.Actions {
		for _, p := range action.Parameters {
			params[p.Name] = p.Value
		}
	}
	return map[string]any{
		"number":       build.Number,
		"display_name": build.DisplayName,
		"result":       build.Result,
		"building":     build.Building,
		"duration_ms":  build.Duration,
		"timestamp":    build.Timestamp,
		"url":          build.URL,
		"parameters":   params,
	}
}
