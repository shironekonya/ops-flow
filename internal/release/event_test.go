package release_test

import (
	"testing"

	"opsflow/internal/model"
	"opsflow/internal/release"
)

func TestParseEventExplicitFields(t *testing.T) {
	body := []byte(`{
		"name": "deploy-app",
		"application": "orders",
		"environment": "prod",
		"build": {"number": 42, "status": "SUCCESS", "url": "http://jenkins/job/deploy-app/42/"}
	}`)
	event, err := release.ParseEvent(body)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	want := map[string]any{
		"dedup_key":    "jenkins:deploy-app:42",
		"job_name":     "deploy-app",
		"build_number": 42,
		"application":  "orders",
		"environment":  "prod",
		"status":       "SUCCESS",
		"build_url":    "http://jenkins/job/deploy-app/42/",
	}
	checkEvent(t, event, want)
	if !release.IsSuccessful(event.Status) {
		t.Error("IsSuccessful(SUCCESS) = false")
	}
}

func TestParseEventParametersAndInference(t *testing.T) {
	body := []byte(`{
		"full_name": "folder/deploy-staging-payment",
		"build_url": "http://jenkins/job/folder/deploy-staging-payment/7/",
		"build": {
			"number": 7,
			"result": "SUCCESS",
			"parameters": [
				{"name": "APP_NAME", "value": "payment"},
				{"name": "ENV", "value": "staging"}
			]
		}
	}`)
	event, err := release.ParseEvent(body)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	checkEvent(t, event, map[string]any{
		"dedup_key":    "jenkins:folder/deploy-staging-payment:7",
		"job_name":     "folder/deploy-staging-payment",
		"build_number": 7,
		"application":  "payment",
		"environment":  "staging",
		"status":       "SUCCESS",
		"build_url":    "http://jenkins/job/folder/deploy-staging-payment/7/",
	})
}

func TestParseEventInferenceFromJobName(t *testing.T) {
	body := []byte(`{"name": "app-prod-deploy", "build": {"number": 3, "phase": "SUCCESS"}}`)
	event, err := release.ParseEvent(body)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if event.Application != "app-prod-deploy" || event.Environment != "prod" {
		t.Errorf("application/environment = %q / %q, want app-prod-deploy / prod", event.Application, event.Environment)
	}
}

func TestParseEventInvalid(t *testing.T) {
	cases := []string{
		`not json`,
		`{}`,
		`{"name": "app"}`,
		`{"build": {"number": 1}}`,
		`{"name": "app", "build": {"number": 0}}`,
		`{"job": "app", "build": {"number": -3}}`,
	}
	for _, body := range cases {
		if _, err := release.ParseEvent([]byte(body)); err == nil {
			t.Errorf("ParseEvent(%s): got nil error, want error", body)
		}
	}
}

func TestIsSuccessful(t *testing.T) {
	for _, ok := range []string{"SUCCESS", "success", " Success "} {
		if !release.IsSuccessful(ok) {
			t.Errorf("IsSuccessful(%q) = false, want true", ok)
		}
	}
	for _, no := range []string{"", "FAILURE", "ABORTED", "UNSTABLE"} {
		if release.IsSuccessful(no) {
			t.Errorf("IsSuccessful(%q) = true, want false", no)
		}
	}
}

func checkEvent(t *testing.T, event *model.ReleaseEvent, want map[string]any) {
	t.Helper()
	got := map[string]any{
		"dedup_key":    event.DedupKey,
		"job_name":     event.JobName,
		"build_number": event.BuildNumber,
		"application":  event.Application,
		"environment":  event.Environment,
		"status":       event.Status,
		"build_url":    event.BuildURL,
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v (%T), want %v (%T)", key, got[key], got[key], value, value)
		}
	}
}
