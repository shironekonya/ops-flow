package report

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/repository"
)

type fakeRunGetter struct {
	runs map[string]*model.WorkflowRun
	err  error
}

func (f *fakeRunGetter) GetByID(ctx context.Context, id string) (*model.WorkflowRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	run, ok := f.runs[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return run, nil
}

type fakeStepLister struct {
	steps map[string][]model.StepRun
	err   error
}

func (f *fakeStepLister) ListByRunID(ctx context.Context, runID string) ([]model.StepRun, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.steps[runID], nil
}

type fakeReportStore struct {
	mu     sync.Mutex
	saved  []*model.HealthReport
	saveFn func(*model.HealthReport) error
}

func (f *fakeReportStore) Save(ctx context.Context, report *model.HealthReport) error {
	if f.saveFn != nil {
		if err := f.saveFn(report); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, report)
	return nil
}

func (f *fakeReportStore) Saved() []*model.HealthReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*model.HealthReport(nil), f.saved...)
}

type fakeNotifier struct {
	mu       sync.Mutex
	reports  []*Report
	panicMsg string
	done     chan *Report
}

func (f *fakeNotifier) Notify(ctx context.Context, rep *Report) {
	if f.panicMsg != "" {
		panic(f.panicMsg)
	}
	f.mu.Lock()
	f.reports = append(f.reports, rep)
	f.mu.Unlock()
	if f.done != nil {
		f.done <- rep
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newServiceFixture(t *testing.T, run *model.WorkflowRun, steps []model.StepRun) (*Service, *fakeReportStore, *fakeNotifier) {
	t.Helper()
	store := &fakeReportStore{}
	notifier := &fakeNotifier{done: make(chan *Report, 1)}
	svc, err := NewService(
		&fakeRunGetter{runs: map[string]*model.WorkflowRun{run.ID: run}},
		&fakeStepLister{steps: map[string][]model.StepRun{run.ID: steps}},
		store,
		notifier,
		discardLogger(),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.now = testNow
	return svc, store, notifier
}

func TestServiceRunFinishedPersistsAndNotifies(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}
	steps := []model.StepRun{stepSuccess("readiness", failedReleaseOutput())}

	svc, store, notifier := newServiceFixture(t, run, steps)
	svc.RunFinished(context.Background(), "run-1")

	saved := store.Saved()
	if len(saved) != 1 {
		t.Fatalf("saved reports = %d, want 1", len(saved))
	}
	if saved[0].RunID != "run-1" || saved[0].WorkflowID != "wf-1" || saved[0].Result != ResultFailed || saved[0].Healthy {
		t.Errorf("unexpected saved report row: %#v", saved[0])
	}
	if saved[0].Report["run_id"] != "run-1" || saved[0].Report["result"] != ResultFailed {
		t.Errorf("stored report document missing fields: %#v", saved[0].Report)
	}
	if saved[0].CreatedAt != testNow() {
		t.Errorf("CreatedAt = %v, want %v", saved[0].CreatedAt, testNow())
	}

	select {
	case got := <-notifier.done:
		if got.RunID != "run-1" || got.Result != ResultFailed {
			t.Errorf("unexpected notified report: %#v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notifier was not called")
	}
	svc.Wait()
}

func TestServiceSkipsNonTerminalRun(t *testing.T) {
	run := baseRun(model.StatusRunning)
	svc, store, notifier := newServiceFixture(t, run, nil)
	svc.RunFinished(context.Background(), "run-1")
	svc.Wait()

	if len(store.Saved()) != 0 {
		t.Errorf("saved = %#v, want none", store.Saved())
	}
	select {
	case got := <-notifier.done:
		t.Errorf("unexpected notification: %#v", got)
	default:
	}
}

func TestServiceWithoutNotifierStillPersists(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}
	store := &fakeReportStore{}
	svc, err := NewService(
		&fakeRunGetter{runs: map[string]*model.WorkflowRun{run.ID: run}},
		&fakeStepLister{steps: map[string][]model.StepRun{run.ID: {stepSuccess("readiness", healthyReleaseOutput())}}},
		store,
		nil,
		discardLogger(),
	)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	svc.RunFinished(context.Background(), "run-1")
	if len(store.Saved()) != 1 {
		t.Fatalf("saved = %d, want 1", len(store.Saved()))
	}
	if store.Saved()[0].Result != ResultPassed {
		t.Errorf("result = %s, want passed", store.Saved()[0].Result)
	}
}

func TestServiceSaveFailureStillNotifies(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}
	svc, _, notifier := newServiceFixture(t, run, []model.StepRun{stepSuccess("readiness", healthyReleaseOutput())})
	svc.reports = &fakeReportStore{saveFn: func(*model.HealthReport) error { return errors.New("db down") }}

	svc.RunFinished(context.Background(), "run-1")
	select {
	case got := <-notifier.done:
		if got.Result != ResultPassed {
			t.Errorf("notified result = %s, want passed", got.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("notifier should still run when persistence fails")
	}
	svc.Wait()
}

func TestServiceStepListFailureSkipsReport(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	svc, store, notifier := newServiceFixture(t, run, nil)
	svc.steps = &fakeStepLister{err: errors.New("query failed")}

	svc.RunFinished(context.Background(), "run-1")
	svc.Wait()
	if len(store.Saved()) != 0 {
		t.Errorf("saved = %#v, want none", store.Saved())
	}
	select {
	case got := <-notifier.done:
		t.Errorf("unexpected notification: %#v", got)
	default:
	}
}

func TestServiceRecoversNotifierPanic(t *testing.T) {
	run := baseRun(model.StatusSuccess)
	run.Steps = []model.Step{stepDef("readiness", ToolKubernetesReleaseCheck)}
	svc, store, notifier := newServiceFixture(t, run, []model.StepRun{stepSuccess("readiness", healthyReleaseOutput())})
	notifier.panicMsg = "boom"

	svc.RunFinished(context.Background(), "run-1")
	svc.Wait()
	if len(store.Saved()) != 1 {
		t.Errorf("saved = %d, want 1", len(store.Saved()))
	}
}

func TestServiceValidation(t *testing.T) {
	runs := &fakeRunGetter{}
	steps := &fakeStepLister{}
	store := &fakeReportStore{}
	if _, err := NewService(nil, steps, store, nil, nil); err == nil {
		t.Error("NewService(nil runs): want error")
	}
	if _, err := NewService(runs, nil, store, nil, nil); err == nil {
		t.Error("NewService(nil steps): want error")
	}
	if _, err := NewService(runs, steps, nil, nil, nil); err == nil {
		t.Error("NewService(nil store): want error")
	}
}
