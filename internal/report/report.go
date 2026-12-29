// Package report builds and persists deterministic health reports for finished
// workflow runs. Reports aggregate Kubernetes release checks, Kubernetes
// fault diagnosis and Prometheus metrics verification into a single structured
// conclusion (passed or failed) without scoring or probabilistic rules.
package report

import "time"

// Report results and reason codes.
const (
	ResultPassed = "passed"
	ResultFailed = "failed"

	ReasonRunFailed           = "run_failed"
	ReasonRunCancelled        = "run_cancelled"
	ReasonKubernetesUnhealthy = "kubernetes_unhealthy"
	ReasonDiagnosisUnhealthy  = "diagnosis_unhealthy"
	ReasonPromUnhealthy       = "prometheus_unhealthy"
	ReasonNoHealthChecks      = "no_health_checks"
)

// Tool names whose outputs are aggregated into a health report.
const (
	ToolKubernetesReleaseCheck = "kubernetes.release_check"
	ToolKubernetesDiagnose     = "kubernetes.diagnose"
	ToolPrometheusMetricsCheck = "prometheus.metrics_check"
)

// Report is the structured diagnostic report of one workflow run.
type Report struct {
	RunID       string            `json:"run_id"`
	WorkflowID  string            `json:"workflow_id"`
	RunStatus   string            `json:"run_status"`
	Result      string            `json:"result"`
	Healthy     bool              `json:"healthy"`
	Reasons     []Reason          `json:"reasons"`
	Release     *ReleaseInfo      `json:"release,omitempty"`
	StartedAt   *time.Time        `json:"started_at,omitempty"`
	FinishedAt  *time.Time        `json:"finished_at,omitempty"`
	DurationMS  int64             `json:"duration_ms"`
	Kubernetes  KubernetesSummary `json:"kubernetes"`
	Prometheus  PrometheusSummary `json:"prometheus"`
	FailedSteps []StepFailure     `json:"failed_steps"`
	Summary     string            `json:"summary"`
	GeneratedAt time.Time         `json:"generated_at"`
}

// Reason explains one hard failure condition that contributes to a failed result.
type Reason struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ReleaseInfo carries the release event fields captured in the run input.
type ReleaseInfo struct {
	JobName     string `json:"job_name,omitempty"`
	BuildNumber int    `json:"build_number,omitempty"`
	BuildStatus string `json:"status,omitempty"`
	BuildURL    string `json:"build_url,omitempty"`
	Application string `json:"application,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// KubernetesSummary aggregates Kubernetes check and diagnosis outputs.
type KubernetesSummary struct {
	Checked   bool                  `json:"checked"`
	Healthy   bool                  `json:"healthy"`
	Checks    []KubernetesCheck     `json:"checks"`
	Diagnosis []KubernetesDiagnosis `json:"diagnosis"`
}

// KubernetesCheck summarizes one kubernetes.release_check step output.
type KubernetesCheck struct {
	StepID       string   `json:"step_id"`
	Tool         string   `json:"tool"`
	Healthy      bool     `json:"healthy"`
	Status       string   `json:"status,omitempty"`
	Deployment   string   `json:"deployment,omitempty"`
	Namespace    string   `json:"namespace,omitempty"`
	TimedOut     bool     `json:"timed_out"`
	Attempts     int      `json:"attempts,omitempty"`
	ElapsedMS    int64    `json:"elapsed_ms,omitempty"`
	FailedChecks []string `json:"failed_checks"`
	Reason       string   `json:"reason,omitempty"`
}

// KubernetesDiagnosis summarizes one kubernetes.diagnose step output.
type KubernetesDiagnosis struct {
	StepID     string  `json:"step_id"`
	Tool       string  `json:"tool"`
	Healthy    bool    `json:"healthy"`
	Deployment string  `json:"deployment,omitempty"`
	Namespace  string  `json:"namespace,omitempty"`
	FaultCount int     `json:"fault_count"`
	Faults     []Fault `json:"faults"`
}

// Fault is one fault detected by kubernetes.diagnose.
type Fault struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Resource string `json:"resource"`
	Message  string `json:"message"`
}

// PrometheusSummary aggregates Prometheus metrics verification outputs.
type PrometheusSummary struct {
	Checked bool              `json:"checked"`
	Healthy bool              `json:"healthy"`
	Checks  []PrometheusCheck `json:"checks"`
}

// PrometheusCheck summarizes one prometheus.metrics_check step output.
type PrometheusCheck struct {
	StepID        string        `json:"step_id"`
	Tool          string        `json:"tool"`
	Healthy       bool          `json:"healthy"`
	Status        string        `json:"status"`
	Reason        string        `json:"reason,omitempty"`
	Samples       int           `json:"samples,omitempty"`
	ElapsedMS     int64         `json:"elapsed_ms,omitempty"`
	FailedMetrics []string      `json:"failed_metrics"`
	NoDataMetrics []string      `json:"no_data_metrics"`
	Metrics       []MetricCheck `json:"metrics"`
}

// MetricCheck summarizes one metric inside a metrics_check output.
type MetricCheck struct {
	Name          string   `json:"name"`
	Status        string   `json:"status"`
	Reason        string   `json:"reason,omitempty"`
	Unit          string   `json:"unit,omitempty"`
	Value         *float64 `json:"value"`
	Threshold     float64  `json:"threshold"`
	ThresholdType string   `json:"threshold_type,omitempty"`
	Message       string   `json:"message,omitempty"`
}

// StepFailure records a failed or cancelled step.
type StepFailure struct {
	StepID   string `json:"step_id"`
	Tool     string `json:"tool,omitempty"`
	Status   string `json:"status"`
	Attempts int    `json:"attempts"`
	Error    string `json:"error,omitempty"`
}
