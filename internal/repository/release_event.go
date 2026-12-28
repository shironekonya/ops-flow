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

// ErrDuplicateEvent is returned when a release event's dedup key already exists.
var ErrDuplicateEvent = errors.New("release event already claimed")

// ReleaseEventRepository provides persistence for Jenkins publish events.
type ReleaseEventRepository struct {
	db *gorm.DB
}

// NewReleaseEventRepository creates a ReleaseEventRepository.
func NewReleaseEventRepository(db *gorm.DB) (*ReleaseEventRepository, error) {
	if db == nil {
		return nil, errors.New("db is nil")
	}
	return &ReleaseEventRepository{db: db}, nil
}

// Claim atomically inserts an event if its dedup key does not yet exist.
// It returns ErrDuplicateEvent when the key was already claimed.
func (r *ReleaseEventRepository) Claim(ctx context.Context, event *model.ReleaseEvent) error {
	if event == nil {
		return errors.New("event is nil")
	}
	if strings.TrimSpace(event.DedupKey) == "" {
		return errors.New("event.DedupKey is required")
	}
	if event.CreatedAt.IsZero() {
		event.CreatedAt = time.Now().UTC()
	}
	result := r.db.WithContext(ctx).
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(event)
	if result.Error != nil {
		return fmt.Errorf("claim release event %q: %w", event.DedupKey, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrDuplicateEvent
	}
	return nil
}

// GetByDedupKey returns the event with the given dedup key.
func (r *ReleaseEventRepository) GetByDedupKey(ctx context.Context, key string) (*model.ReleaseEvent, error) {
	if strings.TrimSpace(key) == "" {
		return nil, errors.New("dedup key is required")
	}
	var event model.ReleaseEvent
	if err := r.db.WithContext(ctx).Where("dedup_key = ?", key).First(&event).Error; err != nil {
		return nil, fmt.Errorf("get release event %q: %w", key, mapGORMError(err))
	}
	return &event, nil
}

// Update persists the workflow and run association on a claimed event.
func (r *ReleaseEventRepository) Update(ctx context.Context, event *model.ReleaseEvent) error {
	if event == nil {
		return errors.New("event is nil")
	}
	result := r.db.WithContext(ctx).Model(&model.ReleaseEvent{}).
		Where("dedup_key = ?", event.DedupKey).
		Updates(map[string]any{
			"workflow_id": event.WorkflowID,
			"run_id":      event.RunID,
		})
	if result.Error != nil {
		return fmt.Errorf("update release event %q: %w", event.DedupKey, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("update release event %q: %w", event.DedupKey, ErrNotFound)
	}
	return nil
}

// Delete removes a claimed event, used to roll back a failed trigger so the
// webhook can be retried.
func (r *ReleaseEventRepository) Delete(ctx context.Context, key string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("dedup key is required")
	}
	result := r.db.WithContext(ctx).Where("dedup_key = ?", key).Delete(&model.ReleaseEvent{})
	if result.Error != nil {
		return fmt.Errorf("delete release event %q: %w", key, result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("delete release event %q: %w", key, ErrNotFound)
	}
	return nil
}
