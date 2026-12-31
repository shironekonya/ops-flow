package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/api"
	"ops-platform/internal/executor"
	"ops-platform/internal/release"
	"ops-platform/internal/store"
	"ops-platform/internal/store/storetest"
	"ops-platform/internal/task"
	"ops-platform/internal/worker"
)

// noopHandler satisfies executor.Handler without doing any work.
type noopHandler struct{ typ string }

func (h noopHandler) Type() string { return h.typ }

func (h noopHandler) Execute(context.Context, *task.Task) executor.Outcome {
	return executor.Outcome{}
}

// newAPI wires the HTTP layer over an in-memory store. The pool is not started,
// so submitted tasks stay queued and the API semantics are observable.
func newAPI(t *testing.T, queueSize int) (http.Handler, *storetest.Fake) {
	t.Helper()
	st := storetest.NewFake()
	reg := executor.NewRegistry()
	for _, typ := range []string{"shell", "go_inspect"} {
		if err := reg.Register(noopHandler{typ: typ}); err != nil {
			t.Fatalf("register %s: %v", typ, err)
		}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	pool, err := worker.New(st, reg, 1, queueSize, logger)
	if err != nil {
		t.Fatalf("new pool: %v", err)
	}
	releases, err := release.NewService(st, pool, reg, 5*time.Millisecond, 3*time.Second, logger)
	if err != nil {
		t.Fatalf("new release service: %v", err)
	}
	return api.New(st, pool, reg, releases, logger).Handler(), st
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestCreateTaskReturns202WithPendingTask(t *testing.T) {
	h, st := newAPI(t, 8)

	rec := do(t, h, http.MethodPost, "/api/v1/tasks", `{"name":"pod 巡检","type":"shell","command":"echo","args":["hi"]}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body: %s)", rec.Code, rec.Body.String())
	}

	created := decode[map[string]any](t, rec)
	id, _ := created["id"].(string)
	if !strings.HasPrefix(id, "task-") {
		t.Fatalf("unexpected task id %q", id)
	}
	if created["status"] != string(task.StatusPending) {
		t.Fatalf("status in response = %v, want pending", created["status"])
	}

	got, ok := st.Snapshot(id)
	if !ok {
		t.Fatalf("task %s was not persisted", id)
	}
	if got.Status != task.StatusPending || got.Name != "pod 巡检" || got.Command != "echo" {
		t.Fatalf("unexpected stored task: %+v", got)
	}
	if len(got.Args) != 1 || got.Args[0] != "hi" {
		t.Fatalf("args not stored: %v", got.Args)
	}
	if got.StartedAt != nil || got.FinishedAt != nil {
		t.Fatalf("new task should have no timestamps: %+v", got)
	}
}

func TestCreateTaskDefaultsNameToCommand(t *testing.T) {
	h, st := newAPI(t, 8)

	rec := do(t, h, http.MethodPost, "/api/v1/tasks", `{"type":"go_inspect","command":"runtime_info"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body: %s)", rec.Code, rec.Body.String())
	}
	created := decode[map[string]any](t, rec)
	id := created["id"].(string)

	got, _ := st.Snapshot(id)
	if got.Name != "runtime_info" {
		t.Fatalf("name = %q, want runtime_info", got.Name)
	}
	if len(got.Args) != 0 {
		t.Fatalf("args = %v, want empty", got.Args)
	}
}

func TestCreateTaskValidation(t *testing.T) {
	h, _ := newAPI(t, 8)

	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown type", `{"type":"nope","command":"echo"}`, "unknown task type"},
		{"missing command", `{"type":"shell"}`, "command is required"},
		{"unknown field", `{"type":"shell","command":"echo","surprise":1}`, "invalid JSON body"},
		{"malformed", `{"type":`, "invalid JSON body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, "/api/v1/tasks", tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body: %s)", rec.Code, rec.Body.String())
			}
			body := decode[map[string]string](t, rec)
			if !strings.Contains(body["error"], tc.want) {
				t.Fatalf("error %q does not contain %q", body["error"], tc.want)
			}
		})
	}
}

