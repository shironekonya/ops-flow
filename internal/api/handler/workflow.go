package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/repository"
	"opsflow/internal/worker"
	"opsflow/internal/workflow"
)

// maxWorkflowBodyBytes bounds request bodies to avoid unbounded reads.
const maxWorkflowBodyBytes = 1 << 20 // 1 MiB

// WorkflowStore is the persistence contract for workflow definitions.
// *repository.WorkflowRepository satisfies it.
type WorkflowStore interface {
	Create(ctx context.Context, workflow *model.Workflow) error
	GetByID(ctx context.Context, id string) (*model.Workflow, error)
	List(ctx context.Context) ([]model.Workflow, error)
}

// RunStore reads workflow runs.
// *repository.WorkflowRunRepository satisfies it.
type RunStore interface {
	GetByID(ctx context.Context, id string) (*model.WorkflowRun, error)
}

// StepRunStore reads step runs of a workflow run.
// *repository.StepRunRepository satisfies it.
type StepRunStore interface {
	ListByRunID(ctx context.Context, runID string) ([]model.StepRun, error)
}

// Runner submits and cancels asynchronous workflow runs.
// *worker.Worker satisfies it.
type Runner interface {
	Submit(ctx context.Context, req worker.SubmitRequest) (string, error)
	Cancel(ctx context.Context, runID string) error
}

// WorkflowHandler serves the /api/v1 workflow and run endpoints.
// A handler with any nil dependency responds 503 to indicate the API is not
// configured (for example when database.dsn is empty).
type WorkflowHandler struct {
	logger    *slog.Logger
	workflows WorkflowStore
	runs      RunStore
	steps     StepRunStore
	runner    Runner
}

// NewWorkflowHandler creates a WorkflowHandler. The nil logger falls back to slog.Default.
func NewWorkflowHandler(logger *slog.Logger, workflows WorkflowStore, runs RunStore, steps StepRunStore, runner Runner) *WorkflowHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &WorkflowHandler{
		logger:    logger,
		workflows: workflows,
		runs:      runs,
		steps:     steps,
		runner:    runner,
	}
}

func (h *WorkflowHandler) available() bool {
	return h.workflows != nil && h.runs != nil && h.steps != nil && h.runner != nil
}

// CreateWorkflow handles POST /api/v1/workflows.
func (h *WorkflowHandler) CreateWorkflow(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodPost) || !h.requireAvailable(w) {
		return
	}
	body, err := readLimitedBody(w, r)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	def, err := workflow.ParseJSON(body)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	wf := def.ToModel()
	wf.ID, err = newWorkflowID()
	if err != nil {
		h.logger.Error("generate workflow ID", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	now := time.Now().UTC()
	wf.CreatedAt = now
	wf.UpdatedAt = now
	if err := h.workflows.Create(r.Context(), &wf); err != nil {
		h.logger.Error("create workflow", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	h.writeJSON(w, http.StatusCreated, wf)
}

// ListWorkflows handles GET /api/v1/workflows.
func (h *WorkflowHandler) ListWorkflows(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodGet) || !h.requireAvailable(w) {
		return
	}
	workflows, err := h.workflows.List(r.Context())
	if err != nil {
		h.logger.Error("list workflows", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if workflows == nil {
		workflows = []model.Workflow{}
	}
	h.writeJSON(w, http.StatusOK, workflows)
}

// GetWorkflow handles GET /api/v1/workflows/{id}.
func (h *WorkflowHandler) GetWorkflow(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodGet) || !h.requireAvailable(w) {
		return
	}
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	wf, err := h.workflows.GetByID(r.Context(), id)
	if err != nil {
		h.writeStoreError(w, err, "workflow")
		return
	}
	h.writeJSON(w, http.StatusOK, wf)
}

// SubmitRun handles POST /api/v1/workflows/{id}/runs.
func (h *WorkflowHandler) SubmitRun(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodPost) || !h.requireAvailable(w) {
		return
	}
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	wf, err := h.workflows.GetByID(r.Context(), id)
	if err != nil {
		h.writeStoreError(w, err, "workflow")
		return
	}
	if !wf.Enabled {
		h.writeError(w, http.StatusConflict, "workflow is disabled")
		return
	}

	body, err := readLimitedBody(w, r)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	var req struct {
		Input model.JSONObject `json:"input"`
		RunID string           `json:"run_id"`
	}
	if len(bytes.TrimSpace(body)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			h.writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			h.writeError(w, http.StatusBadRequest, "invalid request body: unexpected trailing data")
			return
		}
	}

	runID, err := h.runner.Submit(r.Context(), worker.SubmitRequest{
		RunID:            req.RunID,
		WorkflowID:       wf.ID,
		Steps:            wf.Steps,
		Input:            req.Input,
		MaxExecutionTime: wf.MaxExecutionTime,
	})
	if err != nil {
		switch {
		case errors.Is(err, worker.ErrDuplicateRun):
			h.writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, worker.ErrWorkerStopped), errors.Is(err, worker.ErrNotStarted):
			h.writeError(w, http.StatusServiceUnavailable, err.Error())
		default:
			h.logger.Error("submit workflow run", "workflow_id", wf.ID, "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal server error")
		}
		return
	}
	h.writeJSON(w, http.StatusCreated, map[string]string{"run_id": runID})
}

