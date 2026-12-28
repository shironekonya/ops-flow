package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadUsesYAMLAndKeepsDefaults(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: "127.0.0.1:9090"
log:
  format: text
`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:9090" {
		t.Errorf("Server.Addr = %q, want %q", cfg.Server.Addr, "127.0.0.1:9090")
	}
	if cfg.Server.ReadTimeoutSeconds != 5 {
		t.Errorf("Server.ReadTimeoutSeconds = %d, want default 5", cfg.Server.ReadTimeoutSeconds)
	}
	if cfg.Log.Level != "info" {
		t.Errorf("Log.Level = %q, want default %q", cfg.Log.Level, "info")
	}
	if cfg.Log.Format != "text" {
		t.Errorf("Log.Format = %q, want %q", cfg.Log.Format, "text")
	}
}

func TestEnvironmentOverridesYAML(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: "127.0.0.1:8080"
log:
  level: info
  format: json
`)

	t.Setenv("OPSFLOW_SERVER_ADDR", "0.0.0.0:7070")
	t.Setenv("OPSFLOW_SERVER_READ_TIMEOUT_SECONDS", "15")
	t.Setenv("OPSFLOW_LOG_LEVEL", "DEBUG")
	t.Setenv("OPSFLOW_LOG_FORMAT", "text")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Addr != "0.0.0.0:7070" {
		t.Errorf("Server.Addr = %q, want %q", cfg.Server.Addr, "0.0.0.0:7070")
	}
	if cfg.Server.ReadTimeoutSeconds != 15 {
		t.Errorf("Server.ReadTimeoutSeconds = %d, want 15", cfg.Server.ReadTimeoutSeconds)
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("Log.Level = %q, want %q", cfg.Log.Level, "debug")
	}
	if cfg.Log.Format != "text" {
		t.Errorf("Log.Format = %q, want %q", cfg.Log.Format, "text")
	}
}

func TestPathFromEnvironment(t *testing.T) {
	t.Setenv(EnvConfigPath, "  /tmp/opsflow.yaml  ")
	if got := Path(); got != "/tmp/opsflow.yaml" {
		t.Errorf("Path() = %q, want %q", got, "/tmp/opsflow.yaml")
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		content string
		env     map[string]string
		want    string
	}{
		{
			name: "invalid log level",
			content: `
log:
  level: verbose
`,
			want: "log.level",
		},
		{
			name: "unknown field",
			content: `
server:
  unknown: true
`,
			want: "field unknown not found",
		},
		{
			name: "invalid integer override",
			content: `
server:
  addr: ":8080"
`,
			env:  map[string]string{"OPSFLOW_SERVER_READ_TIMEOUT_SECONDS": "abc"},
			want: "OPSFLOW_SERVER_READ_TIMEOUT_SECONDS",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.content)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load() error = nil, want error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load() error = %q, want it to contain %q", err.Error(), tt.want)
			}
		})
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil {
		t.Fatal("Load() error = nil, want error")
	}
	if !strings.Contains(err.Error(), "read config") {
		t.Errorf("Load() error = %q, want read config error", err.Error())
	}
}

func TestDatabaseEnvironmentOverrides(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
`)

	t.Setenv("OPSFLOW_SERVER_SHUTDOWN_TIMEOUT_SECONDS", "20")
	t.Setenv("OPSFLOW_DATABASE_DSN", "postgres://user:pass@localhost:5432/opsflow?sslmode=disable")
	t.Setenv("OPSFLOW_DATABASE_MAX_OPEN_CONNS", "20")
	t.Setenv("OPSFLOW_DATABASE_MAX_IDLE_CONNS", "10")
	t.Setenv("OPSFLOW_DATABASE_CONN_MAX_LIFETIME_SECONDS", "600")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.ShutdownTimeoutSeconds != 20 {
		t.Errorf("ShutdownTimeoutSeconds = %d, want 20", cfg.Server.ShutdownTimeoutSeconds)
	}
	if cfg.Database.DSN != "postgres://user:pass@localhost:5432/opsflow?sslmode=disable" {
		t.Errorf("Database.DSN = %q", cfg.Database.DSN)
	}
	if cfg.Database.MaxOpenConns != 20 || cfg.Database.MaxIdleConns != 10 {
		t.Errorf("pool sizes = %d/%d, want 20/10", cfg.Database.MaxOpenConns, cfg.Database.MaxIdleConns)
	}
	if cfg.Database.ConnMaxLifetimeSeconds != 600 {
		t.Errorf("ConnMaxLifetimeSeconds = %d, want 600", cfg.Database.ConnMaxLifetimeSeconds)
	}
}

func TestEmptyDatabaseDSNIsAllowed(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
`)
	t.Setenv("OPSFLOW_DATABASE_DSN", "")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}
	if cfg.Database.DSN != "" {
		t.Errorf("Database.DSN = %q, want empty", cfg.Database.DSN)
	}
}

