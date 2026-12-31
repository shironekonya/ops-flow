// Package api exposes the task REST API.
// 提供任务的http接口
// 包含创建任务、获取任务列表、获取任务详情等接口
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/release"
	"ops-platform/internal/store"
	"ops-platform/internal/task"
	"ops-platform/internal/worker"
)

const (
	maxBodyBytes = 1 << 20
	defaultLimit = 20
	maxLimit     = 200
)

// Server is the HTTP layer. It only writes to the store and hands work to the
// pool, so a request never waits for a task to execute.
type Server struct {
	store    store.Store
	pool     *worker.Pool
	registry *executor.Registry
	releases *release.Service
	log      *slog.Logger
}

// New builds the HTTP layer.
// 初始化新参数，返回一个http服务器
func New(st store.Store, pool *worker.Pool, registry *executor.Registry, releases *release.Service, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{store: st, pool: pool, registry: registry, releases: releases, log: log}
}

// Handler returns the routed HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/tasks", s.createTask)
	mux.HandleFunc("GET /api/v1/tasks", s.listTasks)
	mux.HandleFunc("GET /api/v1/tasks/{id}", s.getTask)
	mux.HandleFunc("POST /api/v1/releases", s.createRelease)
	mux.HandleFunc("GET /api/v1/releases", s.listReleases)
	mux.HandleFunc("GET /api/v1/releases/{id}", s.getRelease)
	return mux
}

type createRequest struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Params  map[string]string `json:"params"`
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	req.Type = strings.TrimSpace(req.Type)
	req.Command = strings.TrimSpace(req.Command)
	if req.Type == "" {
		writeError(w, http.StatusBadRequest, "type is required")
		return
	}
	if req.Command == "" && len(req.Params) == 0 {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	if req.Name == "" {
		req.Name = req.Command
	}
	if req.Name == "" {
		// 只带 params 的任务按类型命名，避免出现空名字。
		req.Name = req.Type
	}
	if req.Args == nil {
		req.Args = []string{}
	}

	if _, ok := s.registry.Lookup(req.Type); !ok {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("unknown task type %q, available: %s", req.Type, strings.Join(s.registry.Types(), ", ")))
		return
	}

	id, err := task.NewID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	t := &task.Task{
		ID:        id,
		Name:      req.Name,
		Type:      req.Type,
		Command:   req.Command,
		Args:      req.Args,
		Params:    req.Params,
		Status:    task.StatusPending,
		CreatedAt: time.Now().UTC(),
	}
	if t.Params == nil {
		t.Params = map[string]string{}
	}
	if err := t.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ctx := r.Context()
	if err := s.store.Create(ctx, t); err != nil {
		s.log.Error("create task failed", "error", err)
		writeError(w, http.StatusInternalServerError, "could not persist task")
		return
	}

	if !s.pool.Submit(t.ID) {
		// Keep the record honest instead of leaving a pending task nobody will run.
		if err := s.store.Fail(ctx, t.ID, "rejected: task queue is full", time.Now().UTC()); err != nil {
			s.log.Error("fail rejected task failed", "task_id", t.ID, "error", err)
		}
		writeError(w, http.StatusServiceUnavailable, "task queue is full, retry later")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{"id": t.ID, "status": t.Status})
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.store.Get(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		s.log.Error("get task failed", "task_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "could not read task")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}
	f := store.Filter{Limit: limit}
	if raw := r.URL.Query().Get("status"); raw != "" {
		st := task.Status(raw)
		if !st.Valid() {
			writeError(w, http.StatusBadRequest, "status must be one of pending, running, success, failed")
			return
		}
		f.Status = st
	}

	tasks, err := s.store.List(r.Context(), f)
	if err != nil {
		s.log.Error("list tasks failed", "error", err)
		writeError(w, http.StatusInternalServerError, "could not list tasks")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tasks, "count": len(tasks)})
}

// parseLimit reads ?limit= and reports whether the request may continue.
func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultLimit, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "limit must be a positive integer")
		return 0, false
	}
	if n > maxLimit {
		n = maxLimit
	}
	return n, true
}

func (s *Server) listReleases(w http.ResponseWriter, r *http.Request) {
	if s.releases == nil {
		writeError(w, http.StatusServiceUnavailable, "release orchestration is not configured")
		return
	}
	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}

	var status release.Status
	if raw := r.URL.Query().Get("status"); raw != "" {
		status = release.Status(raw)
		if !status.Valid() {
			writeError(w, http.StatusBadRequest,
				"status must be one of pending, running, success, failed, rolling_back, rolled_back, rollback_failed")
			return
		}
	}

	items, err := s.releases.List(r.Context(), status, limit)
	if err != nil {
		s.log.Error("list releases failed", "error", err)
		writeError(w, http.StatusInternalServerError, "could not list releases")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

type createReleaseRequest struct {
	Name     string             `json:"name"`
	Steps    []release.StepSpec `json:"steps"`
	Rollback []release.StepSpec `json:"rollback"`
}

func (s *Server) createRelease(w http.ResponseWriter, r *http.Request) {
	var req createReleaseRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if s.releases == nil {
		writeError(w, http.StatusServiceUnavailable, "release orchestration is not configured")
		return
	}

	rel, err := s.releases.Create(r.Context(), req.Name, req.Steps, req.Rollback)
	if err != nil {
		if errors.Is(err, release.ErrInvalid) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.log.Error("create release failed", "error", err)
		writeError(w, http.StatusInternalServerError, "could not create release")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]any{"id": rel.ID, "status": rel.Status})
}

func (s *Server) getRelease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.releases == nil {
		writeError(w, http.StatusServiceUnavailable, "release orchestration is not configured")
		return
	}

	rel, children, err := s.releases.Get(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "release not found")
		return
	}
	if err != nil {
		s.log.Error("get release failed", "release_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "could not read release")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"release": rel, "tasks": children})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
