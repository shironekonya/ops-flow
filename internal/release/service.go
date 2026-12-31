package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/store"
	"ops-platform/internal/task"
)

// Submitter enqueues a task ID; *worker.Pool satisfies it.
type Submitter interface {
	Submit(id string) bool
}

// Service creates releases and advances their steps one by one.
type Service struct {
	store    store.Store
	pool     Submitter
	registry *executor.Registry
	log      *slog.Logger

	poll    time.Duration
	maxWait time.Duration
}

// NewService wires the orchestrator. poll is the child task poll interval, maxWait
// bounds how long one child task may take before the release gives up on it.
func NewService(st store.Store, pool Submitter, registry *executor.Registry, poll, maxWait time.Duration, log *slog.Logger) (*Service, error) {
	if st == nil {
		return nil, errors.New("create release service: store is nil")
	}
	if pool == nil {
		return nil, errors.New("create release service: pool is nil")
	}
	if registry == nil {
		return nil, errors.New("create release service: registry is nil")
	}
	if poll <= 0 {
		poll = time.Second
	}
	if maxWait <= 0 {
		maxWait = 10 * time.Minute
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: st, pool: pool, registry: registry, log: log, poll: poll, maxWait: maxWait}, nil
}

// Create validates the definition, persists the release and starts executing it.
func (s *Service) Create(ctx context.Context, name string, steps, rollback []StepSpec) (*Release, error) {
	if len(steps) == 0 {
		return nil, fmt.Errorf("%w: steps must not be empty", ErrInvalid)
	}
	for i, step := range steps {
		if err := s.validateStep(step); err != nil {
			return nil, fmt.Errorf("%w: step %d: %v", ErrInvalid, i+1, err)
		}
	}
	for i, step := range rollback {
		if err := s.validateStep(step); err != nil {
			return nil, fmt.Errorf("%w: rollback step %d: %v", ErrInvalid, i+1, err)
		}
	}

	id, err := NewID()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		name = "release"
	}

	rel := &Release{
		ID:        id,
		Name:      strings.TrimSpace(name),
		Status:    StatusPending,
		Steps:     steps,
		Rollback:  rollback,
		CreatedAt: time.Now().UTC(),
	}
	record, err := toRecord(rel)
	if err != nil {
		return nil, err
	}
	if err := s.store.CreateRelease(ctx, record); err != nil {
		return nil, err
	}

	// 编排与请求生命周期解耦，请求返回后仍继续推进。
	go s.run(context.Background(), rel)
	s.log.Info("release created", "release_id", rel.ID, "steps", len(steps), "rollback_steps", len(rollback))
	return rel, nil
}

