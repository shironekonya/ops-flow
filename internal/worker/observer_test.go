package worker_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/tools"
	"opsflow/internal/tools/mock"
	"opsflow/internal/worker"
)

type observedRun struct {
	runID  string
	ctxErr error
}

type recordingObserver struct {
	ch chan observedRun
}

func newRecordingObserver() *recordingObserver {
	return &recordingObserver{ch: make(chan observedRun, 8)}
}

func (o *recordingObserver) RunFinished(ctx context.Context, runID string) {
	o.ch <- observedRun{runID: runID, ctxErr: ctx.Err()}
}

func (o *recordingObserver) wait(t *testing.T, wantRunID string) observedRun {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case got := <-o.ch:
			if got.runID == wantRunID {
				return got
			}
		case <-deadline:
			t.Fatalf("observer was not notified for run %q", wantRunID)
		}
	}
}

func TestObserverNotifiedOnSuccess(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.ok"})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	observer := newRecordingObserver()
	w := newTestWorker(t, worker.Config{Concurrency: 1, Observer: observer}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	runID, err := w.Submit(context.Background(), worker.SubmitRequest{WorkflowID: "wf-1", Steps: sampleSteps("mock.ok")})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	got := observer.wait(t, runID)
	if got.ctxErr != nil {
		t.Errorf("observer context error = %v, want nil", got.ctxErr)
	}
	waitForStatus(t, w, runID, model.StatusSuccess)
}

func TestObserverNotifiedOnFailure(t *testing.T) {
	registry := tools.NewToolRegistry(time.Second)
	if err := registry.Register(mock.New(mock.Config{Name: "mock.fail", Err: errors.New("boom")})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	observer := newRecordingObserver()
	w := newTestWorker(t, worker.Config{Concurrency: 1, Observer: observer}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer w.Stop(context.Background())

	runID, err := w.Submit(context.Background(), worker.SubmitRequest{WorkflowID: "wf-1", Steps: sampleSteps("mock.fail")})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	observer.wait(t, runID)
	waitForStatus(t, w, runID, model.StatusFailed)
}

func TestObserverNotifiedWhenQueuedRunCancelled(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&releaseTool{name: "mock.release", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	observer := newRecordingObserver()
	w := newTestWorker(t, worker.Config{Concurrency: 1, Observer: observer}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		close(release)
		_ = w.Stop(context.Background())
	}()

	blockingID, err := w.Submit(context.Background(), worker.SubmitRequest{WorkflowID: "wf-1", Steps: sampleSteps("mock.release")})
	if err != nil {
		t.Fatalf("Submit blocking: %v", err)
	}
	waitForStatus(t, w, blockingID, model.StatusRunning)

	queuedID, err := w.Submit(context.Background(), worker.SubmitRequest{WorkflowID: "wf-1", Steps: sampleSteps("mock.release")})
	if err != nil {
		t.Fatalf("Submit queued: %v", err)
	}
	if err := w.Cancel(context.Background(), queuedID); err != nil {
		t.Fatalf("Cancel queued: %v", err)
	}
	got := observer.wait(t, queuedID)
	if got.ctxErr != nil {
		t.Errorf("observer context error = %v, want nil", got.ctxErr)
	}
	waitForStatus(t, w, queuedID, model.StatusCancelled)
}

func TestObserverNotifiedWhenRunningRunCancelled(t *testing.T) {
	release := make(chan struct{})
	registry := tools.NewToolRegistry(0)
	if err := registry.Register(&releaseTool{name: "mock.release", release: release}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	observer := newRecordingObserver()
	w := newTestWorker(t, worker.Config{Concurrency: 1, Observer: observer}, registry, newMemoryRunStore(), newMemoryStepStore())
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		close(release)
		_ = w.Stop(context.Background())
	}()

	runID, err := w.Submit(context.Background(), worker.SubmitRequest{WorkflowID: "wf-1", Steps: sampleSteps("mock.release")})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitForStatus(t, w, runID, model.StatusRunning)
	if err := w.Cancel(context.Background(), runID); err != nil {
		t.Fatalf("Cancel running: %v", err)
	}
	observer.wait(t, runID)
	waitForStatus(t, w, runID, model.StatusCancelled)
}