func TestKubernetesDefaultsAndOverrides(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Kubernetes.Enabled || cfg.Kubernetes.TimeoutSeconds != 10 || cfg.Kubernetes.Kubeconfig != "" || cfg.Kubernetes.Namespace != "" {
		t.Errorf("unexpected kubernetes defaults: %#v", cfg.Kubernetes)
	}

	path = writeConfig(t, `
server:
  addr: ":8080"
kubernetes:
  enabled: true
  kubeconfig: /tmp/kubeconfig
  namespace: ops
  timeout_seconds: 3
`)
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Kubernetes.Enabled || cfg.Kubernetes.Kubeconfig != "/tmp/kubeconfig" || cfg.Kubernetes.Namespace != "ops" || cfg.Kubernetes.TimeoutSeconds != 3 {
		t.Errorf("unexpected kubernetes config: %#v", cfg.Kubernetes)
	}

	t.Setenv("OPSFLOW_KUBERNETES_ENABLED", "false")
	t.Setenv("OPSFLOW_KUBERNETES_NAMESPACE", "prod")
	t.Setenv("OPSFLOW_KUBERNETES_TIMEOUT_SECONDS", "20")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() with env error = %v", err)
	}
	if cfg.Kubernetes.Enabled || cfg.Kubernetes.Namespace != "prod" || cfg.Kubernetes.TimeoutSeconds != 20 {
		t.Errorf("unexpected kubernetes overrides: %#v", cfg.Kubernetes)
	}
}

