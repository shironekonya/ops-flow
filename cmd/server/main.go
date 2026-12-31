// Command server runs the async task platform.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ops-platform/internal/api"
	"ops-platform/internal/config"
	"ops-platform/internal/executor"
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

	pool, err := worker.New(st, registry, cfg.Workers, cfg.QueueSize, logger)
	if err != nil {
		return err
	}
	pool.Start()

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.New(st, pool, registry, logger).Handler(), // pool 用于处理任务，registry 用于注册任务类型，logger 用于日志记录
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