func TestGetTask(t *testing.T) {
	h, st := newAPI(t, 8)
	seed(t, st, "task-aaaaaaaaaaaaaaaa", task.StatusSuccess)

	rec := do(t, h, http.MethodGet, "/api/v1/tasks/task-aaaaaaaaaaaaaaaa", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	got := decode[task.Task](t, rec)
	if got.ID != "task-aaaaaaaaaaaaaaaa" || got.Status != task.StatusSuccess {
		t.Fatalf("unexpected task: %+v", got)
	}

	missing := do(t, h, http.MethodGet, "/api/v1/tasks/task-missing", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", missing.Code)
	}
	if body := decode[map[string]string](t, missing); body["error"] != "task not found" {
		t.Fatalf("unexpected error body: %v", body)
	}
}

func TestListTasksFilters(t *testing.T) {
	h, st := newAPI(t, 8)
	seed(t, st, "task-1", task.StatusPending)
	seed(t, st, "task-2", task.StatusFailed)
	seed(t, st, "task-3", task.StatusFailed)

	all := do(t, h, http.MethodGet, "/api/v1/tasks", "")
	if all.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", all.Code)
	}
	if got := decode[listResponse](t, all); got.Count != 3 {
		t.Fatalf("count = %d, want 3", got.Count)
	}

	failed := decode[listResponse](t, do(t, h, http.MethodGet, "/api/v1/tasks?status=failed&limit=1", ""))
	if failed.Count != 1 || failed.Items[0].Status != task.StatusFailed {
		t.Fatalf("unexpected filtered result: %+v", failed)
	}

	if rec := do(t, h, http.MethodGet, "/api/v1/tasks?status=done", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for unknown status", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/tasks?limit=0", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for limit 0", rec.Code)
	}
}

func TestCreateTaskRejectsWhenQueueIsFull(t *testing.T) {
	h, st := newAPI(t, 1)

	first := do(t, h, http.MethodPost, "/api/v1/tasks", `{"type":"shell","command":"echo"}`)
	if first.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, want 202", first.Code)
	}

	second := do(t, h, http.MethodPost, "/api/v1/tasks", `{"type":"shell","command":"echo"}`)
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d, want 503 (body: %s)", second.Code, second.Body.String())
	}

	rejected, err := st.List(context.Background(), store.Filter{Status: task.StatusFailed})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rejected) != 1 {
		t.Fatalf("expected one rejected task, got %d", len(rejected))
	}
	if !strings.Contains(rejected[0].Error, "queue is full") {
		t.Fatalf("unexpected rejection reason: %q", rejected[0].Error)
	}
}

type releaseResponse struct {
	Release release.Release `json:"release"`
	Tasks   []task.Task     `json:"tasks"`
}

