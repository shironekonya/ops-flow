package repository

import (
	"context"
	"testing"

	"opsflow/internal/model"
)

func TestStepRunRepositoryRejectsInvalidInput(t *testing.T) {
	repo := &StepRunRepository{}
	ctx := context.Background()

	if err := repo.Create(ctx, nil); err == nil {
		t.Error("Create(nil): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.StepRun{}); err == nil {
		t.Error("Create(empty ID): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.StepRun{ID: "sr-1"}); err == nil {
		t.Error("Create(empty RunID): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.StepRun{ID: "sr-1", RunID: "run-1"}); err == nil {
		t.Error("Create(empty StepID): got nil error, want error")
	}
	if err := repo.Create(ctx, &model.StepRun{ID: "sr-1", RunID: "run-1", StepID: "check"}); err == nil {
		t.Error("Create(invalid status): got nil error, want error")
	}
	if _, err := repo.GetByID(ctx, ""); err == nil {
		t.Error("GetByID(empty): got nil error, want error")
	}
	if _, err := repo.ListByRunID(ctx, ""); err == nil {
		t.Error("ListByRunID(empty): got nil error, want error")
	}
	if err := repo.Update(ctx, &model.StepRun{}); err == nil {
		t.Error("Update(empty ID): got nil error, want error")
	}
	if err := repo.Update(ctx, &model.StepRun{ID: "sr-1", Status: "BAD"}); err == nil {
		t.Error("Update(invalid status): got nil error, want error")
	}
	if err := repo.Delete(ctx, ""); err == nil {
		t.Error("Delete(empty): got nil error, want error")
	}
}

func TestNewStepRunRepositoryRejectsNilDB(t *testing.T) {
	if _, err := NewStepRunRepository(nil); err == nil {
		t.Error("NewStepRunRepository(nil): got nil error, want error")
	}
}
