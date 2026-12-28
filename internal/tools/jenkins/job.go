package jenkins

import (
	"context"

	"opsflow/internal/jenkinsclient"
)

func validateJobStatus(input map[string]any) error {
	_, err := requiredJob(input)
	return err
}

func jobStatus(ctx context.Context, client *jenkinsclient.Client, input map[string]any) (map[string]any, error) {
	job, err := requiredJob(input)
	if err != nil {
		return nil, invalidInput(JobStatus, err.Error())
	}
	info, err := client.Job(ctx, job)
	if err != nil {
		return nil, err
	}
	out := jobToMap(info)
	out["job"] = job
	return out, nil
}
