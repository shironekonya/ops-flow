package notify

import (
	"strings"
	"testing"
	"unicode/utf8"

	"opsflow/internal/report"
)

func sampleReport() *report.Report {
	return &report.Report{
		RunID:      "run-1",
		WorkflowID: "wf-1",
		RunStatus:  "FAILED",
		Result:     report.ResultFailed,
		Healthy:    false,
		Reasons: []report.Reason{
			{Code: report.ReasonRunFailed, Message: "工作流执行失败，失败步骤：readiness"},
			{Code: report.ReasonKubernetesUnhealthy, Message: "Kubernetes 发布检查超时（步骤 readiness，Deployment prod/deploy-app）：pods_ready"},
			{Code: report.ReasonPromUnhealthy, Message: "Prometheus 指标验证未通过（步骤 metrics）：失败指标 cpu, memory"},
		},
		Release: &report.ReleaseInfo{
			JobName:     "deploy-app",
			BuildNumber: 101,
			BuildStatus: "SUCCESS",
			BuildURL:    "https://jenkins.internal/job/deploy-app/101/",
			Application: "deploy-app",
			Environment: "prod",
		},
		DurationMS: 12345,
		Kubernetes: report.KubernetesSummary{
			Checked: true,
			Healthy: false,
			Checks: []report.KubernetesCheck{
				{
					StepID:       "readiness",
					Tool:         report.ToolKubernetesReleaseCheck,
					Healthy:      false,
					Status:       "timeout",
					Deployment:   "deploy-app",
					Namespace:    "prod",
					TimedOut:     true,
					FailedChecks: []string{"pods_ready", "restart_count"},
				},
			},
			Diagnosis: []report.KubernetesDiagnosis{
				{
					StepID:     "diagnose",
					Tool:       report.ToolKubernetesDiagnose,
					Healthy:    false,
					Deployment: "deploy-app",
					Namespace:  "prod",
					FaultCount: 1,
					Faults:     []report.Fault{{Code: "CRASH_LOOP_BACK_OFF"}},
				},
			},
		},
		Prometheus: report.PrometheusSummary{
			Checked: true,
			Healthy: false,
			Checks: []report.PrometheusCheck{
				{
					StepID:        "metrics",
					Tool:          report.ToolPrometheusMetricsCheck,
					Healthy:       false,
					Status:        "failed",
					FailedMetrics: []string{"cpu", "memory"},
					NoDataMetrics: []string{"availability"},
					Metrics: []report.MetricCheck{
						{Name: "availability", Status: "no_data", Threshold: 1, Unit: "ratio"},
						{Name: "cpu", Status: "failed", Reason: "threshold_exceeded", Unit: "cores", Value: floatPtr(2.5), Threshold: 1},
					},
				},
			},
		},
		FailedSteps: []report.StepFailure{
			{StepID: "readiness", Tool: report.ToolKubernetesReleaseCheck, Status: "FAILED", Attempts: 2, Error: "boom"},
		},
		Summary: "发布验证失败：Kubernetes 发布检查超时；Prometheus 指标验证未通过",
	}
}

func floatPtr(v float64) *float64 { return &v }

func TestRenderMarkdownFailedReport(t *testing.T) {
	content := renderMarkdown(sampleReport(), wecomGroupMarkdownLimit)
	wantLines := []string{
		"## OpsFlow 发布验证失败 - deploy-app",
		"**工作流**: `wf-1`",
		"**Run**: `run-1`",
		"**执行状态**: FAILED  **结论**: 失败  **耗时**: 12.3s",
		"**应用/环境**: deploy-app / prod",
		"**构建**: deploy-app #101 (SUCCESS)",
		"**构建链接**: https://jenkins.internal/job/deploy-app/101/",
		"**摘要**: 发布验证失败：Kubernetes 发布检查超时；Prometheus 指标验证未通过",
		"**失败原因**",
		"- 工作流执行失败，失败步骤：readiness",
		"- Kubernetes 发布检查超时（步骤 readiness，Deployment prod/deploy-app）：pods_ready",
		"**Kubernetes 检查**",
		"- 步骤 readiness：未通过，Deployment prod/deploy-app，状态 timeout，未通过检查 pods_ready, restart_count",
		"- 步骤 diagnose：未通过，故障 1 个，Deployment prod/deploy-app（CRASH_LOOP_BACK_OFF）",
		"**Prometheus 指标检查**",
		"- 步骤 metrics：未通过（status=failed）：availability（无数据）、cpu=2.5 cores（阈值 1）",
		"**失败步骤**",
		"- readiness（kubernetes.release_check）：FAILED，尝试 2 次，boom",
		"**详情**: `/api/v1/runs/run-1/report`",
	}
	for _, want := range wantLines {
		if !strings.Contains(content, want) {
			t.Errorf("markdown missing %q\n---\n%s", want, content)
		}
	}
}

func TestRenderMarkdownPassedReportMinimal(t *testing.T) {
	rep := &report.Report{
		RunID:      "run-2",
		WorkflowID: "wf-2",
		RunStatus:  "SUCCESS",
		Result:     report.ResultPassed,
		Healthy:    true,
		Summary:    "发布验证通过：Kubernetes 发布检查通过（1 项）",
		Kubernetes: report.KubernetesSummary{
			Checked: true,
			Healthy: true,
			Checks:  []report.KubernetesCheck{{StepID: "readiness", Healthy: true, Status: "ready"}},
		},
	}
	content := renderMarkdown(rep, wecomGroupMarkdownLimit)
	for _, want := range []string{
		"## OpsFlow 发布验证通过",
		"**结论**: 通过",
		"- 步骤 readiness：通过，状态 ready",
		"**详情**: `/api/v1/runs/run-2/report`",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("markdown missing %q\n---\n%s", want, content)
		}
	}
	for _, unexpected := range []string{"**失败原因**", "**失败步骤**", "**应用/环境**", "**构建**"} {
		if strings.Contains(content, unexpected) {
			t.Errorf("markdown should not contain %q\n---\n%s", unexpected, content)
		}
	}
}

func TestRenderMarkdownTruncatesByBytes(t *testing.T) {
	rep := sampleReport()
	long := strings.Repeat("发布验证失败原因很长", 400)
	rep.Reasons = []report.Reason{{Code: report.ReasonRunFailed, Message: long}}

	content := renderMarkdown(rep, 200)
	if len(content) > 200 {
		t.Errorf("len(content) = %d, want <= 200", len(content))
	}
	if !utf8.ValidString(content) {
		t.Error("truncated content is not valid UTF-8")
	}
	if !strings.HasSuffix(content, "\n...(内容已截断)") {
		t.Errorf("content should end with truncation suffix, got %q", content[len(content)-40:])
	}

	if got := truncateUTF8("short", 100); got != "short" {
		t.Errorf("truncateUTF8(short) = %q", got)
	}
	if got := truncateUTF8(long, 10); got != "" {
		t.Errorf("truncateUTF8 with tiny limit = %q, want empty", got)
	}
}

func TestTruncateTextCollapsesWhitespace(t *testing.T) {
	got := truncateText("line1\n  line2\t line3", 100)
	if got != "line1 line2 line3" {
		t.Errorf("truncateText = %q", got)
	}
	got = truncateText(strings.Repeat("测", 10), 4)
	if got != "测测测测..." {
		t.Errorf("truncateText rune limit = %q", got)
	}
}