func TestKubernetesInvalidConfig(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
kubernetes:
  timeout_seconds: 0
`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "kubernetes.timeout_seconds") {
		t.Errorf("Load() error = %v, want kubernetes.timeout_seconds error", err)
	}
	t.Setenv("OPSFLOW_KUBERNETES_ENABLED", "notabool")
	path = writeConfig(t, `
server:
  addr: ":8080"
`)
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "OPSFLOW_KUBERNETES_ENABLED") {
		t.Errorf("Load() error = %v, want OPSFLOW_KUBERNETES_ENABLED error", err)
	}
}

func TestPrometheusDefaultsAndOverrides(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Prometheus.Enabled || cfg.Prometheus.URL != "" || cfg.Prometheus.TimeoutSeconds != 10 || cfg.Prometheus.BearerToken != "" {
		t.Errorf("unexpected prometheus defaults: %#v", cfg.Prometheus)
	}

	path = writeConfig(t, `
server:
  addr: ":8080"
prometheus:
  enabled: true
  url: "http://127.0.0.1:9090"
  username: "opsflow"
  password: "secret"
  timeout_seconds: 3
`)
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Prometheus.Enabled || cfg.Prometheus.URL != "http://127.0.0.1:9090" || cfg.Prometheus.Username != "opsflow" || cfg.Prometheus.Password != "secret" || cfg.Prometheus.TimeoutSeconds != 3 {
		t.Errorf("unexpected prometheus config: %#v", cfg.Prometheus)
	}

	t.Setenv("OPSFLOW_PROMETHEUS_ENABLED", "false")
	t.Setenv("OPSFLOW_PROMETHEUS_URL", "http://prom:9090")
	t.Setenv("OPSFLOW_PROMETHEUS_USERNAME", "")
	t.Setenv("OPSFLOW_PROMETHEUS_BEARER_TOKEN", "my-token")
	t.Setenv("OPSFLOW_PROMETHEUS_TIMEOUT_SECONDS", "20")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() with env error = %v", err)
	}
	if cfg.Prometheus.Enabled || cfg.Prometheus.URL != "http://prom:9090" || cfg.Prometheus.BearerToken != "my-token" || cfg.Prometheus.TimeoutSeconds != 20 {
		t.Errorf("unexpected prometheus overrides: %#v", cfg.Prometheus)
	}
}

func TestPrometheusInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		envKey  string
		envVal  string
		wantErr string
	}{
		{
			name:    "timeout zero",
			yaml:    "server:\n  addr: \":8080\"\nprometheus:\n  timeout_seconds: 0\n",
			wantErr: "prometheus.timeout_seconds",
		},
		{
			name:    "enabled without url",
			yaml:    "server:\n  addr: \":8080\"\nprometheus:\n  enabled: true\n",
			wantErr: "prometheus.url",
		},
		{
			name:    "both auth methods",
			yaml:    "server:\n  addr: \":8080\"\nprometheus:\n  username: u\n  bearer_token: t\n",
			wantErr: "mutually exclusive",
		},
		{
			name:    "invalid env bool",
			yaml:    "server:\n  addr: \":8080\"\n",
			envKey:  "OPSFLOW_PROMETHEUS_ENABLED",
			envVal:  "notabool",
			wantErr: "OPSFLOW_PROMETHEUS_ENABLED",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envKey != "" {
				t.Setenv(tc.envKey, tc.envVal)
			}
			path := writeConfig(t, tc.yaml)
			if _, err := Load(path); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Load() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestJenkinsDefaultsAndOverrides(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Jenkins.Enabled || cfg.Jenkins.URL != "" || cfg.Jenkins.TimeoutSeconds != 10 || cfg.Jenkins.MaxLogBytes != 65536 || cfg.Jenkins.WebhookSecret != "" {
		t.Errorf("unexpected jenkins defaults: %#v", cfg.Jenkins)
	}

	path = writeConfig(t, `
server:
  addr: ":8080"
jenkins:
  enabled: true
  url: "http://127.0.0.1:8080"
  username: "opsflow"
  api_token: "secret-token"
  webhook_secret: "hook-secret"
  timeout_seconds: 4
  max_log_bytes: 1024
`)
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Jenkins.Enabled || cfg.Jenkins.URL != "http://127.0.0.1:8080" || cfg.Jenkins.Username != "opsflow" || cfg.Jenkins.APIToken != "secret-token" || cfg.Jenkins.WebhookSecret != "hook-secret" || cfg.Jenkins.TimeoutSeconds != 4 || cfg.Jenkins.MaxLogBytes != 1024 {
		t.Errorf("unexpected jenkins config: %#v", cfg.Jenkins)
	}

	t.Setenv("OPSFLOW_JENKINS_ENABLED", "false")
	t.Setenv("OPSFLOW_JENKINS_URL", "http://jenkins:8080")
	t.Setenv("OPSFLOW_JENKINS_API_TOKEN", "env-token")
	t.Setenv("OPSFLOW_JENKINS_WEBHOOK_SECRET", "env-hook")
	t.Setenv("OPSFLOW_JENKINS_MAX_LOG_BYTES", "2048")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() with env error = %v", err)
	}
	if cfg.Jenkins.Enabled || cfg.Jenkins.URL != "http://jenkins:8080" || cfg.Jenkins.APIToken != "env-token" || cfg.Jenkins.WebhookSecret != "env-hook" || cfg.Jenkins.MaxLogBytes != 2048 {
		t.Errorf("unexpected jenkins overrides: %#v", cfg.Jenkins)
	}
}

func TestJenkinsInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		envKey  string
		envVal  string
		wantErr string
	}{
		{
			name:    "timeout zero",
			yaml:    "server:\n  addr: \":8080\"\njenkins:\n  timeout_seconds: 0\n",
			wantErr: "jenkins.timeout_seconds",
		},
		{
			name:    "max_log_bytes zero",
			yaml:    "server:\n  addr: \":8080\"\njenkins:\n  max_log_bytes: 0\n",
			wantErr: "jenkins.max_log_bytes",
		},
		{
			name:    "enabled without url",
			yaml:    "server:\n  addr: \":8080\"\njenkins:\n  enabled: true\n",
			wantErr: "jenkins.url",
		},
		{
			name:    "username without api_token",
			yaml:    "server:\n  addr: \":8080\"\njenkins:\n  username: opsflow\n",
			wantErr: "must both be set",
		},
		{
			name:    "invalid env bool",
			yaml:    "server:\n  addr: \":8080\"\n",
			envKey:  "OPSFLOW_JENKINS_ENABLED",
			envVal:  "notabool",
			wantErr: "OPSFLOW_JENKINS_ENABLED",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envKey != "" {
				t.Setenv(tc.envKey, tc.envVal)
			}
			path := writeConfig(t, tc.yaml)
			if _, err := Load(path); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Load() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestReleaseDefaultsAndOverrides(t *testing.T) {
	path := writeConfig(t, `
server:
  addr: ":8080"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Release.Enabled || cfg.Release.WorkflowID != "" || cfg.Release.TriggerOnStatus != "SUCCESS" || len(cfg.Release.JobWorkflows) != 0 {
		t.Errorf("unexpected release defaults: %#v", cfg.Release)
	}

	path = writeConfig(t, `
server:
  addr: ":8080"
jenkins:
  webhook_secret: "hook-secret"
release:
  enabled: true
  workflow_id: "wf-default"
  job_workflows:
    deploy-app: "wf-app"
  trigger_on_status: success
`)
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Release.Enabled || cfg.Release.WorkflowID != "wf-default" || cfg.Release.JobWorkflows["deploy-app"] != "wf-app" || cfg.Release.TriggerOnStatus != "success" {
		t.Errorf("unexpected release config: %#v", cfg.Release)
	}

	t.Setenv("OPSFLOW_RELEASE_ENABLED", "false")
	t.Setenv("OPSFLOW_RELEASE_WORKFLOW_ID", "wf-env")
	t.Setenv("OPSFLOW_RELEASE_TRIGGER_ON_STATUS", "COMPLETED")
	cfg, err = Load(path)
	if err != nil {
		t.Fatalf("Load() with env error = %v", err)
	}
	if cfg.Release.Enabled || cfg.Release.WorkflowID != "wf-env" || cfg.Release.TriggerOnStatus != "COMPLETED" {
		t.Errorf("unexpected release overrides: %#v", cfg.Release)
	}
}

func TestReleaseInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		envKey  string
		envVal  string
		wantErr string
	}{
		{
			name: "enabled without webhook secret",
			yaml: `
server:
  addr: ":8080"
release:
  enabled: true
  workflow_id: wf-1
`,
			wantErr: "jenkins.webhook_secret",
		},
		{
			name: "enabled without workflow mapping",
			yaml: `
server:
  addr: ":8080"
jenkins:
  webhook_secret: s
release:
  enabled: true
`,
			wantErr: "release.workflow_id or release.job_workflows",
		},
		{
			name: "empty job mapping value",
			yaml: `
server:
  addr: ":8080"
jenkins:
  webhook_secret: s
release:
  enabled: true
  job_workflows:
    deploy-app: ""
`,
			wantErr: "non-empty job names and workflow IDs",
		},
		{
			name: "invalid env bool",
			yaml: `
server:
  addr: ":8080"
`,
			envKey:  "OPSFLOW_RELEASE_ENABLED",
			envVal:  "notabool",
			wantErr: "OPSFLOW_RELEASE_ENABLED",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.envKey != "" {
				t.Setenv(tc.envKey, tc.envVal)
			}
			path := writeConfig(t, tc.yaml)
			if _, err := Load(path); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Load() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}