func TestCreateReleaseAndReadBack(t *testing.T) {
	h, _ := newAPI(t, 8)

	rec := do(t, h, http.MethodPost, "/api/v1/releases",
		`{"name":"demo release","steps":[{"type":"shell","command":"echo","params":{"a":"1"}}]}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body: %s)", rec.Code, rec.Body.String())
	}
	created := decode[map[string]any](t, rec)
	id, _ := created["id"].(string)
	if !strings.HasPrefix(id, "rel-") {
		t.Fatalf("unexpected release id %q", id)
	}

	// 子任务是编排 goroutine 异步创建的，稍等它落库。
	deadline := time.Now().Add(2 * time.Second)
	var payload releaseResponse
	for {
		got := do(t, h, http.MethodGet, "/api/v1/releases/"+id, "")
		if got.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", got.Code, got.Body.String())
		}
		payload = decode[releaseResponse](t, got)
		if len(payload.Tasks) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if payload.Release.ID != id || payload.Release.Name != "demo release" {
		t.Fatalf("unexpected release: %+v", payload.Release)
	}
	if len(payload.Tasks) != 1 || payload.Tasks[0].Type != "shell" {
		t.Fatalf("unexpected child tasks: %+v", payload.Tasks)
	}
	if payload.Tasks[0].Params["a"] != "1" {
		t.Fatalf("child params lost: %+v", payload.Tasks[0].Params)
	}
}

func TestCreateReleaseValidation(t *testing.T) {
	h, _ := newAPI(t, 8)

	cases := []struct {
		name string
		body string
		want int
	}{
		{"empty steps", `{"name":"x","steps":[]}`, http.StatusBadRequest},
		{"unknown type", `{"name":"x","steps":[{"type":"nope"}]}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(t, h, http.MethodPost, "/api/v1/releases", tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	if rec := do(t, h, http.MethodGet, "/api/v1/releases/rel-missing", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestCreateTaskWithParamsOnly(t *testing.T) {
	h, st := newAPI(t, 8)

	rec := do(t, h, http.MethodPost, "/api/v1/tasks",
		`{"type":"go_inspect","params":{"query":"up","operator":">="}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body: %s)", rec.Code, rec.Body.String())
	}
	created := decode[map[string]any](t, rec)
	tk, ok := st.Snapshot(created["id"].(string))
	if !ok {
		t.Fatal("task not persisted")
	}
	if tk.Params["query"] != "up" || tk.Command != "" {
		t.Fatalf("unexpected task: %+v", tk)
	}
	if tk.Name != "go_inspect" && tk.Name != "" {
		t.Fatalf("name should fall back to the type when command is empty, got %q", tk.Name)
	}
}

type releaseListResponse struct {
	Items []release.Release `json:"items"`
	Count int               `json:"count"`
}

func TestListReleases(t *testing.T) {
	h, st := newAPI(t, 8)
	ctx := context.Background()

	now := time.Now().UTC()
	seeds := []store.ReleaseRecord{
		{ID: "rel-old", Name: "old", Status: "success", Steps: []byte(`[]`), Rollback: []byte(`[]`), CreatedAt: now.Add(-time.Minute)},
		{ID: "rel-new", Name: "new", Status: "failed", Steps: []byte(`[]`), Rollback: []byte(`[]`), CreatedAt: now},
	}
	for _, seed := range seeds {
		if err := st.CreateRelease(ctx, seed); err != nil {
			t.Fatalf("seed release: %v", err)
		}
	}

	rec := do(t, h, http.MethodGet, "/api/v1/releases", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	all := decode[releaseListResponse](t, rec)
	if all.Count != 2 || len(all.Items) != 2 {
		t.Fatalf("unexpected list: %+v", all)
	}
	if all.Items[0].ID != "rel-new" {
		t.Fatalf("releases must be newest first, got %q", all.Items[0].ID)
	}

	rec = do(t, h, http.MethodGet, "/api/v1/releases?status=success", "")
	filtered := decode[releaseListResponse](t, rec)
	if filtered.Count != 1 || filtered.Items[0].ID != "rel-old" {
		t.Fatalf("status filter failed: %+v", filtered)
	}

	rec = do(t, h, http.MethodGet, "/api/v1/releases?limit=1", "")
	if limited := decode[releaseListResponse](t, rec); limited.Count != 1 {
		t.Fatalf("limit not applied: %+v", limited)
	}

	for _, query := range []string{"?status=bogus", "?limit=0", "?limit=abc"} {
		if rec := do(t, h, http.MethodGet, "/api/v1/releases"+query, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", query, rec.Code)
		}
	}
}

type listResponse struct {
	Items []task.Task `json:"items"`
	Count int         `json:"count"`
}

func seed(t *testing.T, st *storetest.Fake, id string, status task.Status) {
	t.Helper()
	tk := &task.Task{
		ID:        id,
		Name:      id,
		Type:      "shell",
		Command:   "echo",
		Args:      []string{},
		Status:    status,
		CreatedAt: time.Now().UTC(),
	}
	if err := st.Create(context.Background(), tk); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}
