package report

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"opsflow/internal/model"
)

// RunGetter loads a workflow run.
type RunGetter interface {
	GetByID(ctx context.Context, id string) (*model.WorkflowRun, error)
}

// StepLister lists the step runs of a workflow run.
type StepLister interface {
	ListByRunID(ctx context.Context, runID string) ([]model.StepRun, error)
}

// Store persists health reports.
type Store interface {
	Save(ctx context.Context, report *model.HealthReport) error
}

// Notifier delivers a health report to third-party channels. Implementations
// must not modify the report and should return quickly; delivery failures are
// logged by the notifier itself.
type Notifier interface {
	Notify(ctx context.Context, report *Report)
}

// Service builds, persists and delivers the health report of finished runs.
// It implements the worker's RunObserver contract without importing worker.
type Service struct {
	runs     RunGetter
	steps    StepLister
	reports  Store
	notifier Notifier
	logger   *slog.Logger
	now      func() time.Time
	wg       sync.WaitGroup
}

// NewService creates a report Service. notifier may be nil to disable delivery
// while still persisting reports.
func NewService(runs RunGetter, steps StepLister, reports Store, notifier Notifier, logger *slog.Logger) (*Service, error) {
	if runs == nil {
		return nil, errors.New("run getter is nil")
	}
	if steps == nil {
		return nil, errors.New("step lister is nil")
	}
	if reports == nil {
		return nil, errors.New("report store is nil")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		runs:     runs,
		steps:    steps,
		reports:  reports,
		notifier: notifier,
		logger:   logger,
		now:      func() time.Time { return time.Now().UTC() },
	}, nil
}

// RunFinished builds and persists the report of a terminal run, then delivers
// it asynchronously. Non-terminal runs are ignored. Persistence or delivery
// failures are logged and never change the run status.
func (s *Service) RunFinished(ctx context.Context, runID string) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}

	run, err := s.runs.GetByID(ctx, runID)
	if err != nil {
		s.logger.Error("load run for health report", "run_id", runID, "error", err)
		return
	}
	if !isTerminal(run.Status) {
		return
	}
	steps, err := s.steps.ListByRunID(ctx, runID)
	if err != nil {
		s.logger.Error("list steps for health report", "run_id", runID, "error", err)
		return
	}
	rep := Build(run, steps, s.now())
	if rep == nil {
		return
	}

	stored, err := toStoredReport(rep)
	if err != nil {
		s.logger.Error("encode health report", "run_id", runID, "error", err)
	} else if err := s.reports.Save(ctx, stored); err != nil {
		s.logger.Error("persist health report", "run_id", runID, "error", err)
	} else {
		s.logger.Info("health report generated",
			"run_id", rep.RunID,
			"workflow_id", rep.WorkflowID,
			"result", rep.Result,
			"reasons", len(rep.Reasons),
		)
	}

	if s.notifier == nil {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.Error("notify health report panic", "run_id", rep.RunID, "panic", recovered)
			}
		}()
		s.notifier.Notify(context.Background(), rep)
	}()
}

// Wait blocks until in-flight asynchronous notifications finish. It is used by
// tests and graceful shutdown.
func (s *Service) Wait() {
	if s != nil {
		s.wg.Wait()
	}
}

func isTerminal(status model.Status) bool {
	switch status {
	case model.StatusSuccess, model.StatusFailed, model.StatusCancelled:
		return true
	default:
		return false
	}
}

func toStoredReport(rep *Report) (*model.HealthReport, error) {
	raw, err := json.Marshal(rep)
	if err != nil {
		return nil, err
	}
	var document model.JSONObject
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	createdAt := rep.GeneratedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return &model.HealthReport{
		RunID:      rep.RunID,
		WorkflowID: rep.WorkflowID,
		Result:     rep.Result,
		Healthy:    rep.Healthy,
		Report:     document,
		CreatedAt:  createdAt,
	}, nil
}
