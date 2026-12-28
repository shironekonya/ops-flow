package prometheus

import (
	"context"
	"time"

	"opsflow/internal/promclient"
)

func validateQuery(input map[string]any) error {
	if _, err := resolvePromQL(input); err != nil {
		return err
	}
	if _, err := parseTimestamp(input["time"]); err != nil {
		return err
	}
	return nil
}

func instantQuery(ctx context.Context, client *promclient.Client, input map[string]any) (map[string]any, error) {
	promql, err := resolvePromQL(input)
	if err != nil {
		return nil, invalidInput(Query, err.Error())
	}
	at, err := parseTimestamp(input["time"])
	if err != nil {
		return nil, invalidInput(Query, err.Error())
	}
	result, err := client.Query(ctx, promql, at)
	if err != nil {
		return nil, err
	}
	out := resultToMap(result)
	out["query"] = promql
	if at.IsZero() {
		out["timestamp"] = time.Now().UTC().Unix()
	} else {
		out["timestamp"] = at.Unix()
	}
	return out, nil
}
