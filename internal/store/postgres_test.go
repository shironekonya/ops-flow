package store_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"ops-platform/internal/store"
	"ops-platform/internal/task"
)

func dsn(t *testing.T) string {
	t.Helper()
	v := os.Getenv("OPS_TASK_DSN")
	if v == "" {
		t.Skip("OPS_TASK_DSN is not set, skipping PostgreSQL integration test")
	}
	return v
}

func openStore(t *testing.T) *store.Postgres {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	st, err := store.Open(ctx, dsn(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	if err := st.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	return st
}

// cleanup holds a shared connection used only to remove test rows.
var cleanup struct {
	once sync.Once
	pool *pgxpool.Pool
	err  error
}

// deleteTasks schedules removal of the rows a test created so repeated runs stay independent.
func deleteTasks(t *testing.T, ids ...string) {
	t.Helper()
	v := dsn(t)
	t.Cleanup(func() {
		cleanup.once.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cleanup.pool, cleanup.err = pgxpool.New(ctx, v)
		})
		if cleanup.err != nil {
			t.Logf("cleanup pool unavailable: %v", cleanup.err)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := cleanup.pool.Exec(ctx, `DELETE FROM tasks WHERE id = ANY($1)`, ids); err != nil {
			t.Logf("cleanup failed: %v", err)
		}
	})
}

func newTask(t *testing.T, at time.Time) *task.Task {
	t.Helper()
	id, err := task.NewID()
	if err != nil {
		t.Fatalf("new id: %v", err)
	}
	return &task.Task{
		ID:        id,
		Name:      "integration check",
		Type:      "shell",
		Command:   "echo",
		Args:      []string{"hello", "world"},
		Status:    task.StatusPending,
		CreatedAt: at.UTC(),
	}
}

func TestOpenIsIdempotent(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	second, err := store.Open(ctx, dsn(t))
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer second.Close()

	tk := newTask(t, time.Now())
	if err := second.Create(ctx, tk); err != nil {
		t.Fatalf("create with second handle: %v", err)
	}
	deleteTasks(t, tk.ID)

	if _, err := st.Get(ctx, tk.ID); err != nil {
		t.Fatalf("first handle cannot see the row: %v", err)
	}
}

func TestCreateAndGetRoundTrip(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	tk := newTask(t, time.Now())
	if err := st.Create(ctx, tk); err != nil {
		t.Fatalf("create: %v", err)
	}
	deleteTasks(t, tk.ID)

	got, err := st.Get(ctx, tk.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != task.StatusPending || got.Name != tk.Name || got.Type != tk.Type || got.Command != tk.Command {
		t.Fatalf("unexpected task: %+v", got)
	}
	if len(got.Args) != 2 || got.Args[0] != "hello" {
		t.Fatalf("args not round-tripped: %v", got.Args)
	}
	// TIMESTAMPTZ 只保留微秒精度，比较前统一截断。
	if !got.CreatedAt.Truncate(time.Microsecond).Equal(tk.CreatedAt.Truncate(time.Microsecond)) {
		t.Fatalf("created_at = %s, want %s", got.CreatedAt, tk.CreatedAt)
	}
	if got.StartedAt != nil || got.FinishedAt != nil {
		t.Fatalf("timestamps should be nil: %+v", got)
	}
}

func TestGetMissingReturnsErrNotFound(t *testing.T) {
	st := openStore(t)
	_, err := st.Get(context.Background(), "task-0000000000000000")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestClaimOnlyOnce(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	tk := newTask(t, time.Now())
	if err := st.Create(ctx, tk); err != nil {
		t.Fatalf("create: %v", err)
	}
	deleteTasks(t, tk.ID)

	started := time.Now().UTC()
	claimed, ok, err := st.Claim(ctx, tk.ID, started)
	if err != nil || !ok {
		t.Fatalf("first claim: ok=%v err=%v", ok, err)
	}
	if claimed.Status != task.StatusRunning || claimed.StartedAt == nil {
		t.Fatalf("claimed task not running: %+v", claimed)
	}

	if _, ok, err := st.Claim(ctx, tk.ID, started); err != nil || ok {
		t.Fatalf("second claim should be refused: ok=%v err=%v", ok, err)
	}

	if _, ok, err := st.Claim(ctx, "task-0000000000000000", started); err != nil || ok {
		t.Fatalf("claim of missing task: ok=%v err=%v", ok, err)
	}
}

func TestFinishWritesTerminalState(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	tk := newTask(t, time.Now())
	if err := st.Create(ctx, tk); err != nil {
		t.Fatalf("create: %v", err)
	}
	deleteTasks(t, tk.ID)
	if _, ok, err := st.Claim(ctx, tk.ID, time.Now().UTC()); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}

	fin := store.Finish{
		ID:         tk.ID,
		Status:     task.StatusFailed,
		ExitCode:   7,
		Log:        "stderr line",
		Error:      "exit status 7",
		FinishedAt: time.Now().UTC(),
	}
	if err := st.Finish(ctx, fin); err != nil {
		t.Fatalf("finish: %v", err)
	}

	got, err := st.Get(ctx, tk.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != task.StatusFailed || got.ExitCode != 7 || got.Log != fin.Log || got.Error != fin.Error {
		t.Fatalf("unexpected terminal state: %+v", got)
	}
	if got.FinishedAt == nil {
		t.Fatal("finished_at not written")
	}

	if err := st.Finish(ctx, fin); !errors.Is(err, store.ErrNotClaimed) {
		t.Fatalf("second finish err = %v, want ErrNotClaimed", err)
	}
}

func TestFailPendingTask(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	tk := newTask(t, time.Now())
	if err := st.Create(ctx, tk); err != nil {
		t.Fatalf("create: %v", err)
	}
	deleteTasks(t, tk.ID)

	if err := st.Fail(ctx, tk.ID, "rejected: task queue is full", time.Now().UTC()); err != nil {
		t.Fatalf("fail: %v", err)
	}
	got, err := st.Get(ctx, tk.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != task.StatusFailed || got.Error != "rejected: task queue is full" {
		t.Fatalf("unexpected state: %+v", got)
	}
	if err := st.Fail(ctx, tk.ID, "again", time.Now().UTC()); !errors.Is(err, store.ErrNotClaimed) {
		t.Fatalf("second fail err = %v, want ErrNotClaimed", err)
	}
}

func TestListNewestFirst(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()

	now := time.Now().UTC()
	first := newTask(t, now)
	second := newTask(t, now.Add(time.Second))
	third := newTask(t, now.Add(2*time.Second))
	for _, tk := range []*task.Task{first, second, third} {
		if err := st.Create(ctx, tk); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	deleteTasks(t, first.ID, second.ID, third.ID)

	items, err := st.List(ctx, store.Filter{Limit: 3})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("len = %d, want 3", len(items))
	}
	want := []string{third.ID, second.ID, first.ID}
	for i, id := range want {
		if items[i].ID != id {
			t.Fatalf("item %d = %s, want %s", i, items[i].ID, id)
		}
	}

	pending, err := st.List(ctx, store.Filter{Status: task.StatusPending, Limit: 3})
	if err != nil {
		t.Fatalf("list pending: %v", err)
	}
	for _, tk := range pending {
		if tk.Status != task.StatusPending {
			t.Fatalf("status filter returned %q", tk.Status)
		}
	}
}
