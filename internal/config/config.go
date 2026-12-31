// Package config loads server settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"ops-platform/internal/executor"
)

// Config is the runtime configuration of the task platform.
type Config struct {
	Addr            string
	DSN             string
	Workers         int
	QueueSize       int
	TaskTimeout     time.Duration
	MaxLogBytes     int
	ShutdownTimeout time.Duration
	ReleasePoll     time.Duration

	// 外部系统接入，留空表示不注册对应的 Task Handler。
	JenkinsURL   string
	JenkinsUser  string
	JenkinsToken string

	PrometheusURL      string
	PrometheusUser     string
	PrometheusPassword string
	PrometheusToken    string

	Kubeconfig  string
	KubeContext string
}

// Load reads the configuration from the environment, applying defaults.
func Load() (Config, error) {
	cfg := Config{
		Addr:            envString("OPS_TASK_ADDR", ":8080"),
		DSN:             envString("OPS_TASK_DSN", ""),
		Workers:         4,
		QueueSize:       256,
		TaskTimeout:     5 * time.Minute,
		MaxLogBytes:     executor.DefaultMaxLogBytes,
		ShutdownTimeout: 30 * time.Second,
		ReleasePoll:     time.Second,

		JenkinsURL:   envString("OPS_TASK_JENKINS_URL", ""),
		JenkinsUser:  envString("OPS_TASK_JENKINS_USER", ""),
		JenkinsToken: envString("OPS_TASK_JENKINS_TOKEN", ""),

		PrometheusURL:      envString("OPS_TASK_PROM_URL", ""),
		PrometheusUser:     envString("OPS_TASK_PROM_USER", ""),
		PrometheusPassword: envString("OPS_TASK_PROM_PASSWORD", ""),
		PrometheusToken:    envString("OPS_TASK_PROM_TOKEN", ""),

		Kubeconfig:  envString("OPS_TASK_KUBECONFIG", ""),
		KubeContext: envString("OPS_TASK_KUBE_CONTEXT", ""),
	}

	var errs []string
	cfg.Workers = envInt("OPS_TASK_WORKERS", cfg.Workers, &errs)
	cfg.QueueSize = envInt("OPS_TASK_QUEUE_SIZE", cfg.QueueSize, &errs)
	cfg.MaxLogBytes = envInt("OPS_TASK_MAX_LOG_BYTES", cfg.MaxLogBytes, &errs)
	cfg.TaskTimeout = envDuration("OPS_TASK_TIMEOUT", cfg.TaskTimeout, &errs)
	cfg.ShutdownTimeout = envDuration("OPS_TASK_SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout, &errs)
	cfg.ReleasePoll = envDuration("OPS_TASK_RELEASE_POLL", cfg.ReleasePoll, &errs)

	if cfg.DSN == "" {
		errs = append(errs, "OPS_TASK_DSN is required")
	}
	if cfg.Workers < 1 {
		errs = append(errs, fmt.Sprintf("OPS_TASK_WORKERS must be at least 1, got %d", cfg.Workers))
	}
	if cfg.QueueSize < 1 {
		errs = append(errs, fmt.Sprintf("OPS_TASK_QUEUE_SIZE must be at least 1, got %d", cfg.QueueSize))
	}
	if cfg.MaxLogBytes < 1 {
		errs = append(errs, fmt.Sprintf("OPS_TASK_MAX_LOG_BYTES must be at least 1, got %d", cfg.MaxLogBytes))
	}
	if cfg.TaskTimeout <= 0 {
		errs = append(errs, fmt.Sprintf("OPS_TASK_TIMEOUT must be positive, got %s", cfg.TaskTimeout))
	}
	if cfg.ShutdownTimeout <= 0 {
		errs = append(errs, fmt.Sprintf("OPS_TASK_SHUTDOWN_TIMEOUT must be positive, got %s", cfg.ShutdownTimeout))
	}
	if cfg.ReleasePoll <= 0 {
		errs = append(errs, fmt.Sprintf("OPS_TASK_RELEASE_POLL must be positive, got %s", cfg.ReleasePoll))
	}
	if cfg.Addr == "" {
		errs = append(errs, "OPS_TASK_ADDR is empty")
	}

	if len(errs) > 0 {
		return Config{}, errors.New(strings.Join(errs, "; "))
	}
	return cfg, nil
}

func envString(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return strings.TrimSpace(v)
	}
	return def
} // 从环境变量中获取字符串值，默认值为def

func envInt(name string, def int, errs *[]string) int {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("%s must be an integer, got %q", name, raw))
		return def
	}
	return n
}

func envDuration(name string, def time.Duration, errs *[]string) time.Duration {
	raw, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("%s must be a duration such as 30s or 5m, got %q", name, raw))
		return def
	}
	return d
}
