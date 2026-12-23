package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"opsflow/internal/model"
)

// WorkflowRunRepository provides CRUD access to workflow runs.
type WorkflowRunRepository struct {
	db *gorm.DB
}

// NewWorkflowRunRepository creates a WorkflowRunRepository.
func NewWorkflowRunRepository(db *gorm.DB) (*WorkflowRunRepository, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	return &WorkflowRunRepository{db: db}, nil
}

// Create inserts a workflow run. Callers must provide WorkflowRun.ID and WorkflowID.
func (r *WorkflowRunRepository) Create(ctx context.Context, run *model.WorkflowRun) error {
	if run == nil {
		return errors.New("workflow run is nil")
	}
	if strings.TrimSpace(run.ID) == "" {
		return errors.New("WorkflowRun.ID is required")
	}
	if strings.TrimSpace(run.WorkflowID) == "" {
		return errors.New("WorkflowRun.WorkflowID is required")
	}
	if !run.Status.IsValid() {
		return fmt.Errorf("invalid status %q", run.Status)
	}

	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	if err := r.db.WithContext(ctx).Create(run).Error; err != nil {
		return fmt.Errorf("create workflow run %q: %w", run.ID, err)
	}
	return nil
}

// GetByID returns the workflow run with the given ID.
func (r *WorkflowRunRepository) GetByID(ctx context.Context, id string) (*model.WorkflowRun, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("workflow run ID is required")
	}

	var run model.WorkflowRun
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&run).Error
	if err != nil {
		return nil, fmt.Errorf("get workflow run %q: %w", id, mapGORMError(err))
	}
	return &run, nil
}

// ListByWorkflowID returns all runs of a workflow, newest first.
func (r *WorkflowRunRepository) ListByWorkflowID(ctx context.Context, workflowID string) ([]model.WorkflowRun, error) {
	if strings.TrimSpace(workflowID) == "" {
		return nil, errors.New("workflow ID is required")
	}

	var runs []model.WorkflowRun
	err := r.db.WithContext(ctx).
		Where("workflow_id = ?", workflowID).
		Order("created_at DESC").
		Find(&runs).Error
	if err != nil {
		return nil, fmt.Errorf("list workflow runs for %q: %w", workflowID, err)
	}
	return runs, nil
}

// ListByStatus returns all runs with the given status, ordered by creation time.
func (r *WorkflowRunRepository) ListByStatus(ctx context.Context, status model.Status) ([]model.WorkflowRun, error) {
	if !status.IsValid() {
		return nil, fmt.Errorf("invalid status %q", status)
	}

	var runs []model.WorkflowRun
	err := r.db.WithContext(ctx).
		Where("status = ?", status).
		Order("created_at ASC").
		Find(&runs).Error
	if err != nil {
		return nil, fmt.Errorf("list workflow runs with status %q: %w", status, err)
	}
	return runs, nil
}

// Update replaces the mutable fields of a workflow run.
func (r *WorkflowRunRepository) Update(ctx context.Context, run *model.WorkflowRun) error {
	if run == nil {
		return errors.New("workflow run is nil")
	}
	if strings.TrimSpace(run.ID) == "" {
		return errors.New("WorkflowRun.ID is required")
	}
	if !run.Status.IsValid() {
		return fmt.Errorf("invalid status %q", run.Status)
	}

	updates := map[string]any{
		"status":      run.Status,
		"started_at":  run.StartedAt,
		"finished_at": run.FinishedAt,
	}
	result := r.db.WithContext(ctx).
		Model(&model.WorkflowRun{}).
		Where("id = ?", run.ID).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("update workflow run %q: %w", run.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("update workflow run %q: %w", run.ID, ErrNotFound)
	}
	return nil
}

// Delete removes a workflow run by ID.
func (r *WorkflowRunRepository) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("workflow run ID is required")
	}

	result := r.db.WithContext(ctx).Where("id = ?", id).Delete(&model.WorkflowRun{})
	if result.Error != nil {
		return fmt.Errorf("delete workflow run %q: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("delete workflow run %q: %w", id, ErrNotFound)
	}
	return nil
}
