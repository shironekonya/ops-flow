// Command server starts the OpsFlow HTTP server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gorm.io/gorm"

	"opsflow/internal/api/handler"
	"opsflow/internal/api/router"
	"opsflow/internal/config"
	"opsflow/internal/database"
	"opsflow/internal/executor"
	"opsflow/internal/jenkinsclient"
	"opsflow/internal/k8sclient"
	"opsflow/internal/promclient"
	"opsflow/internal/release"
	"opsflow/internal/repository"
	"opsflow/internal/tools"
	jenkinstools "opsflow/internal/tools/jenkins"
	k8stools "opsflow/internal/tools/kubernetes"
	promtools "opsflow/internal/tools/prometheus"
	"opsflow/internal/worker"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "opsflow:", err)
		os.Exit(1)
	}
}

func run() (runErr error) {
	configPath := flag.String("config", config.Path(), "path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}

	logger, err := newLogger(cfg.Log)
	if err != nil {
		return err
	}

	var db *gorm.DB
	if cfg.Database.DSN != "" {
		db, err = database.Open(database.Config{
			DSN:             cfg.Database.DSN,
			MaxOpenConns:    cfg.Database.MaxOpenConns,
			MaxIdleConns:    cfg.Database.MaxIdleConns,
			ConnMaxLifetime: time.Duration(cfg.Database.ConnMaxLifetimeSeconds) * time.Second,
			PingTimeout:     5 * time.Second,
		})
		if err != nil {
			return err
		}
		logger.Info("database connected", "max_open_conns", cfg.Database.MaxOpenConns)
	} else {
		logger.Info("database disabled: database.dsn is empty")
	}
	defer func() {
		if err := database.Close(db); err != nil && runErr == nil {
			runErr = fmt.Errorf("close database: %w", err)
		}
	}()

	workflows, trigger, stopWorker, err := buildWorkflowHandler(logger, db, cfg.Kubernetes, cfg.Prometheus, cfg.Jenkins, cfg.Release, cfg.Server.ShutdownTimeoutSeconds)
	if err != nil {
		return err
	}
	defer func() {
		if err := stopWorker(); err != nil && runErr == nil {
			runErr = fmt.Errorf("stop worker: %w", err)
		}
	}()

	webhook := handler.NewJenkinsWebhookHandler(logger, cfg.Jenkins.WebhookSecret).WithTrigger(trigger)
	server := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           router.New(logger, workflows, webhook),
		ReadTimeout:       time.Duration(cfg.Server.ReadTimeoutSeconds) * time.Second,
		WriteTimeout:      time.Duration(cfg.Server.WriteTimeoutSeconds) * time.Second,
		IdleTimeout:       time.Duration(cfg.Server.IdleTimeoutSeconds) * time.Second,
		ReadHeaderTimeout: time.Duration(cfg.Server.ReadTimeoutSeconds) * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	logger.Info("starting opsflow server",
		"addr", cfg.Server.Addr,
		"config", *configPath,
		"log_level", cfg.Log.Level,
		"log_format", cfg.Log.Format,
	)

	select {
	case sig := <-sigCh:
		logger.Info("shutting down opsflow server", "signal", sig.String())
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Server.ShutdownTimeoutSeconds)*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			return fmt.Errorf("shutdown http server: %w", err)
		}
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	}
}

