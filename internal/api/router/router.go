// Package router wires OpsFlow's HTTP endpoints.
package router

import (
	"log/slog"
	"net/http"

	"opsflow/internal/api/handler"
)

// New builds the root HTTP handler. A nil workflows handler registers the API
// endpoints with nil dependencies, so they respond 503 until configured. A nil
// webhooks handler registers the Jenkins webhook endpoint as unconfigured (503).
func New(logger *slog.Logger, workflows *handler.WorkflowHandler, webhooks *handler.JenkinsWebhookHandler) http.Handler {
	mux := http.NewServeMux()
	health := handler.NewHealthHandler(logger)
	if workflows == nil {
		workflows = handler.NewWorkflowHandler(logger, nil, nil, nil, nil)
	}

	mux.HandleFunc("/healthz", health.Health)
	mux.HandleFunc("/readyz", health.Ready)

	mux.HandleFunc("POST /api/v1/workflows", workflows.CreateWorkflow)
	mux.HandleFunc("GET /api/v1/workflows", workflows.ListWorkflows)
	mux.HandleFunc("GET /api/v1/workflows/{id}", workflows.GetWorkflow)
	mux.HandleFunc("POST /api/v1/workflows/{id}/runs", workflows.SubmitRun)
	mux.HandleFunc("GET /api/v1/runs/{id}", workflows.GetRun)
	mux.HandleFunc("GET /api/v1/runs/{id}/steps", workflows.ListRunSteps)
	mux.HandleFunc("POST /api/v1/runs/{id}/cancel", workflows.CancelRun)

	if webhooks == nil {
		webhooks = handler.NewJenkinsWebhookHandler(logger, "")
	}
	mux.HandleFunc("POST /api/v1/webhooks/jenkins", webhooks.Handle)
	return mux
}
