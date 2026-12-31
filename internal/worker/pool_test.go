package worker_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/store/storetest"
	"ops-platform/internal/task"
	"ops-platform/internal/worker"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// probeHandler records concurrency and can fail, panic or block on purpose.
type probeHandler struct {
	typ     string
	delay   time.Duration
	fail    bool
	panicOn bool

	mu       sync.Mutex
	running  int
	maxSeen  int
	executed int
}

func (h *probeHandler) Type() string { return h.typ }

func (h *probeHandler) Execute(_ context.Context, _ *task.Task) executor.Outcome {
	h.mu.Lock()
	h.running++
	h.executed++
	if h.running > h.maxSeen {
		h.maxSeen = h.running
	}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.running--
		h.mu.Unlock()
	}()

	if h.panicOn {
		panic("handler exploded")
	}
	if h.delay > 0 {
		time.Sleep(h.delay)
	}
	if h.fail {
		return executor.Outcome{ExitCode: 3, Log: "bad output", Error: "exit status 3"}
	}
	return executor.Outcome{ExitCode: 0, Log: "ok"}
}

func (h *probeHandler) stats() (max, executed int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.maxSeen, h.executed
}

// blockingHandler only returns once its context is cancelled.
type blockingHandler struct{ typ string }

func (h blockingHandler) Type() string { return h.typ }

func (h blockingHandler) Execute(ctx context.Context, _ *task.Task) executor.Outcome {
	<-ctx.Done()
	return executor.Outcome{ExitCode: -1, Error: "task canceled during shutdown"}
}

func newRegistry(t *testing.T, handlers ...executor.Handler) *executor.Registry {
	t.Helper()
	reg := executor.NewRegistry()
	for _, h := range handlers {
		if err := reg.Register(h); err != nil {
			t.Fatalf("register %s: %v", h.Type(), err)
		}
	}
	return reg
}

func seedTask(t *testing.T, st *storetest.Fake, id, typ string, createdAt time.Time) {
	t.Helper()
	tk := &task.Task{
		ID:        id,
		Name:      id,
		Type:      typ,
		Command:   "payload",
		Args:      []string{},
		Status:    task.StatusPending,
		CreatedAt: createdAt,
	}
	if err := st.Create(context.Background(), tk); err != nil {
		t.Fatalf("seed task %s: %v", id, err)
	}
}

func summary(t *testing.T, st *storetest.Fake, id string) task.Task {
	t.Helper()
	tk, ok := st.Snapshot(id)
	if !ok {
		t.Fatalf("task %s not found", id)
	}
	return tk
}

func TestNewRejectsInvalidArguments(t *testing.T) {
	reg := newRegistry(t)
	st := storetest.NewFake()

	if _, err := worker.New(nil, reg, 1, 1, discardLogger()); err == nil {
		t.Fatal("nil store should be rejected")
	}
	if _, err := worker.New(st, nil, 1, 1, discardLogger()); err == nil {
		t.Fatal("nil registry should be rejected")
	}
	if _, err := worker.New(st, reg, 0, 1, discardLogger()); err == nil {
		t.Fatal("zero workers should be rejected")
	}
	if _, err := worker.New(st, reg, 1, 0, discardLogger()); err == nil {
		t.Fatal("zero queue size should be rejected")
	}
}

func TestPoolConcurrencyIsBounded(t *testing.T) {
	st := storetest.NewFake()
	h := &probeHandler{typ: "probe", delay: 20 * time.Millisecond}
	pool, err := worker.New(st, newRegistry(t, h), 4, 100, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	ids := make([]string, 0, 50)
	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("task-%04d", i)
		seedTask(t, st, id, "probe", time.Now().Add(time.Duration(i)*time.Millisecond))
		ids = append(ids, id)
	}

	pool.Start()
	for _, id := range ids {
		if !pool.Submit(id) {
			t.Fatalf("submit %s rejected", id)
		}
	}
	pool.Close()
	pool.Wait()

	max, executed := h.stats()
	if max > 4 {
		t.Fatalf("concurrency %d exceeded the worker count 4", max)
	}
	if executed != 50 {
		t.Fatalf("executed %d tasks, want 50", executed)
	}
	for _, id := range ids {
		tk := summary(t, st, id)
		if tk.Status != task.StatusSuccess || tk.ExitCode != 0 || tk.Log != "ok" {
			t.Fatalf("task %s state wrong: %+v", id, tk)
		}
		if tk.StartedAt == nil || tk.FinishedAt == nil {
			t.Fatalf("task %s missing timestamps: %+v", id, tk)
		}
	}
}

