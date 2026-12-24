package model

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestWorkflowJSONRoundTrip(t *testing.T) {
	created := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	want := Workflow{
		ID:          "wf-1",
		Name:        "deployment-check",
		Description: "check deployment after release",
		Version:     1,
		Enabled:     true,
		Steps: []Step{
			{
				ID:      "check-pods",
				Name:    "Check pods",
				Type:    "kubernetes.pod_status",
				Config:  JSONObject{"namespace": "default"},
				Retry:   2,
				Timeout: Duration(30 * time.Second),
			},
		},
		CreatedAt: created,
		UpdatedAt: created.Add(time.Hour),
	}

	data, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal workflow: %v", err)
	}
	if !bytes.Contains(data, []byte(`"id":"wf-1"`)) {
		t.Errorf("workflow id is missing: %s", data)
	}
	if !bytes.Contains(data, []byte(`"timeout":"30s"`)) {
		t.Errorf("timeout is not serialized as a duration string: %s", data)
	}
	if !bytes.Contains(data, []byte(`"created_at":"2026-12-22T10:00:00Z"`)) {
		t.Errorf("created_at is not RFC3339: %s", data)
	}
	if bytes.Contains(data, []byte(`"workflow_id"`)) {
		t.Errorf("workflow JSON unexpectedly contains workflow_id: %s", data)
	}

	var got Workflow
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal workflow: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\n got: %#v\nwant: %#v", got, want)
	}
}

func TestStatusJSON(t *testing.T) {
	var status Status
	if err := json.Unmarshal([]byte(`"WAITING_APPROVAL"`), &status); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if status != StatusWaitingApproval {
		t.Fatalf("status = %q, want %q", status, StatusWaitingApproval)
	}

	data, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	if string(data) != `"WAITING_APPROVAL"` {
		t.Errorf("status JSON = %s, want %q", data, `"WAITING_APPROVAL"`)
	}

	for _, invalid := range []string{`"pending"`, `"UNKNOWN"`, `1`, `null`} {
		var value Status
		if err := json.Unmarshal([]byte(invalid), &value); err == nil {
			t.Errorf("unmarshal %s: got nil error, want error", invalid)
		}
	}
	if _, err := json.Marshal(Status("UNKNOWN")); err == nil {
		t.Error("marshal invalid status: got nil error, want error")
	}
}

func TestDurationJSON(t *testing.T) {
	var duration Duration
	if err := json.Unmarshal([]byte(`"30s"`), &duration); err != nil {
		t.Fatalf("unmarshal duration: %v", err)
	}
	if time.Duration(duration) != 30*time.Second {
		t.Fatalf("duration = %v, want 30s", time.Duration(duration))
	}

	data, err := json.Marshal(duration)
	if err != nil {
		t.Fatalf("marshal duration: %v", err)
	}
	if string(data) != `"30s"` {
		t.Errorf("duration JSON = %s, want %q", data, `"30s"`)
	}

	// Zero is valid for optional durations such as retry_interval.
	var zero Duration
	if err := json.Unmarshal([]byte(`"0s"`), &zero); err != nil {
		t.Fatalf("unmarshal zero duration: %v", err)
	}
	if time.Duration(zero) != 0 {
		t.Errorf("zero duration = %v, want 0s", time.Duration(zero))
	}

	for _, invalid := range []string{`"abc"`, `30`, `"-1s"`} {
		var value Duration
		if err := json.Unmarshal([]byte(invalid), &value); err == nil {
			t.Errorf("unmarshal %s: got nil error, want error", invalid)
		}
	}
}

func TestJSONObjectJSON(t *testing.T) {
	var object JSONObject
	if err := json.Unmarshal([]byte(`{"namespace":"default"}`), &object); err != nil {
		t.Fatalf("unmarshal object: %v", err)
	}
	if object["namespace"] != "default" {
		t.Errorf("namespace = %v, want default", object["namespace"])
	}

	var array JSONObject
	if err := json.Unmarshal([]byte(`["a"]`), &array); err == nil {
		t.Error("unmarshal array: got nil error, want error")
	}

	var null JSONObject
	if err := json.Unmarshal([]byte(`null`), &null); err != nil {
		t.Fatalf("unmarshal null: %v", err)
	}
	if null != nil {
		t.Errorf("null object = %#v, want nil", null)
	}
	data, err := json.Marshal(null)
	if err != nil {
		t.Fatalf("marshal null: %v", err)
	}
	if string(data) != "null" {
		t.Errorf("null JSON = %s, want null", data)
	}
}

