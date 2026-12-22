package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"opsflow/internal/database"
	"opsflow/internal/model"
)

func TestStepRunRepositoryCRUD(t *testing.T) {
	dsn := os.Getenv("OPSFLOW_TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("set OPSFLOW_TEST_DATABASE_DSN to run repository integration test")
	}

	ctx := context.Background()
	db, err := database.Open(database.Config{
		DSN:             dsn,
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: 5 * time.Minute,
		PingTimeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer func() {
		if err := database.Close(db); err != nil {
			t.Errorf("close database: %v", err)
		}
	}()

	if err := database.ApplyMigrations(ctx, db, "../../migrations"); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	workflowRepo, err := NewWorkflowRepository(db)
	if err != nil {
		t.Fatalf("new workflow repository: %v", err)
	}
	runRepo, err := NewWorkflowRunRepository(db)
	if err != nil {
		t.Fatalf("new run repository: %v", err)
	}
	stepRunRepo, err := NewStepRunRepository(db)
	if err != nil {
		t.Fatalf("new step run repository: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	workflowID := "wf-step-test-" + suffix
	runID := "run-step-test-" + suffix
	stepRunID := "sr-test-" + suffix

	workflow := &model.Workflow{
		ID:          workflowID,
		Name:        "step-run-parent",
		Description: "parent workflow for step run test",
		Version:     1,
		Enabled:     true,
		Steps:       []model.Step{},
	}
	if err := workflowRepo.Create(ctx, workflow); err != nil {
		t.Fatalf("create parent workflow: %v", err)
	}
	t.Cleanup(func() {
		if err := workflowRepo.Delete(context.Background(), workflowID); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup workflow: %v", err)
		}
	})

	run := &model.WorkflowRun{
		ID:         runID,
		WorkflowID: workflowID,
		Status:     model.StatusRunning,
	}
	if err := runRepo.Create(ctx, run); err != nil {
		t.Fatalf("create parent run: %v", err)
	}
	t.Cleanup(func() {
		if err := runRepo.Delete(context.Background(), runID); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup run: %v", err)
		}
	})

	stepRun := &model.StepRun{
		ID:     stepRunID,
		RunID:  runID,
		StepID: "check-pods",
		Status: model.StatusPending,
		Input:  model.JSONObject{"namespace": "default"},
		Output: nil,
		Error:  nil,
	}
	t.Cleanup(func() {
		if err := stepRunRepo.Delete(context.Background(), stepRunID); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup step run: %v", err)
		}
	})

	if err := stepRunRepo.Create(ctx, stepRun); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := stepRunRepo.GetByID(ctx, stepRunID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.RunID != runID || got.StepID != "check-pods" || got.Status != model.StatusPending {
		t.Fatalf("unexpected stored step run: %#v", got)
	}
	if got.Input == nil || got.Input["namespace"] != "default" {
		t.Errorf("input = %#v, want namespace=default", got.Input)
	}

	stepRuns, err := stepRunRepo.ListByRunID(ctx, runID)
	if err != nil {
		t.Fatalf("ListByRunID: %v", err)
	}
	found := false
	for _, item := range stepRuns {
		if item.ID == stepRunID {
			found = true
			break
		}
	}
	if !found {
		t.Error("ListByRunID did not return the created step run")
	}

	started := time.Now().UTC().Truncate(time.Second)
	finished := started.Add(time.Second)
	errMsg := "tool failed"
	got.Status = model.StatusFailed
	got.Input = model.JSONObject{"namespace": "kube-system"}
	got.Output = model.JSONObject{"pods": float64(0)}
	got.Error = &errMsg
	got.StartedAt = &started
	got.FinishedAt = &finished
	if err := stepRunRepo.Update(ctx, got); err != nil {
		t.Fatalf("Update: %v", err)
	}

	updated, err := stepRunRepo.GetByID(ctx, stepRunID)
	if err != nil {
		t.Fatalf("GetByID after update: %v", err)
	}
	if updated.Status != model.StatusFailed {
		t.Errorf("status = %q, want FAILED", updated.Status)
	}
	if updated.Error == nil || *updated.Error != errMsg {
		t.Errorf("error = %v, want %q", updated.Error, errMsg)
	}
	if updated.Input == nil || updated.Input["namespace"] != "kube-system" {
		t.Errorf("input = %#v, want namespace=kube-system", updated.Input)
	}
	if updated.Output == nil || updated.Output["pods"] != float64(0) {
		t.Errorf("output = %#v, want pods=0", updated.Output)
	}
	if updated.StartedAt == nil || !updated.StartedAt.Equal(started) {
		t.Errorf("started_at = %v, want %v", updated.StartedAt, started)
	}
	if updated.FinishedAt == nil || !updated.FinishedAt.Equal(finished) {
		t.Errorf("finished_at = %v, want %v", updated.FinishedAt, finished)
	}

	if err := stepRunRepo.Delete(ctx, stepRunID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := stepRunRepo.GetByID(ctx, stepRunID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByID after delete error = %v, want ErrNotFound", err)
	}
}
