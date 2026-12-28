// Package config loads OpsFlow configuration from YAML files and environment variables.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// DefaultPath is the configuration file used when neither -config nor OPSFLOW_CONFIG is set.
	DefaultPath = "configs/config.yaml"
	// EnvConfigPath overrides the configuration file path.
	EnvConfigPath = "OPSFLOW_CONFIG"
)

// Config is the root configuration for OpsFlow.
type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Log        LogConfig        `yaml:"log"`
	Database   DatabaseConfig   `yaml:"database"`
	Kubernetes KubernetesConfig `yaml:"kubernetes"`
	Prometheus PrometheusConfig `yaml:"prometheus"`
	Jenkins    JenkinsConfig    `yaml:"jenkins"`
	Release    ReleaseConfig    `yaml:"release"`
}

// ServerConfig contains HTTP server settings.
type ServerConfig struct {
	Addr                   string `yaml:"addr"`
	ReadTimeoutSeconds     int    `yaml:"read_timeout_seconds"`
	WriteTimeoutSeconds    int    `yaml:"write_timeout_seconds"`
	IdleTimeoutSeconds     int    `yaml:"idle_timeout_seconds"`
	ShutdownTimeoutSeconds int    `yaml:"shutdown_timeout_seconds"`
}

// LogConfig contains structured logging settings.
type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// DatabaseConfig contains PostgreSQL connection settings.
// An empty DSN disables database initialization.
type DatabaseConfig struct {
	DSN                    string `yaml:"dsn"`
	MaxOpenConns           int    `yaml:"max_open_conns"`
	MaxIdleConns           int    `yaml:"max_idle_conns"`
	ConnMaxLifetimeSeconds int    `yaml:"conn_max_lifetime_seconds"`
}

// KubernetesConfig contains Kubernetes client settings.
// Tools are registered only when Enabled is true.
type KubernetesConfig struct {
	Enabled        bool   `yaml:"enabled"`
	Kubeconfig     string `yaml:"kubeconfig"`
	Namespace      string `yaml:"namespace"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
}

// PrometheusConfig contains Prometheus HTTP API client settings.
// Tools are registered only when Enabled is true.
type PrometheusConfig struct {
	Enabled        bool   `yaml:"enabled"`
	URL            string `yaml:"url"`
	Username       string `yaml:"username"`
	Password       string `yaml:"password"`
	BearerToken    string `yaml:"bearer_token"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
}

