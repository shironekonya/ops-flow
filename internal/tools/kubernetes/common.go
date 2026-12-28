// Package kubernetes implements read-only Kubernetes status tools on top of
// the unified tools.Tool interface.
package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"opsflow/internal/k8sclient"
	"opsflow/internal/tools"
)

// ToolNames are the tool names exposed by this package.
const (
	DeploymentStatus = "kubernetes.deployment_status"
	PodStatus        = "kubernetes.pod_status"
	PodEvents        = "kubernetes.pod_events"
	RolloutStatus    = "kubernetes.rollout_status"
	Diagnose         = "kubernetes.diagnose"
	ReleaseCheck     = "kubernetes.release_check"
)

// runFunc is the implementation of one Kubernetes tool.
type runFunc func(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error)

// validateFunc is an optional per-tool input validator invoked by
// ValidateInput after the shared namespace check.
type validateFunc func(input map[string]any) error

// contextFunc derives the execution context for a tool call. It lets
// long-running tools (such as polling release checks) request a deadline larger
// than the default per-call Kubernetes timeout.
type contextFunc func(ctx context.Context, input map[string]any) (context.Context, context.CancelFunc)

// Tool adapts a Kubernetes query function to tools.Tool and tools.InputValidator.
type Tool struct {
	name     string
	desc     string
	client   *k8sclient.Client
	run      runFunc
	validate validateFunc
	prepare  contextFunc
}

var (
	_ tools.Tool           = (*Tool)(nil)
	_ tools.InputValidator = (*Tool)(nil)
)

func (t *Tool) Name() string        { return t.name }
func (t *Tool) Description() string { return t.desc }

// ValidateInput checks the shared optional namespace field and any tool-specific
// input constraints.
func (t *Tool) ValidateInput(input map[string]any) error {
	if t.validate != nil {
		return t.validate(input)
	}
	if _, err := namespaceOf(t.client, input); err != nil {
		return invalidInput(t.name, err.Error())
	}
	return nil
}

// Execute runs the tool with a timeout-bounded context and maps API errors to
// categorized ToolErrors.
func (t *Tool) Execute(ctx context.Context, input map[string]any) (map[string]any, error) {
	var cancel context.CancelFunc
	if t.prepare != nil {
		ctx, cancel = t.prepare(ctx, input)
	} else {
		ctx, cancel = t.client.Context(ctx)
	}
	defer cancel()
	output, err := t.run(ctx, t.client, input)
	if err != nil {
		return nil, t.client.WrapError(t.name, t.name, err)
	}
	return output, nil
}

// RegisterAll registers all Kubernetes tools in registry.
func RegisterAll(registry *tools.ToolRegistry, client *k8sclient.Client) error {
	if registry == nil {
		return fmt.Errorf("register kubernetes tools: registry is nil")
	}
	if client == nil {
		return fmt.Errorf("register kubernetes tools: client is nil")
	}
	all := []*Tool{
		{name: DeploymentStatus, desc: "Get Deployment status and associated ReplicaSets", client: client, run: deploymentStatus},
		{name: PodStatus, desc: "Get Pod status, readiness and container restart counts", client: client, run: podStatus},
		{name: PodEvents, desc: "Get Kubernetes Events for a Pod or Deployment", client: client, run: podEvents},
		{name: RolloutStatus, desc: "Get Deployment rollout progress and conditions", client: client, run: rolloutStatus},
		{name: Diagnose, desc: "Aggregate Deployment, Pod and Event state and detect faults", client: client, run: diagnose},
		{
			name:     ReleaseCheck,
			desc:     "Wait for a Deployment rollout to become ready and report replica, Pod, restart and rollout checks",
			client:   client,
			run:      releaseCheck,
			validate: validateReleaseCheckInput(client),
			prepare:  prepareReleaseCheckContext(client),
		},
	}
	for _, tool := range all {
		if err := registry.Register(tool); err != nil {
			return err
		}
	}
	return nil
}

// invalidInput builds an input validation ToolError so the registry preserves
// the invalid_input category.
func invalidInput(tool, message string) error {
	return &tools.ToolError{
		Category: tools.CategoryInvalidInput,
		Tool:     tool,
		Message:  message,
	}
}

func namespaceOf(client *k8sclient.Client, input map[string]any) (string, error) {
	raw, ok := input["namespace"]
	if !ok || raw == nil {
		return client.Namespace(), nil
	}
	ns, ok := raw.(string)
	if !ok || strings.TrimSpace(ns) == "" {
		return "", fmt.Errorf("namespace must be a non-empty string")
	}
	return strings.TrimSpace(ns), nil
}

func requiredName(input map[string]any, key string) (string, error) {
	raw, ok := input[key]
	if !ok || raw == nil {
		return "", fmt.Errorf("%s is required", key)
	}
	name, ok := raw.(string)
	if !ok || strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("%s must be a non-empty string", key)
	}
	return strings.TrimSpace(name), nil
}

func optionalString(input map[string]any, key string) (string, error) {
	raw, ok := input[key]
	if !ok || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a string", key)
	}
	return strings.TrimSpace(value), nil
}

// toFloat converts numeric values decoded from JSON (float64) or supplied by
// Go callers (int / int64 / json.Number) to a float64.
func toFloat(raw any) (float64, bool) {
	switch v := raw.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// toInt converts numeric values decoded from JSON (float64) or supplied by Go
// callers (int / int64 / json.Number) to an int.
func toInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}
