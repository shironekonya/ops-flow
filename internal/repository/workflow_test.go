package repository

import (
	"context"
	"testing"

	"opsflow/internal/model"
)

func TestWorkflowRepositoryRejectsInvalidInput(t *testing.T) {
	repo := &WorkflowRepository{}

	if err := repo.Create(context.Background(), nil); err == nil {
		t.Error("Create(nil): got nil error, want error")
	}
	if err := repo.Create(context.Background(), &model.Workflow{}); err == nil {
		t.Error("Create(empty ID): got nil error, want error")
	}
	if _, err := repo.GetByID(context.Background(), ""); err == nil {
		t.Error("GetByID(empty): got nil error, want error")
	}
	if err := repo.Update(context.Background(), &model.Workflow{}); err == nil {
		t.Error("Update(empty ID): got nil error, want error")
	}
	if err := repo.Delete(context.Background(), ""); err == nil {
		t.Error("Delete(empty): got nil error, want error")
	}
}

func TestNewWorkflowRepositoryRejectsNilDB(t *testing.T) {
	if _, err := NewWorkflowRepository(nil); err == nil {
		t.Error("NewWorkflowRepository(nil): got nil error, want error")
	}
}
