package executor

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"ops-platform/internal/promclient"
	"ops-platform/internal/task"
)

// PrometheusClient is the subset of promclient used by the prometheus_verify handler.
type PrometheusClient interface {
	InstantQuery(ctx context.Context, query string) (*promclient.QueryResult, error)
}

// PrometheusVerify evaluates a PromQL expression and checks every sample against
// an expected threshold.
type PrometheusVerify struct {
	Client  PrometheusClient
	Timeout time.Duration
}

// Type implements Handler.
func (h PrometheusVerify) Type() string { return "prometheus_verify" }

// Execute implements Handler.
//
// 参数：query（缺省取 command）、operator（默认 >=）、threshold（默认 1）、timeout。
func (h PrometheusVerify) Execute(ctx context.Context, t *task.Task) Outcome {
	params := withDefaults(t)
	query := paramOr(params, "query", t.Command)
	if query == "" {
		return failure(nil, "query is required, set params.query or command")
	}

	operator := strings.TrimSpace(params["operator"])
	if operator == "" {
		operator = ">="
	}
	if !supportedOperator(operator) {
		return failure(nil, "unsupported operator %q, use one of >= > <= < == !=", operator)
	}

	thresholdRaw := strings.TrimSpace(params["threshold"])
	if thresholdRaw == "" {
		thresholdRaw = "1"
	}
	threshold, err := strconv.ParseFloat(thresholdRaw, 64)
	if err != nil {
		return failure(nil, "params.threshold must be a number, got %q", thresholdRaw)
	}

	timeout, err := paramDuration(params, "timeout", h.Timeout)
	if err != nil {
		return failure(nil, "%v", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := h.Client.InstantQuery(runCtx, query)
	if err != nil {
		return failure(nil, "query %s: %v", query, err)
	}

	lines := []string{fmt.Sprintf("query=%s operator=%s threshold=%v samples=%d", query, operator, threshold, len(res.Samples))}
	if len(res.Samples) == 0 {
		return failure(lines, "query returned no samples")
	}

	var violated []string
	for _, sample := range res.Samples {
		pass := compare(sample.Value, operator, threshold)
		lines = append(lines, fmt.Sprintf("sample%s value=%v pass=%t", formatSampleLabels(sample.Labels), sample.Value, pass))
		if !pass {
			violated = append(violated, fmt.Sprintf("%s=%v", formatSampleLabels(sample.Labels), sample.Value))
		}
	}

	out := Outcome{
		ExitCode: 0,
		Log:      logLines(lines),
		Data: map[string]string{
			"samples":  strconv.Itoa(len(res.Samples)),
			"violated": strconv.Itoa(len(violated)),
		},
	}
	if len(violated) > 0 {
		out.ExitCode = 1
		out.Error = fmt.Sprintf("%d of %d samples violated %s %v: %s",
			len(violated), len(res.Samples), operator, threshold, strings.Join(violated, ", "))
	}
	return out
}

func supportedOperator(op string) bool {
	switch op {
	case ">=", ">", "<=", "<", "==", "!=":
		return true
	}
	return false
}

func compare(value float64, operator string, threshold float64) bool {
	switch operator {
	case ">=":
		return value >= threshold
	case ">":
		return value > threshold
	case "<=":
		return value <= threshold
	case "<":
		return value < threshold
	case "==":
		return value == threshold
	case "!=":
		return value != threshold
	}
	return false
}

func formatSampleLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s=%q", k, labels[k])
	}
	b.WriteString("}")
	return b.String()
}
