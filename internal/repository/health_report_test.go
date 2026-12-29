package repository

import (
	"context"
	"testing"

	"opsflow/internal/model"
)

func TestHealthReportRepositoryRejectsInvalidInput(t *testing.T) {
	repo := &HealthReportRepository{}
	ctx := context.Background()

	if err := repo.Save(ctx, nil); err == nil {
		t.Error("Save(nil): got nil error, want error")
	}
	if err := repo.Save(ctx, &model.HealthReport{WorkflowID: "wf-1", Result: "passed", Report: model.JSONObject{"a": 1}}); err == nil {
		t.Error("Save(empty run ID): got nil error, want error")
	}
	if err := repo.Save(ctx, &model.HealthReport{RunID: "run-1", Result: "passed", Report: model.JSONObject{"a": 1}}); err == nil {
		t.Error("Save(empty workflow ID): got nil error, want error")
	}
	if err := repo.Save(ctx, &model.HealthReport{RunID: "run-1", WorkflowID: "wf-1", Result: "unknown", Report: model.JSONObject{"a": 1}}); err == nil {
		t.Error("Save(invalid result): got nil error, want error")
	}
	if err := repo.Save(ctx, &model.HealthReport{RunID: "run-1", WorkflowID: "wf-1", Result: "passed"}); err == nil {
		t.Error("Save(empty report): got nil error, want error")
	}
	if _, err := repo.GetByRunID(ctx, ""); err == nil {
		t.Error("GetByRunID(empty): got nil error, want error")
	}
}

func TestNewHealthReportRepositoryRejectsNilDB(t *testing.T) {
	if _, err := NewHealthReportRepository(nil); err == nil {
		t.Error("NewHealthReportRepository(nil): got nil error, want error")
	}
}
