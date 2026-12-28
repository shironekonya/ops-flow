package release_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/release"
	"opsflow/internal/repository"
	"opsflow/internal/worker"
)

type memWorkflowStore struct {
	items map[string]*model.Workflow
}

func (s *memWorkflowStore) GetByID(ctx context.Context, id string) (*model.Workflow, error) {
	wf, ok := s.items[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return wf, nil
}

type memRunner struct {
	calls int
	runID string
	err   error
	last  worker.SubmitRequest
}

func (r *memRunner) Submit(ctx context.Context, req worker.SubmitRequest) (string, error) {
	r.calls++
	r.last = req
	if r.err != nil {
		return "", r.err
	}
	if r.runID != "" {
		return r.runID, nil
	}
	return "run-generated", nil
}

type memEventStore struct {
	items  map[string]model.ReleaseEvent
	claims int
}

func (s *memEventStore) Claim(ctx context.Context, event *model.ReleaseEvent) error {
	s.claims++
	if _, exists := s.items[event.DedupKey]; exists {
		return repository.ErrDuplicateEvent
	}
	s.items[event.DedupKey] = *event
	return nil
}

func (s *memEventStore) Update(ctx context.Context, event *model.ReleaseEvent) error {
	if _, exists := s.items[event.DedupKey]; !exists {
		return repository.ErrNotFound
	}
	s.items[event.DedupKey] = *event
	return nil
}

func (s *memEventStore) Delete(ctx context.Context, key string) error {
	if _, exists := s.items[key]; !exists {
		return repository.ErrNotFound
	}
	delete(s.items, key)
	return nil
}

func sampleEvent() *model.ReleaseEvent {
	return &model.ReleaseEvent{
		JobName:     "deploy-app",
		BuildNumber: 42,
		Application: "app",
		Environment: "prod",
		Status:      "SUCCESS",
		BuildURL:    "http://jenkins/job/deploy-app/42/",
	}
}

func newTriggerFixture(cfg release.Config) (*release.Trigger, *memWorkflowStore, *memRunner, *memEventStore) {
	workflows := &memWorkflowStore{items: map[string]*model.Workflow{
		"wf-default":  {ID: "wf-default", Enabled: true, Steps: []model.Step{{ID: "s1", Type: "mock.ok", Timeout: model.Duration(time.Second)}}, MaxExecutionTime: model.Duration(30 * time.Second)},
		"wf-special":  {ID: "wf-special", Enabled: true, Steps: []model.Step{{ID: "s1", Type: "mock.ok", Timeout: model.Duration(time.Second)}}},
		"wf-disabled": {ID: "wf-disabled", Enabled: false, Steps: []model.Step{{ID: "s1", Type: "mock.ok", Timeout: model.Duration(time.Second)}}},
	}}
	runner := &memRunner{runID: "run-42"}
	events := &memEventStore{items: make(map[string]model.ReleaseEvent)}
	trigger, err := release.NewTrigger(cfg, workflows, runner, events)
	if err != nil {
		panic(err)
	}
	return trigger, workflows, runner, events
}

func TestTriggerNormalAndDedup(t *testing.T) {
	trigger, _, runner, events := newTriggerFixture(release.Config{WorkflowID: "wf-default"})
	ctx := context.Background()

	result, err := trigger.Handle(ctx, sampleEvent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !result.Triggered || result.Duplicate || result.RunID != "run-42" || result.WorkflowID != "wf-default" {
		t.Errorf("result = %+v, want triggered run-42 on wf-default", result)
	}
	if runner.calls != 1 {
		t.Errorf("runner calls = %d, want 1", runner.calls)
	}
	if runner.last.Input["application"] != "app" || runner.last.Input["environment"] != "prod" || runner.last.Input["build_number"] != 42 {
		t.Errorf("run input = %+v", runner.last.Input)
	}
	stored, ok := events.items["jenkins:deploy-app:42"]
	if !ok || stored.RunID != "run-42" || stored.WorkflowID != "wf-default" {
		t.Errorf("stored event = %+v (found=%v)", stored, ok)
	}

	// Repeat the exact same build: dedup, no new run.
	result, err = trigger.Handle(ctx, sampleEvent())
	if err != nil {
		t.Fatalf("Handle duplicate: %v", err)
	}
	if !result.Duplicate || result.Triggered || runner.calls != 1 {
		t.Errorf("duplicate result = %+v, runner calls = %d", result, runner.calls)
	}
}

func TestTriggerJobWorkflowsMapping(t *testing.T) {
	trigger, _, runner, _ := newTriggerFixture(release.Config{
		WorkflowID:   "wf-default",
		JobWorkflows: map[string]string{"deploy-special": "wf-special"},
	})
	event := sampleEvent()
	event.JobName = "deploy-special"
	event.DedupKey = model.ReleaseDedupKey("deploy-special", 42)
	result, err := trigger.Handle(context.Background(), event)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !result.Triggered || result.WorkflowID != "wf-special" || runner.calls != 1 {
		t.Errorf("result = %+v, want wf-special", result)
	}
}

func TestTriggerStatusFilter(t *testing.T) {
	trigger, _, runner, events := newTriggerFixture(release.Config{WorkflowID: "wf-default"})
	event := sampleEvent()
	event.Status = "FAILURE"
	result, err := trigger.Handle(context.Background(), event)
	if err != nil {
		t.Fatalf("Handle failure status: %v", err)
	}
	if result.Triggered || result.Reason == "" || runner.calls != 0 || events.claims != 0 {
		t.Errorf("failure status should not trigger: result=%+v calls=%d claims=%d", result, runner.calls, events.claims)
	}
}

func TestTriggerNoWorkflowAssociated(t *testing.T) {
	trigger, _, runner, events := newTriggerFixture(release.Config{})
	result, err := trigger.Handle(context.Background(), sampleEvent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if result.Triggered || result.Reason == "" || runner.calls != 0 || events.claims != 0 {
		t.Errorf("unassociated job should not trigger: result=%+v", result)
	}
}

func TestTriggerDisabledWorkflowRollsBack(t *testing.T) {
	trigger, _, runner, events := newTriggerFixture(release.Config{WorkflowID: "wf-disabled"})
	result, err := trigger.Handle(context.Background(), sampleEvent())
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if result.Triggered || runner.calls != 0 {
		t.Errorf("disabled workflow should not submit: result=%+v calls=%d", result, runner.calls)
	}
	if len(events.items) != 0 {
		t.Errorf("claim was not rolled back: %+v", events.items)
	}
}

func TestTriggerSubmitErrorRollsBackAndAllowsRetry(t *testing.T) {
	trigger, _, runner, events := newTriggerFixture(release.Config{WorkflowID: "wf-default"})
	runner.err = errors.New("run store unavailable")
	if _, err := trigger.Handle(context.Background(), sampleEvent()); err == nil {
		t.Fatal("Handle: got nil error, want submit failure")
	}
	if len(events.items) != 0 {
		t.Errorf("claim was not rolled back: %+v", events.items)
	}
	runner.err = nil
	result, err := trigger.Handle(context.Background(), sampleEvent())
	if err != nil || !result.Triggered {
		t.Fatalf("retry after rollback = %+v, err=%v", result, err)
	}
}

func TestNewTriggerRequiresDependencies(t *testing.T) {
	_, workflows, runner, events := newTriggerFixture(release.Config{})
	if _, err := release.NewTrigger(release.Config{}, nil, runner, events); err == nil {
		t.Error("nil workflow store: got nil error")
	}
	if _, err := release.NewTrigger(release.Config{}, workflows, nil, events); err == nil {
		t.Error("nil runner: got nil error")
	}
	if _, err := release.NewTrigger(release.Config{}, workflows, runner, nil); err == nil {
		t.Error("nil event store: got nil error")
	}
}