// buildWorkflowHandler assembles the workflow API dependencies when a database
// is configured. Without a DB it returns a nil handler so the API endpoints
// respond 503 while health probes remain available.
func buildWorkflowHandler(logger *slog.Logger, db *gorm.DB, k8sCfg config.KubernetesConfig, promCfg config.PrometheusConfig, jenkinsCfg config.JenkinsConfig, releaseCfg config.ReleaseConfig, shutdownTimeoutSeconds int) (*handler.WorkflowHandler, *release.Trigger, func() error, error) {
	noop := func() error { return nil }
	if db == nil {
		return nil, nil, noop, nil
	}

	wfRepo, err := repository.NewWorkflowRepository(db)
	if err != nil {
		return nil, nil, noop, err
	}
	runRepo, err := repository.NewWorkflowRunRepository(db)
	if err != nil {
		return nil, nil, noop, err
	}
	stepRepo, err := repository.NewStepRunRepository(db)
	if err != nil {
		return nil, nil, noop, err
	}

	registry := tools.NewToolRegistry(0)
	if k8sCfg.Enabled {
		client, err := k8sclient.New(k8sclient.Config{
			KubeconfigPath: k8sCfg.Kubeconfig,
			Namespace:      k8sCfg.Namespace,
			Timeout:        time.Duration(k8sCfg.TimeoutSeconds) * time.Second,
		})
		if err != nil {
			return nil, nil, noop, fmt.Errorf("initialize kubernetes client: %w", err)
		}
		if err := k8stools.RegisterAll(registry, client); err != nil {
			return nil, nil, noop, fmt.Errorf("register kubernetes tools: %w", err)
		}
		logger.Info("kubernetes tools registered", "tools", registry.Names())
	}
	if promCfg.Enabled {
		client, err := promclient.New(promclient.Config{
			URL:         promCfg.URL,
			Username:    promCfg.Username,
			Password:    promCfg.Password,
			BearerToken: promCfg.BearerToken,
			Timeout:     time.Duration(promCfg.TimeoutSeconds) * time.Second,
		})
		if err != nil {
			return nil, nil, noop, fmt.Errorf("initialize prometheus client: %w", err)
		}
		if err := promtools.RegisterAll(registry, client); err != nil {
			return nil, nil, noop, fmt.Errorf("register prometheus tools: %w", err)
		}
		logger.Info("prometheus tools registered", "tools", registry.Names())
	}
	if jenkinsCfg.Enabled {
		client, err := jenkinsclient.New(jenkinsclient.Config{
			URL:           jenkinsCfg.URL,
			Username:      jenkinsCfg.Username,
			APIToken:      jenkinsCfg.APIToken,
			WebhookSecret: jenkinsCfg.WebhookSecret,
			Timeout:       time.Duration(jenkinsCfg.TimeoutSeconds) * time.Second,
			MaxLogBytes:   jenkinsCfg.MaxLogBytes,
		})
		if err != nil {
			return nil, nil, noop, fmt.Errorf("initialize jenkins client: %w", err)
		}
		if err := jenkinstools.RegisterAll(registry, client); err != nil {
			return nil, nil, noop, fmt.Errorf("register jenkins tools: %w", err)
		}
		logger.Info("jenkins tools registered", "tools", registry.Names())
	}
	stepExec, err := executor.NewStepExecutor(registry)
	if err != nil {
		return nil, nil, noop, err
	}
	wfExec, err := executor.NewWorkflowExecutor(stepExec, runRepo, stepRepo)
	if err != nil {
		return nil, nil, noop, err
	}
	w, err := worker.New(worker.Config{Logger: logger}, runRepo, wfExec)
	if err != nil {
		return nil, nil, noop, err
	}
	if err := w.Start(context.Background()); err != nil {
		return nil, nil, noop, fmt.Errorf("start worker: %w", err)
	}
	logger.Info("worker started for workflow API")

	var trigger *release.Trigger
	if releaseCfg.Enabled {
		eventRepo, err := repository.NewReleaseEventRepository(db)
		if err != nil {
			return nil, nil, noop, err
		}
		trigger, err = release.NewTrigger(release.Config{
			WorkflowID:      releaseCfg.WorkflowID,
			JobWorkflows:    releaseCfg.JobWorkflows,
			TriggerOnStatus: releaseCfg.TriggerOnStatus,
			Logger:          logger,
		}, wfRepo, w, eventRepo)
		if err != nil {
			return nil, nil, noop, err
		}
		logger.Info("release trigger enabled", "workflow_id", releaseCfg.WorkflowID, "job_workflows", len(releaseCfg.JobWorkflows))
	}

	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(shutdownTimeoutSeconds)*time.Second)
		defer cancel()
		return w.Stop(ctx)
	}
	return handler.NewWorkflowHandler(logger, wfRepo, runRepo, stepRepo, w), trigger, stop, nil
}

func newLogger(cfg config.LogConfig) (*slog.Logger, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, fmt.Errorf("parse log level %q: %w", cfg.Level, err)
	}

	options := &slog.HandlerOptions{Level: level}
	switch cfg.Format {
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stdout, options)), nil
	case "text":
		return slog.New(slog.NewTextHandler(os.Stdout, options)), nil
	default:
		return nil, fmt.Errorf("unsupported log format %q", cfg.Format)
	}
}
