package release

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/repository"
	"opsflow/internal/worker"
)

// WorkflowStore reads workflow definitions. *repository.WorkflowRepository satisfies it.
type WorkflowStore interface {
	GetByID(ctx context.Context, id string) (*model.Workflow, error)
}

// Runner submits asynchronous workflow runs. *worker.Worker satisfies it.
type Runner interface {
	Submit(ctx context.Context, req worker.SubmitRequest) (string, error)
}

// EventStore claims and manages release events for idempotency.
// *repository.ReleaseEventRepository satisfies it.
type EventStore interface {
	Claim(ctx context.Context, event *model.ReleaseEvent) error
	Update(ctx context.Context, event *model.ReleaseEvent) error
	Delete(ctx context.Context, key string) error
}

// Result describes the outcome of handling a release webhook.
type Result struct {
	Triggered  bool   `json:"triggered"`
	Duplicate  bool   `json:"duplicate"`
	WorkflowID string `json:"workflow_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	DedupKey   string `json:"dedup_key,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Config configures the release trigger.
type Config struct {
	WorkflowID      string
	JobWorkflows    map[string]string
	TriggerOnStatus string
	Logger          *slog.Logger
}

func (c Config) withDefaults() Config {
	if strings.TrimSpace(c.TriggerOnStatus) == "" {
		c.TriggerOnStatus = "SUCCESS"
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
	return c
}

// Trigger associates Jenkins publish events with workflows and submits their
// runs once per build. It never triggers Jenkins builds or uses a message bus.
type Trigger struct {
	cfg       Config
	workflows WorkflowStore
	runner    Runner
	events    EventStore
}

// NewTrigger creates a Trigger. All dependencies are required.
func NewTrigger(cfg Config, workflows WorkflowStore, runner Runner, events EventStore) (*Trigger, error) {
	if workflows == nil || runner == nil || events == nil {
		return nil, errors.New("release trigger requires workflow store, runner and event store")
	}
	cfg = cfg.withDefaults()
	return &Trigger{cfg: cfg, workflows: workflows, runner: runner, events: events}, nil
}

// WorkflowIDFor resolves the workflow associated with a job name.
func (t *Trigger) WorkflowIDFor(job string) string {
	if id := strings.TrimSpace(t.cfg.JobWorkflows[job]); id != "" {
		return id
	}
	return strings.TrimSpace(t.cfg.WorkflowID)
}

// Handle processes a parsed release event idempotently.
func (t *Trigger) Handle(ctx context.Context, event *model.ReleaseEvent) (Result, error) {
	if event == nil {
		return Result{}, errors.New("release event is nil")
	}
	if event.DedupKey == "" {
		event.DedupKey = model.ReleaseDedupKey(event.JobName, event.BuildNumber)
	}
	wantStatus := strings.TrimSpace(t.cfg.TriggerOnStatus)
	if !strings.EqualFold(strings.TrimSpace(event.Status), wantStatus) {
		return Result{
			DedupKey: event.DedupKey,
			Reason:   "build status does not match trigger condition",
		}, nil
	}
	workflowID := t.WorkflowIDFor(event.JobName)
	if workflowID == "" {
		return Result{
			DedupKey: event.DedupKey,
			Reason:   "no workflow associated with job",
		}, nil
	}

	// Claim before any side effect so concurrent webhooks for one build are
	// serialized by the unique dedup key.
	if err := t.events.Claim(ctx, event); err != nil {
		if errors.Is(err, repository.ErrDuplicateEvent) {
			return Result{DedupKey: event.DedupKey, Duplicate: true, WorkflowID: workflowID}, nil
		}
		return Result{}, fmt.Errorf("claim release event %q: %w", event.DedupKey, err)
	}

	wf, err := t.workflows.GetByID(ctx, workflowID)
	if err != nil {
		t.rollback(ctx, event)
		return Result{}, fmt.Errorf("get workflow %q: %w", workflowID, err)
	}
	if !wf.Enabled {
		t.rollback(ctx, event)
		return Result{DedupKey: event.DedupKey, Reason: "workflow is disabled"}, nil
	}

	runID, err := t.runner.Submit(ctx, worker.SubmitRequest{
		WorkflowID:       wf.ID,
		Steps:            wf.Steps,
		Input:            event.Input(),
		MaxExecutionTime: wf.MaxExecutionTime,
	})
	if err != nil {
		t.rollback(ctx, event)
		return Result{}, fmt.Errorf("submit workflow run for %q: %w", event.DedupKey, err)
	}

	event.WorkflowID = wf.ID
	event.RunID = runID
	if err := t.events.Update(ctx, event); err != nil {
		t.cfg.Logger.Error("update release event association", "dedup_key", event.DedupKey, "error", err)
		return Result{}, fmt.Errorf("update release event %q: %w", event.DedupKey, err)
	}
	t.cfg.Logger.Info("triggered workflow from release event",
		"dedup_key", event.DedupKey,
		"workflow_id", wf.ID,
		"run_id", runID,
		"application", event.Application,
		"environment", event.Environment,
	)
	return Result{
		Triggered:  true,
		WorkflowID: wf.ID,
		RunID:      runID,
		DedupKey:   event.DedupKey,
	}, nil
}

func (t *Trigger) rollback(ctx context.Context, event *model.ReleaseEvent) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := t.events.Delete(rollbackCtx, event.DedupKey); err != nil {
		t.cfg.Logger.Error("rollback release event claim", "dedup_key", event.DedupKey, "error", err)
	}
}
