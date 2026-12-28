package prometheus

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"opsflow/internal/promclient"
)

var (
	stepRe       = regexp.MustCompile(`^([0-9]+(ms|s|m|h|d|w|y))+$`)
	stepNumberRe = regexp.MustCompile(`[0-9]+`)
)

func validateQueryRange(input map[string]any) error {
	if _, err := resolvePromQL(input); err != nil {
		return err
	}
	_, _, _, err := rangeParams(input)
	return err
}

func rangeParams(input map[string]any) (time.Time, time.Time, string, error) {
	start, err := parseTimestamp(input["start"])
	if err != nil {
		return time.Time{}, time.Time{}, "", fmt.Errorf("start: %w", err)
	}
	if start.IsZero() {
		return time.Time{}, time.Time{}, "", fmt.Errorf("start is required")
	}
	end, err := parseTimestamp(input["end"])
	if err != nil {
		return time.Time{}, time.Time{}, "", fmt.Errorf("end: %w", err)
	}
	if end.IsZero() {
		return time.Time{}, time.Time{}, "", fmt.Errorf("end is required")
	}
	if !end.After(start) {
		return time.Time{}, time.Time{}, "", fmt.Errorf("end must be after start")
	}
	step, err := requiredString(input, "step")
	if err != nil {
		return time.Time{}, time.Time{}, "", err
	}
	if !stepRe.MatchString(step) {
		return time.Time{}, time.Time{}, "", fmt.Errorf("invalid step %q: use a Prometheus duration such as 15s or 1m", step)
	}
	hasPositive := false
	for _, number := range stepNumberRe.FindAllString(step, -1) {
		n, _ := strconv.Atoi(number)
		if n > 0 {
			hasPositive = true
			break
		}
	}
	if !hasPositive {
		return time.Time{}, time.Time{}, "", fmt.Errorf("step %q must be greater than zero", step)
	}
	return start, end, step, nil
}

func rangeQuery(ctx context.Context, client *promclient.Client, input map[string]any) (map[string]any, error) {
	promql, err := resolvePromQL(input)
	if err != nil {
		return nil, invalidInput(QueryRange, err.Error())
	}
	start, end, step, err := rangeParams(input)
	if err != nil {
		return nil, invalidInput(QueryRange, err.Error())
	}
	result, err := client.QueryRange(ctx, promql, start, end, step)
	if err != nil {
		return nil, err
	}
	out := resultToMap(result)
	out["query"] = promql
	out["start"] = start.Unix()
	out["end"] = end.Unix()
	out["step"] = step
	return out, nil
}
