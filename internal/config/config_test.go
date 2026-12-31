package config_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/config"
	"ops-platform/internal/executor"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"OPS_TASK_ADDR",
		"OPS_TASK_DSN",
		"OPS_TASK_WORKERS",
		"OPS_TASK_QUEUE_SIZE",
		"OPS_TASK_MAX_LOG_BYTES",
		"OPS_TASK_TIMEOUT",
		"OPS_TASK_SHUTDOWN_TIMEOUT",
	} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	t.Setenv("OPS_TASK_DSN", "postgres://user:pass@localhost:5432/ops")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Errorf("Addr = %q, want :8080", cfg.Addr)
	}
	if cfg.Workers != 4 || cfg.QueueSize != 256 {
		t.Errorf("Workers/QueueSize = %d/%d, want 4/256", cfg.Workers, cfg.QueueSize)
	}
	if cfg.TaskTimeout != 5*time.Minute || cfg.ShutdownTimeout != 30*time.Second {
		t.Errorf("timeouts = %s/%s, want 5m0s/30s", cfg.TaskTimeout, cfg.ShutdownTimeout)
	}
	if cfg.MaxLogBytes != executor.DefaultMaxLogBytes {
		t.Errorf("MaxLogBytes = %d, want %d", cfg.MaxLogBytes, executor.DefaultMaxLogBytes)
	}
}

func TestLoadOverrides(t *testing.T) {
	clearEnv(t)
	t.Setenv("OPS_TASK_DSN", "postgres://user:pass@localhost:5432/ops")
	t.Setenv("OPS_TASK_ADDR", "127.0.0.1:9000")
	t.Setenv("OPS_TASK_WORKERS", "8")
	t.Setenv("OPS_TASK_QUEUE_SIZE", "64")
	t.Setenv("OPS_TASK_MAX_LOG_BYTES", "1024")
	t.Setenv("OPS_TASK_TIMEOUT", "45s")
	t.Setenv("OPS_TASK_SHUTDOWN_TIMEOUT", "10s")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Addr != "127.0.0.1:9000" || cfg.Workers != 8 || cfg.QueueSize != 64 || cfg.MaxLogBytes != 1024 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.TaskTimeout != 45*time.Second || cfg.ShutdownTimeout != 10*time.Second {
		t.Fatalf("unexpected timeouts: %+v", cfg)
	}
}

func TestLoadRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"missing dsn", map[string]string{}, "OPS_TASK_DSN is required"},
		{"bad worker count", map[string]string{"OPS_TASK_WORKERS": "many"}, "OPS_TASK_WORKERS must be an integer"},
		{"zero workers", map[string]string{"OPS_TASK_WORKERS": "0"}, "OPS_TASK_WORKERS must be at least 1"},
		{"bad duration", map[string]string{"OPS_TASK_TIMEOUT": "5 minutes"}, "OPS_TASK_TIMEOUT must be a duration"},
		{"negative duration", map[string]string{"OPS_TASK_SHUTDOWN_TIMEOUT": "-1s"}, "must be positive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("OPS_TASK_DSN", "postgres://user:pass@localhost:5432/ops")
			if _, ok := tc.env["OPS_TASK_DSN"]; ok {
				t.Setenv("OPS_TASK_DSN", tc.env["OPS_TASK_DSN"])
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if tc.name == "missing dsn" {
				t.Setenv("OPS_TASK_DSN", "")
				os.Unsetenv("OPS_TASK_DSN")
			}

			_, err := config.Load()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}
