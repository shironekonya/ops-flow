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

func TestWorkflowRunRepositoryCRUD(t *testing.T) {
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

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	workflowID := "wf-run-test-" + suffix
	runID := "run-test-" + suffix
	workflow := &model.Workflow{
		ID:          workflowID,
		Name:        "run-parent",
		Description: "parent workflow for run test",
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

	created := time.Now().UTC().Truncate(time.Second)
	run := &model.WorkflowRun{
		ID:         runID,
		WorkflowID: workflowID,
		Status:     model.StatusPending,
		CreatedAt:  created,
	}
	t.Cleanup(func() {
		if err := runRepo.Delete(context.Background(), runID); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup run: %v", err)
		}
	})

	if err := runRepo.Create(ctx, run); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := runRepo.GetByID(ctx, runID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.WorkflowID != workflowID || got.Status != model.StatusPending {
		t.Fatalf("unexpected stored run: %#v", got)
	}

	runs, err := runRepo.ListByWorkflowID(ctx, workflowID)
	if err != nil {
		t.Fatalf("ListByWorkflowID: %v", err)
	}
	found := false
	for _, item := range runs {
		if item.ID == runID {
			found = true
			break
		}
	}
	if !found {
		t.Error("ListByWorkflowID did not return the created run")
	}

	started := created.Add(time.Minute)
	finished := started.Add(time.Minute)
	got.Status = model.StatusSuccess
	got.StartedAt = &started
	got.FinishedAt = &finished
	if err := runRepo.Update(ctx, got); err != nil {
		t.Fatalf("Update: %v", err)
	}

	updated, err := runRepo.GetByID(ctx, runID)
	if err != nil {
		t.Fatalf("GetByID after update: %v", err)
	}
	if updated.Status != model.StatusSuccess {
		t.Errorf("status = %q, want SUCCESS", updated.Status)
	}
	if updated.StartedAt == nil || !updated.StartedAt.Equal(started) {
		t.Errorf("started_at = %v, want %v", updated.StartedAt, started)
	}
	if updated.FinishedAt == nil || !updated.FinishedAt.Equal(finished) {
		t.Errorf("finished_at = %v, want %v", updated.FinishedAt, finished)
	}

	if err := runRepo.Delete(ctx, runID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := runRepo.GetByID(ctx, runID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByID after delete error = %v, want ErrNotFound", err)
	}
}
