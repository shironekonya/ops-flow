// Package prometheus implements read-only Prometheus query tools on top of the
// unified tools.Tool interface.
package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/promclient"
	"opsflow/internal/tools"
)

// ToolNames are the tool names exposed by this package.
const (
	Query        = "prometheus.query"
	QueryRange   = "prometheus.query_range"
	MetricsCheck = "prometheus.metrics_check"
)

// runFunc is the implementation of one Prometheus tool.
type runFunc func(ctx context.Context, client *promclient.Client, input map[string]any) (map[string]any, error)

// contextFunc derives the execution context for a tool call. It lets
// multi-sample tools (such as metrics checks) request a deadline larger than
// the default per-query timeout.
type contextFunc func(ctx context.Context, input map[string]any) (context.Context, context.CancelFunc)

// Tool adapts a Prometheus query function to tools.Tool and tools.InputValidator.
type Tool struct {
	name     string
	desc     string
	client   *promclient.Client
	validate func(map[string]any) error
	prepare  contextFunc
	run      runFunc
}

var (
	_ tools.Tool           = (*Tool)(nil)
	_ tools.InputValidator = (*Tool)(nil)
)

func (t *Tool) Name() string        { return t.name }
func (t *Tool) Description() string { return t.desc }

// ValidateInput checks the shared timeout override and tool-specific inputs.
func (t *Tool) ValidateInput(input map[string]any) error {
	if _, _, err := timeoutOverride(input); err != nil {
		return err
	}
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
	var runCtx context.Context
	var cancel context.CancelFunc
	if t.prepare != nil {
		runCtx, cancel = t.prepare(ctx, input)
	} else {
		runCtx, cancel = queryContext(ctx, t.client, input)
	}
	defer cancel()
	output, err := t.run(runCtx, t.client, input)
	if err != nil {
		return nil, t.client.WrapError(t.name, t.name, err)
	}
	return output, nil
}

// RegisterAll registers all Prometheus tools in registry.
func RegisterAll(registry *tools.ToolRegistry, client *promclient.Client) error {
	if registry == nil {
		return fmt.Errorf("register prometheus tools: registry is nil")
	}
	if client == nil {
		return fmt.Errorf("register prometheus tools: client is nil")
	}
	all := []*Tool{
		{name: Query, desc: "Run an instant Prometheus PromQL query", client: client, validate: validateQuery, run: instantQuery},
		{name: QueryRange, desc: "Run a range Prometheus PromQL query", client: client, validate: validateQueryRange, run: rangeQuery},
		{
			name:     MetricsCheck,
			desc:     "Sample availability, HTTP error rate, CPU and memory metrics and judge them against thresholds and an optional pre-release baseline",
			client:   client,
			validate: validateMetricsCheckInput(client),
			prepare:  prepareMetricsCheckContext(client),
			run:      metricsCheck,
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

// queryContext derives a context with an optional per-invocation timeout.
func queryContext(ctx context.Context, client *promclient.Client, input map[string]any) (context.Context, context.CancelFunc) {
	d, ok, err := timeoutOverride(input)
	if err == nil && ok {
		return context.WithTimeout(ctx, d)
	}
	return context.WithTimeout(ctx, client.Timeout())
}

func timeoutOverride(input map[string]any) (time.Duration, bool, error) {
	raw, ok := input["timeout_seconds"]
	if !ok || raw == nil {
		return 0, false, nil
	}
	seconds, valid := toInt(raw)
	if !valid || seconds <= 0 {
		return 0, false, fmt.Errorf("timeout_seconds must be a positive integer")
	}
	return time.Duration(seconds) * time.Second, true, nil
}

// resolvePromQL resolves either a direct PromQL expression or a named template.
func resolvePromQL(input map[string]any) (string, error) {
	_, hasQuery := input["query"]
	_, hasTemplate := input["template"]
	if hasQuery && hasTemplate {
		return "", errors.New("query and template are mutually exclusive")
	}
	if hasTemplate {
		name, err := requiredString(input, "template")
		if err != nil {
			return "", err
		}
		vars, err := stringMap(input, "template_vars")
		if err != nil {
			return "", err
		}
		return Render(name, vars)
	}
	return requiredString(input, "query")
}

func requiredString(input map[string]any, key string) (string, error) {
	raw, ok := input[key]
	if !ok || raw == nil {
		return "", fmt.Errorf("%s is required", key)
	}
	value, ok := raw.(string)
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s must be a non-empty string", key)
	}
	return strings.TrimSpace(value), nil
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

// stringMap converts an optional map[string]any / map[string]string field.
func stringMap(input map[string]any, key string) (map[string]string, error) {
	raw, ok := input[key]
	if !ok || raw == nil {
		return nil, nil
	}
	var entries map[string]any
	switch value := raw.(type) {
	case map[string]string:
		return value, nil
	case model.JSONObject:
		entries = value
	case map[string]any:
		entries = value
	default:
		return nil, fmt.Errorf("%s must be an object", key)
	}
	out := make(map[string]string, len(entries))
	for k, v := range entries {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s.%s must be a string", key, k)
		}
		out[k] = s
	}
	return out, nil
}

// parseTimestamp accepts RFC3339 strings or numeric Unix seconds. A nil or
// empty value returns the zero time, meaning the server default.
func parseTimestamp(raw any) (time.Time, error) {
	if raw == nil {
		return time.Time{}, nil
	}
	switch value := raw.(type) {
	case time.Time:
		return value.UTC(), nil
	case string:
		text := strings.TrimSpace(value)
		if text == "" {
			return time.Time{}, nil
		}
		if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
			return parsed.UTC(), nil
		}
		seconds, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid timestamp %q: use RFC3339 or Unix seconds", text)
		}
		return unixSeconds(seconds)
	case int, int64, float64, json.Number:
		seconds, ok := toFloat(value)
		if !ok {
			return time.Time{}, fmt.Errorf("invalid timestamp %v", raw)
		}
		return unixSeconds(seconds)
	default:
		return time.Time{}, fmt.Errorf("invalid timestamp %v", raw)
	}
}

