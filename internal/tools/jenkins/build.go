package jenkins

import (
	"context"

	"opsflow/internal/jenkinsclient"
)

func validateBuildStatus(input map[string]any) error {
	if _, err := requiredJob(input); err != nil {
		return err
	}
	_, err := resolveBuildNumber(input)
	return err
}

func buildStatus(ctx context.Context, client *jenkinsclient.Client, input map[string]any) (map[string]any, error) {
	job, err := requiredJob(input)
	if err != nil {
		return nil, invalidInput(BuildStatus, err.Error())
	}
	number, err := resolveBuildNumber(input)
	if err != nil {
		return nil, invalidInput(BuildStatus, err.Error())
	}
	if number == 0 {
		number, err = latestBuildNumber(ctx, client, job)
		if err != nil {
			return nil, err
		}
	}
	build, err := client.Build(ctx, job, number)
	if err != nil {
		return nil, err
	}
	out := buildToMap(build)
	out["job"] = job
	return out, nil
}
