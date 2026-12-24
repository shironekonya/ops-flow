package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"opsflow/internal/model"
)

// StepRunRepository provides CRUD access to step runs.
type StepRunRepository struct {
	db *gorm.DB
}

// NewStepRunRepository creates a StepRunRepository.
func NewStepRunRepository(db *gorm.DB) (*StepRunRepository, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	return &StepRunRepository{db: db}, nil
}

// Create inserts a step run. Callers must provide StepRun.ID, RunID, and StepID.
func (r *StepRunRepository) Create(ctx context.Context, stepRun *model.StepRun) error {
	if stepRun == nil {
		return errors.New("step run is nil")
	}
	if strings.TrimSpace(stepRun.ID) == "" {
		return errors.New("StepRun.ID is required")
	}
	if strings.TrimSpace(stepRun.RunID) == "" {
		return errors.New("StepRun.RunID is required")
	}
	if strings.TrimSpace(stepRun.StepID) == "" {
		return errors.New("StepRun.StepID is required")
	}
	if !stepRun.Status.IsValid() {
		return fmt.Errorf("invalid status %q", stepRun.Status)
	}

	if err := r.db.WithContext(ctx).Create(stepRun).Error; err != nil {
		return fmt.Errorf("create step run %q: %w", stepRun.ID, err)
	}
	return nil
}

// GetByID returns the step run with the given ID.
func (r *StepRunRepository) GetByID(ctx context.Context, id string) (*model.StepRun, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("step run ID is required")
	}

	var stepRun model.StepRun
	err := r.db.WithContext(ctx).Where("id = ?", id).First(&stepRun).Error
	if err != nil {
		return nil, fmt.Errorf("get step run %q: %w", id, mapGORMError(err))
	}
	return &stepRun, nil
}

// ListByRunID returns all step runs of a workflow run.
func (r *StepRunRepository) ListByRunID(ctx context.Context, runID string) ([]model.StepRun, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, errors.New("run ID is required")
	}

	var stepRuns []model.StepRun
	err := r.db.WithContext(ctx).Where("run_id = ?", runID).Find(&stepRuns).Error
	if err != nil {
		return nil, fmt.Errorf("list step runs for %q: %w", runID, err)
	}
	return stepRuns, nil
}

// Update replaces the mutable fields of a step run.
func (r *StepRunRepository) Update(ctx context.Context, stepRun *model.StepRun) error {
	if stepRun == nil {
		return errors.New("step run is nil")
	}
	if strings.TrimSpace(stepRun.ID) == "" {
		return errors.New("StepRun.ID is required")
	}
	if !stepRun.Status.IsValid() {
		return fmt.Errorf("invalid status %q", stepRun.Status)
	}

	input, err := json.Marshal(stepRun.Input)
	if err != nil {
		return fmt.Errorf("marshal step run input: %w", err)
	}
	output, err := json.Marshal(stepRun.Output)
	if err != nil {
		return fmt.Errorf("marshal step run output: %w", err)
	}

	updates := map[string]any{
		"status":      stepRun.Status,
		"input":       string(input),
		"output":      string(output),
		"error":       stepRun.Error,
		"attempts":    stepRun.Attempts,
		"started_at":  stepRun.StartedAt,
		"finished_at": stepRun.FinishedAt,
	}
	result := r.db.WithContext(ctx).
		Model(&model.StepRun{}).
		Where("id = ?", stepRun.ID).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("update step run %q: %w", stepRun.ID, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("update step run %q: %w", stepRun.ID, ErrNotFound)
	}
	return nil
}

// Delete removes a step run by ID.
func (r *StepRunRepository) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("step run ID is required")
	}

	result := r.db.WithContext(ctx).Where("id = ?", id).Delete(&model.StepRun{})
	if result.Error != nil {
		return fmt.Errorf("delete step run %q: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("delete step run %q: %w", id, ErrNotFound)
	}
	return nil
}
