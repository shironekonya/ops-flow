package jenkins

import (
	"context"
	"encoding/json"
	"fmt"
	"math"

	"opsflow/internal/jenkinsclient"
)

func validateBuildLog(input map[string]any) error {
	if _, err := requiredJob(input); err != nil {
		return err
	}
	if _, err := resolveBuildNumber(input); err != nil {
		return err
	}
	if _, err := maxLogBytes(input); err != nil {
		return err
	}
	return nil
}

func maxLogBytes(input map[string]any) (int, error) {
	raw, ok := input["max_bytes"]
	if !ok || raw == nil {
		return 0, nil
	}
	var n int
	switch v := raw.(type) {
	case int:
		n = v
	case int64:
		if v > int64(^uint(0)>>1) {
			return 0, fmt.Errorf("max_bytes out of range")
		}
		n = int(v)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v > float64(^uint(0)>>1) {
			return 0, fmt.Errorf("max_bytes must be a positive integer")
		}
		n = int(v)
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, fmt.Errorf("max_bytes must be a positive integer")
		}
		n = int(parsed)
	default:
		return 0, fmt.Errorf("max_bytes must be a positive integer")
	}
	if n <= 0 {
		return 0, fmt.Errorf("max_bytes must be a positive integer")
	}
	return n, nil
}

func buildLog(ctx context.Context, client *jenkinsclient.Client, input map[string]any) (map[string]any, error) {
	job, err := requiredJob(input)
	if err != nil {
		return nil, invalidInput(BuildLog, err.Error())
	}
	number, err := resolveBuildNumber(input)
	if err != nil {
		return nil, invalidInput(BuildLog, err.Error())
	}
	limit, err := maxLogBytes(input)
	if err != nil {
		return nil, invalidInput(BuildLog, err.Error())
	}
	if limit == 0 {
		limit = client.MaxLogBytes()
	}
	if limit > 1<<20 {
		limit = 1 << 20
	}

	if number == 0 {
		number, err = latestBuildNumber(ctx, client, job)
		if err != nil {
			return nil, err
		}
	}
	log, err := client.ConsoleTextWithLimit(ctx, job, number, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"job":            job,
		"build_number":   number,
		"log":            log.Text,
		"truncated":      log.Truncated,
		"total_bytes":    log.TotalBytes,
		"returned_bytes": len(log.Text),
	}, nil
}
