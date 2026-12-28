package model_test

import (
	"testing"

	"opsflow/internal/model"
)

func TestReleaseDedupKeyAndInput(t *testing.T) {
	if got := model.ReleaseDedupKey("deploy-app", 42); got != "jenkins:deploy-app:42" {
		t.Errorf("ReleaseDedupKey = %q", got)
	}
	if got := model.ReleaseDedupKey(" folder/deploy-app ", 7); got != "jenkins:folder/deploy-app:7" {
		t.Errorf("ReleaseDedupKey with spaces = %q", got)
	}
	event := model.ReleaseEvent{
		DedupKey:    "jenkins:deploy-app:42",
		JobName:     "deploy-app",
		BuildNumber: 42,
		Application: "app",
		Environment: "prod",
		Status:      "SUCCESS",
		BuildURL:    "http://jenkins/job/deploy-app/42/",
	}
	input := event.Input()
	for key, want := range map[string]any{
		"job_name":     "deploy-app",
		"build_number": 42,
		"application":  "app",
		"environment":  "prod",
		"status":       "SUCCESS",
		"build_url":    "http://jenkins/job/deploy-app/42/",
		"dedup_key":    "jenkins:deploy-app:42",
	} {
		if input[key] != want {
			t.Errorf("input[%q] = %v, want %v", key, input[key], want)
		}
	}
}