// GetRun handles GET /api/v1/runs/{id}.
func (h *WorkflowHandler) GetRun(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodGet) || !h.requireAvailable(w) {
		return
	}
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	run, err := h.runs.GetByID(r.Context(), id)
	if err != nil {
		h.writeStoreError(w, err, "run")
		return
	}
	h.writeJSON(w, http.StatusOK, run)
}

// ListRunSteps handles GET /api/v1/runs/{id}/steps.
func (h *WorkflowHandler) ListRunSteps(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodGet) || !h.requireAvailable(w) {
		return
	}
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	if _, err := h.runs.GetByID(r.Context(), id); err != nil {
		h.writeStoreError(w, err, "run")
		return
	}
	steps, err := h.steps.ListByRunID(r.Context(), id)
	if err != nil {
		h.logger.Error("list run steps", "run_id", id, "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if steps == nil {
		steps = []model.StepRun{}
	}
	h.writeJSON(w, http.StatusOK, steps)
}

// CancelRun handles POST /api/v1/runs/{id}/cancel.
func (h *WorkflowHandler) CancelRun(w http.ResponseWriter, r *http.Request) {
	if !h.requireMethod(w, r, http.MethodPost) || !h.requireAvailable(w) {
		return
	}
	id, ok := h.pathID(w, r)
	if !ok {
		return
	}
	if err := h.runner.Cancel(r.Context(), id); err != nil {
		switch {
		case errors.Is(err, repository.ErrNotFound):
			h.writeError(w, http.StatusNotFound, "run not found")
		case errors.Is(err, worker.ErrRunNotCancellable):
			h.writeError(w, http.StatusConflict, err.Error())
		default:
			h.logger.Error("cancel workflow run", "run_id", id, "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal server error")
		}
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (h *WorkflowHandler) requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	h.writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func (h *WorkflowHandler) requireAvailable(w http.ResponseWriter) bool {
	if h.available() {
		return true
	}
	h.writeError(w, http.StatusServiceUnavailable, "workflow api is unavailable: database is not configured")
	return false
}

func (h *WorkflowHandler) pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		h.writeError(w, http.StatusBadRequest, "id is required")
		return "", false
	}
	return id, true
}

func (h *WorkflowHandler) writeStoreError(w http.ResponseWriter, err error, resource string) {
	if errors.Is(err, repository.ErrNotFound) {
		h.writeError(w, http.StatusNotFound, resource+" not found")
		return
	}
	h.logger.Error("query "+resource, "error", err)
	h.writeError(w, http.StatusInternalServerError, "internal server error")
}

func (h *WorkflowHandler) writeError(w http.ResponseWriter, status int, message string) {
	h.writeJSON(w, status, map[string]string{"error": message})
}

func (h *WorkflowHandler) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		h.logger.Error("encode http response", "error", err)
	}
}

func readLimitedBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkflowBodyBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	return data, nil
}

func newWorkflowID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate workflow id: %w", err)
	}
	return "wf-" + hex.EncodeToString(b[:]), nil
}