func TestStepRunJSONNullableFields(t *testing.T) {
	data := []byte(`{
		"id":"sr-1",
		"run_id":"run-1",
		"step_id":"check-pods",
		"status":"FAILED",
		"input":{"replicas":2},
		"output":null,
		"error":"boom",
		"started_at":"2026-12-22T10:00:00Z",
		"finished_at":null
	}`)

	var run StepRun
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatalf("unmarshal step run: %v", err)
	}
	if run.Input == nil || run.Input["replicas"] != float64(2) {
		t.Errorf("input = %#v, want replicas=2", run.Input)
	}
	if run.Output != nil {
		t.Errorf("output = %#v, want nil", run.Output)
	}
	if run.Error == nil || *run.Error != "boom" {
		t.Errorf("error = %v, want boom", run.Error)
	}
	if run.FinishedAt != nil {
		t.Errorf("finished_at = %v, want nil", run.FinishedAt)
	}
	if run.StartedAt == nil {
		t.Error("started_at = nil, want non-nil")
	}

	encoded, err := json.Marshal(run)
	if err != nil {
		t.Fatalf("marshal step run: %v", err)
	}
	if !bytes.Contains(encoded, []byte(`"output":null`)) {
		t.Errorf("output should be explicitly null: %s", encoded)
	}
	if !bytes.Contains(encoded, []byte(`"finished_at":null`)) {
		t.Errorf("finished_at should be explicitly null: %s", encoded)
	}
}

func TestModelAssociations(t *testing.T) {
	workflow := Workflow{ID: "wf-1", Steps: []Step{{ID: "check-pods"}}}
	run := WorkflowRun{ID: "run-1", WorkflowID: workflow.ID, Status: StatusRunning}
	stepRun := StepRun{
		ID:     "sr-1",
		RunID:  run.ID,
		StepID: workflow.Steps[0].ID,
		Status: StatusPending,
	}

	if run.WorkflowID != workflow.ID {
		t.Errorf("WorkflowRun.WorkflowID = %q, want %q", run.WorkflowID, workflow.ID)
	}
	if stepRun.RunID != run.ID {
		t.Errorf("StepRun.RunID = %q, want %q", stepRun.RunID, run.ID)
	}
	if stepRun.StepID != workflow.Steps[0].ID {
		t.Errorf("StepRun.StepID = %q, want %q", stepRun.StepID, workflow.Steps[0].ID)
	}
	if strings.TrimSpace(workflow.ID) == "" {
		t.Error("workflow ID is empty")
	}
}

func TestStatusSQLValueAndScan(t *testing.T) {
	value, err := StatusSuccess.Value()
	if err != nil {
		t.Fatalf("Value() error = %v", err)
	}
	if value != "SUCCESS" {
		t.Errorf("Value() = %v, want SUCCESS", value)
	}

	var status Status
	if err := status.Scan([]byte("WAITING_APPROVAL")); err != nil {
		t.Fatalf("Scan([]byte) error = %v", err)
	}
	if status != StatusWaitingApproval {
		t.Errorf("status = %q, want WAITING_APPROVAL", status)
	}
	if err := status.Scan("PENDING"); err != nil {
		t.Fatalf("Scan(string) error = %v", err)
	}
	if status != StatusPending {
		t.Errorf("status = %q, want PENDING", status)
	}

	if _, err := Status("UNKNOWN").Value(); err == nil {
		t.Error("Value() on invalid status: got nil error, want error")
	}
	if err := status.Scan("unknown"); err == nil {
		t.Error("Scan(invalid): got nil error, want error")
	}
	if err := status.Scan(123); err == nil {
		t.Error("Scan(int): got nil error, want error")
	}
}

func TestFailurePolicyJSON(t *testing.T) {
	for _, policy := range []FailurePolicy{"", FailurePolicyFail, FailurePolicySkip} {
		data, err := json.Marshal(policy)
		if err != nil {
			t.Fatalf("Marshal(%q): %v", policy, err)
		}
		var got FailurePolicy
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("Unmarshal(%s): %v", data, err)
		}
		if got != policy {
			t.Errorf("round trip = %q, want %q", got, policy)
		}
	}
	for _, invalid := range []string{`"ignore"`, `123`, `{}`} {
		var policy FailurePolicy
		if err := json.Unmarshal([]byte(invalid), &policy); err == nil {
			t.Errorf("Unmarshal(%s): got nil error, want error", invalid)
		}
	}
	if _, err := FailurePolicy("ignore").MarshalJSON(); err == nil {
		t.Error("Marshal(invalid policy): got nil error, want error")
	}
	if FailurePolicySkip.IsValid() != true || FailurePolicy("ignore").IsValid() != false {
		t.Error("IsValid() returned unexpected result")
	}
}