func unixSeconds(seconds float64) (time.Time, error) {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return time.Time{}, errors.New("timestamp must be finite")
	}
	return time.Unix(0, int64(seconds*1e9)).UTC(), nil
}

func toFloat(raw any) (float64, bool) {
	switch v := raw.(type) {
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func toInt(raw any) (int, bool) {
	switch v := raw.(type) {
	case int:
		return v, true
	case int64:
		return int(v), true
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) {
			return 0, false
		}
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

// resultToMap normalizes a promclient.Result into a snake_case map.
func resultToMap(result *promclient.Result) map[string]any {
	series := make([]map[string]any, 0, len(result.Series))
	for _, s := range result.Series {
		metric := make(map[string]any, len(s.Metric))
		for k, v := range s.Metric {
			metric[k] = v
		}
		points := make([]map[string]any, 0, len(s.Points))
		for _, p := range s.Points {
			points = append(points, map[string]any{
				"timestamp": p.Timestamp,
				"value":     sampleValue(p.Value),
			})
		}
		series = append(series, map[string]any{
			"metric": metric,
			"values": points,
		})
	}
	count := len(result.Series)
	out := map[string]any{
		"result_type": result.ResultType,
		"result":      series,
		"count":       count,
	}
	if len(result.Strings) > 0 {
		stringsOut := make([]map[string]any, 0, len(result.Strings))
		for _, sp := range result.Strings {
			stringsOut = append(stringsOut, map[string]any{
				"timestamp": sp.Timestamp,
				"value":     sp.Value,
			})
		}
		out["strings"] = stringsOut
		count += len(result.Strings)
		out["count"] = count
	}
	if len(result.Warnings) > 0 {
		out["warnings"] = result.Warnings
	}
	return out
}

// sampleValue keeps non-finite Prometheus samples (NaN, +Inf, -Inf) JSON-safe
// by rendering them as strings instead of float64.
func sampleValue(v float64) any {
	if math.IsNaN(v) {
		return "NaN"
	}
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	if math.IsInf(v, -1) {
		return "-Inf"
	}
	return v
}
