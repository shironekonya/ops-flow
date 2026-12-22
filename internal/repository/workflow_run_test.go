package repository

import (
	"context"
	"testing"

	"opsflow/internal/model"
)

func TestWorkflowRunRepositoryRejectsInvalidInput(t *testing.T) {
	repo := &WorkflowRunRepository{}
	ctx := context.Background()

	if err := repo.Create(ctx, nil); err == nil {
		t.Error("Create(nil): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.WorkflowRun{}); err == nil {
		t.Error("Create(empty ID): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.WorkflowRun{ID: "run-1"}); err == nil {
		t.Error("Create(empty WorkflowID): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.WorkflowRun{ID: "run-1", WorkflowID: "wf-1"}); err == nil {
		t.Error("Create(invalid status): got nil error, want error")
	}
	if _, err := repo.GetByID(ctx, ""); err == nil {
		t.Error("GetByID(empty): got nil error, want error")
	}
	if _, err := repo.ListByWorkflowID(ctx, ""); err == nil {
		t.Error("ListByWorkflowID(empty): got nil error, want error")
	}
	if err := repo.Update(ctx, &model.WorkflowRun{}); err == nil {
		t.Error("Update(empty ID): got nil error, want error")
	}
	if err := repo.Update(ctx, &model.WorkflowRun{ID: "run-1", Status: "BAD"}); err == nil {
		t.Error("Update(invalid status): got nil error, want error")
	}
	if err := repo.Delete(ctx, ""); err == nil {
		t.Error("Delete(empty): got nil error, want error")
	}
}

func TestNewWorkflowRunRepositoryRejectsNilDB(t *testing.T) {
	if _, err := NewWorkflowRunRepository(nil); err == nil {
		t.Error("NewWorkflowRunRepository(nil): got nil error, want error")
	}
}
