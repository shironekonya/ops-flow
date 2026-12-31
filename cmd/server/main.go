// Command server runs the async task platform.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ops-platform/internal/api"
	"ops-platform/internal/config"
	"ops-platform/internal/executor"
	"ops-platform/internal/jenkinsclient"
	"ops-platform/internal/k8sclient"
	"ops-platform/internal/promclient"
	"ops-platform/internal/release"
	"ops-platform/internal/store"
	"ops-platform/internal/worker"
)

func main() {
	if err := run(); err != nil {
		slog.Error("task platform exited with error", "error", err)
		os.Exit(1)
	}
} //只保留run函数，其他函数都放在internal目录下

// run runs the task platform. 返回错误时，会退出程序。
func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	// ctx 只用于退出信号；正在执行的任务不随它取消，靠 ShutdownTimeout 兜底。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	openCtx, cancelOpen := context.WithTimeout(ctx, 10*time.Second) // 用于打开数据库连接的上下文，确保在10秒内打开连接
	st, err := store.Open(openCtx, cfg.DSN)
	cancelOpen()
	if err != nil {
		return err
	}
	defer st.Close()

	registry := executor.NewRegistry() // 先注册任务实现，确保在启动时注册所有任务类型再进行http服务启动
	if err := registry.Register(executor.Shell{Timeout: cfg.TaskTimeout, MaxLogBytes: cfg.MaxLogBytes}); err != nil {
		return err
	}
	if err := registry.Register(executor.NewInspect(executor.BuiltinTools(), cfg.TaskTimeout, cfg.MaxLogBytes)); err != nil {
		return err
	}
	if err := registerRemoteHandlers(registry, cfg); err != nil {
		return err
	}

	pool, err := worker.New(st, registry, cfg.Workers, cfg.QueueSize, logger)
	if err != nil {
		return err
	}
	pool.Start()

	releases, err := release.NewService(st, pool, registry, cfg.ReleasePoll, cfg.TaskTimeout+2*time.Minute, logger)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.New(st, pool, registry, releases, logger).Handler(), // pool 用于处理任务，registry 用于注册任务类型，logger 用于日志记录
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serveErr := make(chan error, 1) // 用于接收http服务启动错误的chan
	go func() { serveErr <- srv.ListenAndServe() }()
	logger.Info("task platform started",
		"addr", cfg.Addr,
		"workers", cfg.Workers,
		"queue_size", cfg.QueueSize,
		"task_timeout", cfg.TaskTimeout.String(),
		"task_types", registry.Types(),
	)

	select {
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			pool.Close()
			pool.Wait()
			return err
		}
	case <-ctx.Done():
	} // 等待退出信号

	logger.Info("shutdown started: no new tasks are accepted",
		"grace_period", cfg.ShutdownTimeout.String())
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelShutdown()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http server shutdown incomplete", "error", err)
	}
	pool.Close()

	drained := make(chan struct{})
	go func() {
		pool.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-shutdownCtx.Done():
		logger.Warn("grace period expired, aborting running tasks")
		pool.Cancel()
		<-drained
	}
	logger.Info("shutdown complete")
	return nil
}

// registerRemoteHandlers 按配置注册 Jenkins / Kubernetes / Prometheus handler。
// 未配置的外部系统不注册 handler，对应请求会得到 400，而不是跑到一半才失败。
func registerRemoteHandlers(registry *executor.Registry, cfg config.Config) error {
	if cfg.JenkinsURL != "" {
		client, err := jenkinsclient.New(jenkinsclient.Config{
			BaseURL:  cfg.JenkinsURL,
			User:     cfg.JenkinsUser,
			APIToken: cfg.JenkinsToken,
			Timeout:  30 * time.Second,
		})
		if err != nil {
			return fmt.Errorf("create jenkins client: %w", err)
		}
		if err := registry.Register(executor.JenkinsBuild{Client: client, Poll: 2 * time.Second, Timeout: cfg.TaskTimeout}); err != nil {
			return err
		}
	}

	if cfg.PrometheusURL != "" {
		client, err := promclient.New(promclient.Config{
			BaseURL:     cfg.PrometheusURL,
			Timeout:     15 * time.Second,
			Username:    cfg.PrometheusUser,
			Password:    cfg.PrometheusPassword,
			BearerToken: cfg.PrometheusToken,
		})
		if err != nil {
			return fmt.Errorf("create prometheus client: %w", err)
		}
		if err := registry.Register(executor.PrometheusVerify{Client: client, Timeout: time.Minute}); err != nil {
			return err
		}
	}

	if path := kubeconfigPath(cfg.Kubeconfig); path != "" || os.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		client, err := k8sclient.New(path, cfg.KubeContext)
		if err != nil {
			return fmt.Errorf("create kubernetes client: %w", err)
		}
		if err := registry.Register(executor.K8sDeploy{Client: client, Poll: 2 * time.Second, Timeout: cfg.TaskTimeout}); err != nil {
			return err
		}
	}
	return nil
}

// kubeconfigPath 依次尝试显式配置、KUBECONFIG、~/.kube/config。
func kubeconfigPath(configured string) string {
	if strings.TrimSpace(configured) != "" {
		return configured
	}
	if env := os.Getenv("KUBECONFIG"); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(home, ".kube", "config")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}
