package release_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/release"
	"ops-platform/internal/store/storetest"
	"ops-platform/internal/task"
	"ops-platform/internal/worker"
)

type staticHandler struct {
	typ string
	out executor.Outcome
}

func (h staticHandler) Type() string { return h.typ }

func (h staticHandler) Execute(context.Context, *task.Task) executor.Outcome { return h.out }

// deployHandler records the previous image so auto rollback can use it.
type deployHandler struct{}

func (deployHandler) Type() string { return "k8s_deploy" }

func (deployHandler) Execute(_ context.Context, t *task.Task) executor.Outcome {
	if t.Params["image"] == "broken" {
		return executor.Outcome{ExitCode: 1, Error: "rollout failed"}
	}
	return executor.Outcome{
		ExitCode: 0,
		Log:      "deployed " + t.Params["image"] + "\n",
		Data:     map[string]string{"previous_image": "nginx:old"},
	}
}

func newHarness(t *testing.T) (*storetest.Fake, *release.Service) {
	t.Helper()
	st := storetest.NewFake()
	reg := executor.NewRegistry()
	for _, h := range []executor.Handler{
		staticHandler{typ: "step_ok", out: executor.Outcome{ExitCode: 0, Log: "ok\n"}},
		staticHandler{typ: "step_fail", out: executor.Outcome{ExitCode: 1, Error: "boom"}},
		deployHandler{},
	} {
		if err := reg.Register(h); err != nil {
			t.Fatalf("register %s: %v", h.Type(), err)
		}
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := worker.New(st, reg, 2, 32, logger)
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	pool.Start()
	t.Cleanup(func() {
		pool.Close()
		pool.Wait()
	})

	svc, err := release.NewService(st, pool, reg, 5*time.Millisecond, 5*time.Second, logger)
	if err != nil {
		t.Fatalf("new release service: %v", err)
	}
	return st, svc
}

func waitTerminal(t *testing.T, svc *release.Service, id string) (*release.Release, []*task.Task) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rel, children, err := svc.Get(context.Background(), id)
		if err != nil {
			t.Fatalf("get release: %v", err)
		}
		switch rel.Status {
		case release.StatusSuccess, release.StatusFailed, release.StatusRolledBack, release.StatusRollbackFailed:
			return rel, children
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("release %s did not reach a terminal status", id)
	return nil, nil
}

func TestReleaseRunsStepsInOrder(t *testing.T) {
	_, svc := newHarness(t)

	rel, err := svc.Create(context.Background(), "demo", []release.StepSpec{
		{Type: "step_ok", Command: "first"},
		{Type: "step_ok", Command: "second"},
	}, nil)
	if err != nil {
		t.Fatalf("create release: %v", err)
	}

	final, children := waitTerminal(t, svc, rel.ID)
	if final.Status != release.StatusSuccess {
		t.Fatalf("status = %q, want success (error: %s)", final.Status, final.Error)
	}
	if final.StartedAt == nil || final.FinishedAt == nil {
		t.Fatalf("timestamps missing: %+v", final)
	}
	if len(children) != 2 {
		t.Fatalf("children = %d, want 2", len(children))
	}
	for i, child := range children {
		if child.Status != task.StatusSuccess {
			t.Fatalf("child %d status = %q", i, child.Status)
		}
		if child.ReleaseID != rel.ID || child.ReleaseKind != "step" || child.ReleasePosition != i {
			t.Fatalf("child %d linkage wrong: %+v", i, child)
		}
	}
}

func TestReleaseStopsAtFirstFailure(t *testing.T) {
	_, svc := newHarness(t)

	rel, err := svc.Create(context.Background(), "demo", []release.StepSpec{
		{Type: "step_ok", Command: "first"},
		{Type: "step_fail", Command: "second"},
		{Type: "step_ok", Command: "third"},
	}, nil)
	if err != nil {
		t.Fatalf("create release: %v", err)
	}

	final, children := waitTerminal(t, svc, rel.ID)
	if final.Status != release.StatusFailed {
		t.Fatalf("status = %q, want failed", final.Status)
	}
	if !contains(final.Error, "step 2") || !contains(final.Error, "boom") {
		t.Fatalf("error should point at the failing step: %q", final.Error)
	}
	if len(children) != 2 {
		t.Fatalf("children = %d, want 2 (the third step must not be created)", len(children))
	}
}

func TestReleaseAutoRollbackOnFailure(t *testing.T) {
	_, svc := newHarness(t)

	rel, err := svc.Create(context.Background(), "demo", []release.StepSpec{
		{Type: "k8s_deploy", Params: map[string]string{"namespace": "ns", "deployment": "app", "image": "nginx:new"}},
		{Type: "step_fail", Command: "verify"},
	}, nil)
	if err != nil {
		t.Fatalf("create release: %v", err)
	}

	final, children := waitTerminal(t, svc, rel.ID)
	if final.Status != release.StatusRolledBack {
		t.Fatalf("status = %q, want rolled_back (error: %s)", final.Status, final.Error)
	}

	var rollbacks []*task.Task
	for _, child := range children {
		if child.ReleaseKind == "rollback" {
			rollbacks = append(rollbacks, child)
		}
	}
	if len(rollbacks) != 1 {
		t.Fatalf("rollback tasks = %d, want 1", len(rollbacks))
	}
	if rollbacks[0].Status != task.StatusSuccess {
		t.Fatalf("rollback task status = %q", rollbacks[0].Status)
	}
	if got := rollbacks[0].Params["image"]; got != "nginx:old" {
		t.Fatalf("rollback image = %q, want the previous image", got)
	}
	if rollbacks[0].Params["deployment"] != "app" || rollbacks[0].Params["namespace"] != "ns" {
		t.Fatalf("rollback params lost: %+v", rollbacks[0].Params)
	}
}

func TestReleaseExplicitRollbackFailure(t *testing.T) {
	_, svc := newHarness(t)

	rel, err := svc.Create(context.Background(), "demo",
		[]release.StepSpec{
			{Type: "k8s_deploy", Params: map[string]string{"namespace": "ns", "deployment": "app", "image": "nginx:new"}},
			{Type: "step_fail", Command: "verify"},
		},
		[]release.StepSpec{{Type: "step_fail", Command: "undo"}},
	)
	if err != nil {
		t.Fatalf("create release: %v", err)
	}

	final, children := waitTerminal(t, svc, rel.ID)
	if final.Status != release.StatusRollbackFailed {
		t.Fatalf("status = %q, want rollback_failed", final.Status)
	}
	if !contains(final.Error, "rollback") {
		t.Fatalf("error should mention rollback: %q", final.Error)
	}

	var rollbacks []*task.Task
	for _, child := range children {
		if child.ReleaseKind == "rollback" {
			rollbacks = append(rollbacks, child)
		}
	}
	if len(rollbacks) != 1 {
		t.Fatalf("explicit rollback should win, got %d rollback tasks", len(rollbacks))
	}
	if rollbacks[0].Type != "step_fail" {
		t.Fatalf("rollback type = %q, want step_fail", rollbacks[0].Type)
	}
}

func TestReleaseRejectsInvalidDefinition(t *testing.T) {
	_, svc := newHarness(t)
	ctx := context.Background()

	if _, err := svc.Create(ctx, "demo", nil, nil); !errors.Is(err, release.ErrInvalid) {
		t.Fatalf("empty steps err = %v, want ErrInvalid", err)
	}
	if _, err := svc.Create(ctx, "demo", []release.StepSpec{{Type: "no_such_type"}}, nil); !errors.Is(err, release.ErrInvalid) {
		t.Fatalf("unknown type err = %v, want ErrInvalid", err)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 || indexOf(s, substr) >= 0)
}

func indexOf(s, substr string) int {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}
