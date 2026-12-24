package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"opsflow/internal/model"
)

// WorkflowRepository provides CRUD access to workflows.
type WorkflowRepository struct {
	db *gorm.DB
}

// NewWorkflowRepository creates a WorkflowRepository.
func NewWorkflowRepository(db *gorm.DB) (*WorkflowRepository, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	return &WorkflowRepository{db: db}, nil
}

// Create inserts a workflow. Callers must provide Workflow.ID.
func (r *WorkflowRepository) Create(ctx context.Context, workflow *model.Workflow) error {
	if workflow == nil {
		return errors.New("workflow is nil")
	}
	if strings.TrimSpace(workflow.ID) == "" {
		return errors.New("workflow.ID is required")
	}

	now := time.Now().UTC()
	if workflow.CreatedAt.IsZero() {
		workflow.CreatedAt = now
	}
	if workflow.UpdatedAt.IsZero() {
		workflow.UpdatedAt = workflow.CreatedAt
	}
	if err := r.db.WithContext(ctx).Create(workflow).Error; err != nil {
		return fmt.Errorf("create workflow %q: %w", workflow.ID, err)
	}
	return nil
}

// GetByID returns the workflow with the given ID.
func (r *WorkflowRepository) GetByID(ctx context.Context, id string) (*model.Workflow, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("workflow ID is required")
	}

	var workflow model.Workflow
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&workflow).Error
	if err != nil {
		return nil, fmt.Errorf("get workflow %q: %w", id, mapGORMError(err))
	}
	return &workflow, nil
}

// List returns all workflows ordered by creation time, newest first.
func (r *WorkflowRepository) List(ctx context.Context) ([]model.Workflow, error) {
	var workflows []model.Workflow
	if err := r.db.WithContext(ctx).Order("created_at DESC").Find(&workflows).Error; err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	return workflows, nil
}

// Update replaces the mutable fields of a workflow.
func (r *WorkflowRepository) Update(ctx context.Context, workflow *model.Workflow) error {
	if workflow == nil {
		return errors.New("workflow is nil")
	}
	if strings.TrimSpace(workflow.ID) == "" {
		return errors.New("workflow.ID is required")
	}

	steps, err := json.Marshal(workflow.Steps)
	if err != nil {
		return fmt.Errorf("marshal workflow steps: %w", err)
	}
	now := time.Now().UTC()
	updates := map[string]any{
		"name":               workflow.Name,
		"description":        workflow.Description,
		"version":            workflow.Version,
		"enabled":            workflow.Enabled,
		"steps":              string(steps),
		"max_execution_time": workflow.MaxExecutionTime,
		"updated_at":         now,
	}

	result := r.db.WithContext(ctx).
		Model(&model.Workflow{}).
		Where("id = ?", workflow.ID).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("update workflow %q: %w", workflow.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("update workflow %q: %w", workflow.ID, ErrNotFound)
	}
	workflow.UpdatedAt = now
	return nil
}

// Delete removes a workflow by ID.
func (r *WorkflowRepository) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("workflow ID is required")
	}

	result := r.db.WithContext(ctx).Where("id = ?", id).Delete(&model.Workflow{})
	if result.Error != nil {
		return fmt.Errorf("delete workflow %q: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("delete workflow %q: %w", id, ErrNotFound)
	}
	return nil
}