func TestPoolSkipsTaskThatIsNotPending(t *testing.T) {
	st := storetest.NewFake()
	h := &probeHandler{typ: "probe"}
	pool, err := worker.New(st, newRegistry(t, h), 1, 4, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	seedTask(t, st, "task-claimed", "probe", time.Now())
	if claimed, ok, err := st.Claim(context.Background(), "task-claimed", time.Now()); err != nil || !ok {
		t.Fatalf("pre-claim failed: claimed=%v ok=%v err=%v", claimed, ok, err)
	}

	pool.Start()
	if !pool.Submit("task-claimed") {
		t.Fatal("submit rejected")
	}
	pool.Close()
	pool.Wait()

	if _, executed := h.stats(); executed != 0 {
		t.Fatalf("task executed %d times, want 0", executed)
	}
	tk := summary(t, st, "task-claimed")
	if tk.Status != task.StatusRunning {
		t.Fatalf("status = %q, want running", tk.Status)
	}
}

func TestPoolMarksFailureFromHandler(t *testing.T) {
	st := storetest.NewFake()
	h := &probeHandler{typ: "probe", fail: true}
	pool, err := worker.New(st, newRegistry(t, h), 1, 4, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	seedTask(t, st, "task-fail", "probe", time.Now())
	pool.Start()
	pool.Submit("task-fail")
	pool.Close()
	pool.Wait()

	tk := summary(t, st, "task-fail")
	if tk.Status != task.StatusFailed {
		t.Fatalf("status = %q, want failed", tk.Status)
	}
	if tk.ExitCode != 3 || tk.Error != "exit status 3" || tk.Log != "bad output" {
		t.Fatalf("unexpected terminal state: %+v", tk)
	}
	if tk.FinishedAt == nil {
		t.Fatal("finished_at not written")
	}
}

func TestPoolMarksUnknownTypeAsFailed(t *testing.T) {
	st := storetest.NewFake()
	pool, err := worker.New(st, newRegistry(t), 1, 4, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	seedTask(t, st, "task-unknown", "no_such_type", time.Now())
	pool.Start()
	pool.Submit("task-unknown")
	pool.Close()
	pool.Wait()

	tk := summary(t, st, "task-unknown")
	if tk.Status != task.StatusFailed {
		t.Fatalf("status = %q, want failed", tk.Status)
	}
	if !strings.Contains(tk.Error, "unknown task type") {
		t.Fatalf("unexpected error: %q", tk.Error)
	}
	if tk.ExitCode != -1 {
		t.Fatalf("exit code = %d, want -1", tk.ExitCode)
	}
}

func TestPoolRecoversFromHandlerPanic(t *testing.T) {
	st := storetest.NewFake()
	h := &probeHandler{typ: "probe", panicOn: true}
	pool, err := worker.New(st, newRegistry(t, h), 1, 4, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	seedTask(t, st, "task-panic", "probe", time.Now())
	seedTask(t, st, "task-after-panic", "probe", time.Now().Add(time.Millisecond))

	pool.Start()
	pool.Submit("task-panic")
	pool.Submit("task-after-panic")
	pool.Close()
	pool.Wait()

	tk := summary(t, st, "task-panic")
	if tk.Status != task.StatusFailed || !strings.Contains(tk.Error, "panicked") {
		t.Fatalf("panic not recorded as failure: %+v", tk)
	}
	after := summary(t, st, "task-after-panic")
	if after.Status != task.StatusFailed {
		t.Fatalf("worker died after the panic, status = %q", after.Status)
	}
}

func TestPoolSubmitRejectsWhenQueueIsFull(t *testing.T) {
	pool, err := worker.New(storetest.NewFake(), newRegistry(t), 1, 1, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	if !pool.Submit("first") {
		t.Fatal("first submit should be accepted")
	}
	if pool.Submit("second") {
		t.Fatal("second submit should be rejected while the queue is full")
	}

	pool.Close()
	if pool.Submit("third") {
		t.Fatal("submit after Close should be rejected")
	}
}

func TestPoolGracefulShutdownDrainsRunningTask(t *testing.T) {
	st := storetest.NewFake()
	h := &probeHandler{typ: "probe", delay: 100 * time.Millisecond}
	pool, err := worker.New(st, newRegistry(t, h), 1, 4, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	seedTask(t, st, "task-slow", "probe", time.Now())
	pool.Start()
	pool.Submit("task-slow")

	// Close right away: the running task must still finish.
	pool.Close()
	pool.Wait()

	tk := summary(t, st, "task-slow")
	if tk.Status != task.StatusSuccess {
		t.Fatalf("status = %q, want success", tk.Status)
	}
}

func TestPoolCancelAbortsRunningTask(t *testing.T) {
	st := storetest.NewFake()
	pool, err := worker.New(st, newRegistry(t, blockingHandler{typ: "block"}), 1, 4, discardLogger())
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}

	seedTask(t, st, "task-block", "block", time.Now())
	pool.Start()
	pool.Submit("task-block")

	deadline := time.Now().Add(2 * time.Second)
	for summary(t, st, "task-block").Status != task.StatusRunning {
		if time.Now().After(deadline) {
			t.Fatal("task never started")
		}
		time.Sleep(5 * time.Millisecond)
	}

	pool.Close()
	pool.Cancel()
	done := make(chan struct{})
	go func() {
		pool.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop after Cancel")
	}

	tk := summary(t, st, "task-block")
	if tk.Status != task.StatusFailed || !strings.Contains(tk.Error, "canceled") {
		t.Fatalf("unexpected terminal state: %+v", tk)
	}
}