// Get returns a release together with its child tasks.
func (s *Service) Get(ctx context.Context, id string) (*Release, []*task.Task, error) {
	record, err := s.store.GetRelease(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	rel, err := fromRecord(record)
	if err != nil {
		return nil, nil, err
	}
	children, err := s.store.ListReleaseTasks(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return rel, children, nil
}

// List returns releases newest first, optionally filtered by status.
func (s *Service) List(ctx context.Context, status Status, limit int) ([]*Release, error) {
	records, err := s.store.ListReleases(ctx, store.ReleaseFilter{Status: string(status), Limit: limit})
	if err != nil {
		return nil, err
	}

	out := make([]*Release, 0, len(records))
	for _, record := range records {
		rel, err := fromRecord(record)
		if err != nil {
			return nil, err
		}
		out = append(out, rel)
	}
	return out, nil
}

func (s *Service) validateStep(step StepSpec) error {
	if strings.TrimSpace(step.Type) == "" {
		return errors.New("type is required")
	}
	if _, ok := s.registry.Lookup(step.Type); !ok {
		return fmt.Errorf("unknown task type %q", step.Type)
	}
	return nil
}

func (s *Service) run(ctx context.Context, rel *Release) {
	startedAt := time.Now().UTC()
	rel.StartedAt = &startedAt
	rel.Status = StatusRunning
	s.persist(ctx, rel)

	cause := s.runSteps(ctx, rel)
	if cause == nil {
		rel.Status = StatusSuccess
		finishedAt := time.Now().UTC()
		rel.FinishedAt = &finishedAt
		s.persist(ctx, rel)
		s.log.Info("release succeeded", "release_id", rel.ID, "steps", len(rel.Steps))
		return
	}

	rel.Error = cause.Error()
	rel.Status = StatusRollingBack
	s.persist(ctx, rel)
	s.log.Warn("release failed, rolling back", "release_id", rel.ID, "error", cause.Error())

	finishedAt := time.Now().UTC()
	performed, rbErr := s.rollback(ctx, rel)
	if rbErr != nil {
		rel.Status = StatusRollbackFailed
		rel.Error = cause.Error() + "; rollback: " + rbErr.Error()
		rel.FinishedAt = &finishedAt
		s.persist(ctx, rel)
		s.log.Error("release rollback failed", "release_id", rel.ID, "error", rbErr)
		return
	}

	rel.FinishedAt = &finishedAt
	if !performed {
		// 没有可回滚的步骤，保持 failed，避免把“什么都没做”说成已回滚。
		rel.Status = StatusFailed
		s.persist(ctx, rel)
		s.log.Warn("release failed, nothing to roll back", "release_id", rel.ID)
		return
	}
	rel.Status = StatusRolledBack
	s.persist(ctx, rel)
	s.log.Info("release rolled back", "release_id", rel.ID)
}

func (s *Service) runSteps(ctx context.Context, rel *Release) error {
	for i, step := range rel.Steps {
		child, err := s.createChild(ctx, rel, "step", i, step)
		if err != nil {
			return fmt.Errorf("step %d (%s) create task: %w", i+1, step.Type, err)
		}
		if !s.pool.Submit(child.ID) {
			_ = s.store.Fail(ctx, child.ID, "rejected: task queue is full", time.Now().UTC())
			return fmt.Errorf("step %d (%s) rejected: task queue is full", i+1, step.Type)
		}

		final, err := s.waitTerminal(ctx, child.ID)
		if err != nil {
			return fmt.Errorf("step %d (%s): %w", i+1, step.Type, err)
		}
		if final.Status != task.StatusSuccess {
			return fmt.Errorf("step %d (%s) failed: %s", i+1, step.Type,
				firstNonEmpty(final.Error, "task "+final.ID+" ended as "+string(final.Status)))
		}
	}
	return nil
}

// rollback runs explicit rollback steps when given, otherwise undoes every successful
// k8s_deploy step in reverse order using the previous image recorded by the handler.
// The boolean reports whether any rollback step was actually executed.
func (s *Service) rollback(ctx context.Context, rel *Release) (bool, error) {
	specs := rel.Rollback
	if len(specs) == 0 {
		auto, err := s.autoRollback(ctx, rel)
		if err != nil {
			return false, err
		}
		specs = auto
	}
	if len(specs) == 0 {
		s.log.Info("release has nothing to roll back", "release_id", rel.ID)
		return false, nil
	}

	for i, step := range specs {
		child, err := s.createChild(ctx, rel, "rollback", i, step)
		if err != nil {
			return i > 0, fmt.Errorf("rollback step %d create task: %w", i+1, err)
		}
		if !s.pool.Submit(child.ID) {
			_ = s.store.Fail(ctx, child.ID, "rejected: task queue is full", time.Now().UTC())
			return i > 0, fmt.Errorf("rollback step %d rejected: task queue is full", i+1)
		}

		final, err := s.waitTerminal(ctx, child.ID)
		if err != nil {
			return i > 0, fmt.Errorf("rollback step %d: %w", i+1, err)
		}
		if final.Status != task.StatusSuccess {
			return i > 0, fmt.Errorf("rollback step %d failed: %s", i+1,
				firstNonEmpty(final.Error, "task "+final.ID+" ended as "+string(final.Status)))
		}
	}
	return true, nil
}

func (s *Service) autoRollback(ctx context.Context, rel *Release) ([]StepSpec, error) {
	children, err := s.store.ListReleaseTasks(ctx, rel.ID)
	if err != nil {
		return nil, err
	}

	var specs []StepSpec
	for i := len(children) - 1; i >= 0; i-- {
		child := children[i]
		if child.ReleaseKind != "step" || child.Type != "k8s_deploy" || child.Status != task.StatusSuccess {
			continue
		}
		previous := child.Result["previous_image"]
		if previous == "" {
			return nil, fmt.Errorf("task %s has no previous_image, cannot build an automatic rollback", child.ID)
		}

		params := map[string]string{
			"namespace":  child.Params["namespace"],
			"deployment": child.Params["deployment"],
			"image":      previous,
		}
		for _, key := range []string{"container", "timeout", "poll"} {
			if v := child.Params[key]; v != "" {
				params[key] = v
			}
		}
		specs = append(specs, StepSpec{
			Name:   "rollback " + child.Params["deployment"] + " to " + previous,
			Type:   "k8s_deploy",
			Params: params,
		})
	}
	return specs, nil
}

func (s *Service) createChild(ctx context.Context, rel *Release, kind string, position int, step StepSpec) (*task.Task, error) {
	id, err := task.NewID()
	if err != nil {
		return nil, err
	}

	name := step.Name
	if name == "" {
		name = fmt.Sprintf("%s %d %s", rel.Name, position+1, step.Type)
	}
	child := &task.Task{
		ID:              id,
		Name:            name,
		Type:            step.Type,
		Command:         step.Command,
		Args:            step.Args,
		Params:          step.Params,
		Status:          task.StatusPending,
		CreatedAt:       time.Now().UTC(),
		ReleaseID:       rel.ID,
		ReleaseKind:     kind,
		ReleasePosition: position,
	}
	if child.Args == nil {
		child.Args = []string{}
	}
	if child.Params == nil {
		child.Params = map[string]string{}
	}
	if err := child.Validate(); err != nil {
		return nil, err
	}
	if err := s.store.Create(ctx, child); err != nil {
		return nil, err
	}
	return child, nil
}

func (s *Service) waitTerminal(ctx context.Context, id string) (*task.Task, error) {
	deadline := time.Now().Add(s.maxWait)
	for {
		child, err := s.store.Get(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("read task %s: %w", id, err)
		}
		if child.Status == task.StatusSuccess || child.Status == task.StatusFailed {
			return child, nil
		}
		if time.Now().After(deadline) {
			return child, fmt.Errorf("task %s did not finish within %s", id, s.maxWait)
		}
		select {
		case <-ctx.Done():
			return child, ctx.Err()
		case <-time.After(s.poll):
		}
	}
}

func (s *Service) persist(ctx context.Context, rel *Release) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	update := store.ReleaseUpdate{
		ID:         rel.ID,
		Status:     string(rel.Status),
		Error:      rel.Error,
		StartedAt:  rel.StartedAt,
		FinishedAt: rel.FinishedAt,
	}
	if err := s.store.UpdateRelease(writeCtx, update); err != nil {
		s.log.Error("persist release failed", "release_id", rel.ID, "status", rel.Status, "error", err)
	}
}

func toRecord(rel *Release) (store.ReleaseRecord, error) {
	steps, err := json.Marshal(rel.Steps)
	if err != nil {
		return store.ReleaseRecord{}, fmt.Errorf("marshal steps: %w", err)
	}
	rollback, err := json.Marshal(rel.Rollback)
	if err != nil {
		return store.ReleaseRecord{}, fmt.Errorf("marshal rollback: %w", err)
	}
	if rel.Rollback == nil {
		rollback = []byte("[]")
	}
	return store.ReleaseRecord{
		ID:        rel.ID,
		Name:      rel.Name,
		Status:    string(rel.Status),
		Steps:     steps,
		Rollback:  rollback,
		Error:     rel.Error,
		CreatedAt: rel.CreatedAt,
	}, nil
}

func fromRecord(record store.ReleaseRecord) (*Release, error) {
	rel := &Release{
		ID:         record.ID,
		Name:       record.Name,
		Status:     Status(record.Status),
		Error:      record.Error,
		CreatedAt:  record.CreatedAt,
		StartedAt:  record.StartedAt,
		FinishedAt: record.FinishedAt,
	}
	if len(record.Steps) > 0 {
		if err := json.Unmarshal(record.Steps, &rel.Steps); err != nil {
			return nil, fmt.Errorf("unmarshal steps: %w", err)
		}
	}
	if len(record.Rollback) > 0 {
		if err := json.Unmarshal(record.Rollback, &rel.Rollback); err != nil {
			return nil, fmt.Errorf("unmarshal rollback: %w", err)
		}
	}
	return rel, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
