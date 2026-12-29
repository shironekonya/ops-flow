package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"opsflow/internal/model"
)

// HealthReportRepository provides persistence for workflow health reports.
type HealthReportRepository struct {
	db *gorm.DB
}

// NewHealthReportRepository creates a HealthReportRepository.
func NewHealthReportRepository(db *gorm.DB) (*HealthReportRepository, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	return &HealthReportRepository{db: db}, nil
}

// Save inserts or replaces the health report of a run. Saving is idempotent so
// a retried report generation never fails on the primary key.
func (r *HealthReportRepository) Save(ctx context.Context, report *model.HealthReport) error {
	if report == nil {
		return errors.New("health report is nil")
	}
	if strings.TrimSpace(report.RunID) == "" {
		return errors.New("HealthReport.RunID is required")
	}
	if strings.TrimSpace(report.WorkflowID) == "" {
		return errors.New("HealthReport.WorkflowID is required")
	}
	if report.Result != "passed" && report.Result != "failed" {
		return fmt.Errorf("invalid report result %q", report.Result)
	}
	if len(report.Report) == 0 {
		return errors.New("HealthReport.Report is required")
	}
	if report.CreatedAt.IsZero() {
		report.CreatedAt = time.Now().UTC()
	}

	err := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "run_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"workflow_id", "result", "healthy", "report", "created_at",
			}),
		}).
		Create(report).Error
	if err != nil {
		return fmt.Errorf("save health report for run %q: %w", report.RunID, err)
	}
	return nil
}

// GetByRunID returns the health report of a run, or ErrNotFound.
func (r *HealthReportRepository) GetByRunID(ctx context.Context, runID string) (*model.HealthReport, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, errors.New("run ID is required")
	}
	var report model.HealthReport
	if err := r.db.WithContext(ctx).Where("run_id = ?", runID).First(&report).Error; err != nil {
		return nil, fmt.Errorf("get health report for run %q: %w", runID, mapGORMError(err))
	}
	return &report, nil
}