// JenkinsConfig contains Jenkins REST API client and webhook settings.
// Tools are registered only when Enabled is true.
type JenkinsConfig struct {
	Enabled        bool   `yaml:"enabled"`
	URL            string `yaml:"url"`
	Username       string `yaml:"username"`
	APIToken       string `yaml:"api_token"`
	WebhookSecret  string `yaml:"webhook_secret"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
	MaxLogBytes    int    `yaml:"max_log_bytes"`
}

// ReleaseConfig controls automatic workflow triggering from Jenkins webhooks.
type ReleaseConfig struct {
	Enabled         bool              `yaml:"enabled"`
	WorkflowID      string            `yaml:"workflow_id"`
	JobWorkflows    map[string]string `yaml:"job_workflows"`
	TriggerOnStatus string            `yaml:"trigger_on_status"`
}

// Default returns the built-in baseline configuration.
func Default() Config {
	return Config{
		Server: ServerConfig{
			Addr:                   ":8080",
			ReadTimeoutSeconds:     5,
			WriteTimeoutSeconds:    10,
			IdleTimeoutSeconds:     60,
			ShutdownTimeoutSeconds: 10,
		},
		Log: LogConfig{
			Level:  "info",
			Format: "json",
		},
		Database: DatabaseConfig{
			DSN:                    "",
			MaxOpenConns:           10,
			MaxIdleConns:           5,
			ConnMaxLifetimeSeconds: 300,
		},
		Kubernetes: KubernetesConfig{
			Enabled:        false,
			Kubeconfig:     "",
			Namespace:      "",
			TimeoutSeconds: 10,
		},
		Prometheus: PrometheusConfig{
			Enabled:        false,
			URL:            "",
			Username:       "",
			Password:       "",
			BearerToken:    "",
			TimeoutSeconds: 10,
		},
		Jenkins: JenkinsConfig{
			Enabled:        false,
			URL:            "",
			Username:       "",
			APIToken:       "",
			WebhookSecret:  "",
			TimeoutSeconds: 10,
			MaxLogBytes:    65536,
		},
		Release: ReleaseConfig{
			Enabled:         false,
			WorkflowID:      "",
			JobWorkflows:    nil,
			TriggerOnStatus: "SUCCESS",
		},
	}
}

// Path returns the configuration file path from the environment, or the default path.
func Path() string {
	if path := strings.TrimSpace(os.Getenv(EnvConfigPath)); path != "" {
		return path
	}
	return DefaultPath
}

// Load reads a YAML configuration file, applies environment overrides, and validates the result.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		return Config{}, errors.New("config path is empty")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	cfg := Default()
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %q: %w", path, err)
	}

	if err := applyEnv(&cfg); err != nil {
		return Config{}, fmt.Errorf("apply environment overrides: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, nil
}

func applyEnv(cfg *Config) error {
	overrides := []struct {
		name  string
		apply func(string) error
	}{
		{"OPSFLOW_SERVER_ADDR", func(v string) error { return setStringField(&cfg.Server.Addr, "addr", v) }},
		{"OPSFLOW_SERVER_READ_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Server.ReadTimeoutSeconds, "read_timeout_seconds", v)
		}},
		{"OPSFLOW_SERVER_WRITE_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Server.WriteTimeoutSeconds, "write_timeout_seconds", v)
		}},
		{"OPSFLOW_SERVER_IDLE_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Server.IdleTimeoutSeconds, "idle_timeout_seconds", v)
		}},
		{"OPSFLOW_SERVER_SHUTDOWN_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Server.ShutdownTimeoutSeconds, "shutdown_timeout_seconds", v)
		}},
		{"OPSFLOW_LOG_LEVEL", func(v string) error { return setStringField(&cfg.Log.Level, "log.level", v) }},
		{"OPSFLOW_LOG_FORMAT", func(v string) error { return setStringField(&cfg.Log.Format, "log.format", v) }},
		{"OPSFLOW_DATABASE_DSN", func(v string) error { return setStringAllowEmpty(&cfg.Database.DSN, "database.dsn", v) }},
		{"OPSFLOW_DATABASE_MAX_OPEN_CONNS", func(v string) error {
			return setPositiveIntField(&cfg.Database.MaxOpenConns, "max_open_conns", v)
		}},
		{"OPSFLOW_DATABASE_MAX_IDLE_CONNS", func(v string) error {
			return setPositiveIntField(&cfg.Database.MaxIdleConns, "max_idle_conns", v)
		}},
		{"OPSFLOW_DATABASE_CONN_MAX_LIFETIME_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Database.ConnMaxLifetimeSeconds, "conn_max_lifetime_seconds", v)
		}},
		{"OPSFLOW_KUBERNETES_ENABLED", func(v string) error { return setBoolField(&cfg.Kubernetes.Enabled, "kubernetes.enabled", v) }},
		{"OPSFLOW_KUBERNETES_KUBECONFIG", func(v string) error {
			return setStringAllowEmpty(&cfg.Kubernetes.Kubeconfig, "kubernetes.kubeconfig", v)
		}},
		{"OPSFLOW_KUBERNETES_NAMESPACE", func(v string) error {
			return setStringAllowEmpty(&cfg.Kubernetes.Namespace, "kubernetes.namespace", v)
		}},
		{"OPSFLOW_KUBERNETES_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Kubernetes.TimeoutSeconds, "kubernetes.timeout_seconds", v)
		}},
		{"OPSFLOW_PROMETHEUS_ENABLED", func(v string) error { return setBoolField(&cfg.Prometheus.Enabled, "prometheus.enabled", v) }},
		{"OPSFLOW_PROMETHEUS_URL", func(v string) error {
			return setStringAllowEmpty(&cfg.Prometheus.URL, "prometheus.url", v)
		}},
		{"OPSFLOW_PROMETHEUS_USERNAME", func(v string) error {
			return setStringAllowEmpty(&cfg.Prometheus.Username, "prometheus.username", v)
		}},
		{"OPSFLOW_PROMETHEUS_PASSWORD", func(v string) error {
			cfg.Prometheus.Password = v
			return nil
		}},
		{"OPSFLOW_PROMETHEUS_BEARER_TOKEN", func(v string) error {
			return setStringAllowEmpty(&cfg.Prometheus.BearerToken, "prometheus.bearer_token", v)
		}},
		{"OPSFLOW_PROMETHEUS_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Prometheus.TimeoutSeconds, "prometheus.timeout_seconds", v)
		}},
		{"OPSFLOW_JENKINS_ENABLED", func(v string) error { return setBoolField(&cfg.Jenkins.Enabled, "jenkins.enabled", v) }},
		{"OPSFLOW_JENKINS_URL", func(v string) error {
			return setStringAllowEmpty(&cfg.Jenkins.URL, "jenkins.url", v)
		}},
		{"OPSFLOW_JENKINS_USERNAME", func(v string) error {
			return setStringAllowEmpty(&cfg.Jenkins.Username, "jenkins.username", v)
		}},
		{"OPSFLOW_JENKINS_API_TOKEN", func(v string) error {
			cfg.Jenkins.APIToken = v
			return nil
		}},
		{"OPSFLOW_JENKINS_WEBHOOK_SECRET", func(v string) error {
			cfg.Jenkins.WebhookSecret = v
			return nil
		}},
		{"OPSFLOW_JENKINS_TIMEOUT_SECONDS", func(v string) error {
			return setPositiveIntField(&cfg.Jenkins.TimeoutSeconds, "jenkins.timeout_seconds", v)
		}},
		{"OPSFLOW_JENKINS_MAX_LOG_BYTES", func(v string) error {
			return setPositiveIntField(&cfg.Jenkins.MaxLogBytes, "jenkins.max_log_bytes", v)
		}},
		{"OPSFLOW_RELEASE_ENABLED", func(v string) error { return setBoolField(&cfg.Release.Enabled, "release.enabled", v) }},
		{"OPSFLOW_RELEASE_WORKFLOW_ID", func(v string) error {
			return setStringAllowEmpty(&cfg.Release.WorkflowID, "release.workflow_id", v)
		}},
		{"OPSFLOW_RELEASE_TRIGGER_ON_STATUS", func(v string) error {
			return setStringField(&cfg.Release.TriggerOnStatus, "release.trigger_on_status", v)
		}},
	}

	for _, override := range overrides {
		value, ok := os.LookupEnv(override.name)
		if !ok {
			continue
		}
		if err := override.apply(value); err != nil {
			return fmt.Errorf("%s: %w", override.name, err)
		}
	}
	return nil
}

func setStringField(dst *string, field, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("%s must not be empty", field)
	}
	*dst = value
	return nil
}

func setStringAllowEmpty(dst *string, field, value string) error {
	*dst = strings.TrimSpace(value)
	return nil
}

func setBoolField(dst *bool, field, value string) error {
	v, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("%s must be a boolean: %w", field, err)
	}
	*dst = v
	return nil
}

func setPositiveIntField(dst *int, field, value string) error {
	value = strings.TrimSpace(value)
	n, err := strconv.Atoi(value)
	if err != nil {
		return fmt.Errorf("%s must be an integer: %w", field, err)
	}
	if n <= 0 {
		return fmt.Errorf("%s must be greater than zero", field)
	}
	*dst = n
	return nil
}

// Validate checks that all configuration values are usable.
func (c *Config) Validate() error {
	c.Server.Addr = strings.TrimSpace(c.Server.Addr)
	if c.Server.Addr == "" {
		return errors.New("server.addr is required")
	}
	if c.Server.ReadTimeoutSeconds <= 0 {
		return errors.New("server.read_timeout_seconds must be greater than zero")
	}
	if c.Server.WriteTimeoutSeconds <= 0 {
		return errors.New("server.write_timeout_seconds must be greater than zero")
	}
	if c.Server.IdleTimeoutSeconds <= 0 {
		return errors.New("server.idle_timeout_seconds must be greater than zero")
	}
	if c.Server.ShutdownTimeoutSeconds <= 0 {
		return errors.New("server.shutdown_timeout_seconds must be greater than zero")
	}

	if c.Database.MaxOpenConns <= 0 {
		return errors.New("database.max_open_conns must be greater than zero")
	}
	if c.Database.MaxIdleConns <= 0 {
		return errors.New("database.max_idle_conns must be greater than zero")
	}
	if c.Database.MaxIdleConns > c.Database.MaxOpenConns {
		return errors.New("database.max_idle_conns must not exceed max_open_conns")
	}
	if c.Database.ConnMaxLifetimeSeconds <= 0 {
		return errors.New("database.conn_max_lifetime_seconds must be greater than zero")
	}
	if c.Kubernetes.TimeoutSeconds <= 0 {
		return errors.New("kubernetes.timeout_seconds must be greater than zero")
	}
	if c.Prometheus.TimeoutSeconds <= 0 {
		return errors.New("prometheus.timeout_seconds must be greater than zero")
	}
	if c.Prometheus.Enabled && strings.TrimSpace(c.Prometheus.URL) == "" {
		return errors.New("prometheus.url is required when prometheus.enabled is true")
	}
	if strings.TrimSpace(c.Prometheus.Username) != "" && strings.TrimSpace(c.Prometheus.BearerToken) != "" {
		return errors.New("prometheus.username and prometheus.bearer_token are mutually exclusive")
	}
	if c.Jenkins.TimeoutSeconds <= 0 {
		return errors.New("jenkins.timeout_seconds must be greater than zero")
	}
	if c.Jenkins.MaxLogBytes <= 0 {
		return errors.New("jenkins.max_log_bytes must be greater than zero")
	}
	if c.Jenkins.Enabled && strings.TrimSpace(c.Jenkins.URL) == "" {
		return errors.New("jenkins.url is required when jenkins.enabled is true")
	}
	if (strings.TrimSpace(c.Jenkins.Username) == "") != (c.Jenkins.APIToken == "") {
		return errors.New("jenkins.username and jenkins.api_token must both be set or both be empty")
	}
	c.Release.WorkflowID = strings.TrimSpace(c.Release.WorkflowID)
	c.Release.TriggerOnStatus = strings.TrimSpace(c.Release.TriggerOnStatus)
	if c.Release.TriggerOnStatus == "" {
		c.Release.TriggerOnStatus = "SUCCESS"
	}
	if c.Release.Enabled {
		if c.Jenkins.WebhookSecret == "" {
			return errors.New("jenkins.webhook_secret is required when release.enabled is true")
		}
		if c.Release.WorkflowID == "" && len(c.Release.JobWorkflows) == 0 {
			return errors.New("release.workflow_id or release.job_workflows is required when release.enabled is true")
		}
		for job, id := range c.Release.JobWorkflows {
			if strings.TrimSpace(job) == "" || strings.TrimSpace(id) == "" {
				return errors.New("release.job_workflows must have non-empty job names and workflow IDs")
			}
		}
	}

	c.Log.Level = strings.ToLower(strings.TrimSpace(c.Log.Level))
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level %q is not supported", c.Log.Level)
	}

	c.Log.Format = strings.ToLower(strings.TrimSpace(c.Log.Format))
	switch c.Log.Format {
	case "json", "text":
	default:
		return fmt.Errorf("log.format %q is not supported", c.Log.Format)
	}
	return nil
}
