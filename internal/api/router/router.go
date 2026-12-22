// Package router wires OpsFlow's HTTP endpoints.
package router

import (
	"log/slog"
	"net/http"

	"opsflow/internal/api/handler"
)

// New builds the root HTTP handler.
func New(logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	health := handler.NewHealthHandler(logger)

	mux.HandleFunc("/healthz", health.Health)
	mux.HandleFunc("/readyz", health.Ready)
	return mux
}
