package notify

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"opsflow/internal/report"
)

// WeCom message size limits (bytes, UTF-8). Values are kept slightly below the
// documented limits to leave room for the truncation suffix.
const (
	wecomGroupMarkdownLimit = 4000
	wecomAppMarkdownLimit   = 2000
)

func reportTitle(rep *report.Report) string {
	prefix := "OpsFlow 发布验证失败"
	if rep.Result == report.ResultPassed {
		prefix = "OpsFlow 发布验证通过"
	}
	if rep.Release != nil && rep.Release.JobName != "" {
		return fmt.Sprintf("%s - %s", prefix, rep.Release.JobName)
	}
	return prefix
}

func resultLabel(result string) string {
	if result == report.ResultPassed {
		return "通过"
	}
	return "失败"
}

func passLabel(healthy bool) string {
	if healthy {
		return "通过"
	}
	return "未通过"
}

// renderMarkdown renders a concise Chinese markdown summary of the report for
// IM channels, truncated to maxBytes on a UTF-8 rune boundary.
func renderMarkdown(rep *report.Report, maxBytes int) string {
	if rep == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n", reportTitle(rep))
	fmt.Fprintf(&b, "**工作流**: `%s`\n", rep.WorkflowID)
	fmt.Fprintf(&b, "**Run**: `%s`\n", rep.RunID)
	statusLine := fmt.Sprintf("**执行状态**: %s  **结论**: %s", rep.RunStatus, resultLabel(rep.Result))
	if rep.DurationMS > 0 {
		statusLine += fmt.Sprintf("  **耗时**: %.1fs", float64(rep.DurationMS)/1000)
	}
	b.WriteString(statusLine + "\n")
	if release := rep.Release; release != nil {
		appEnv := joinNonEmpty(" / ", release.Application, release.Environment)
		if appEnv != "" {
			fmt.Fprintf(&b, "**应用/环境**: %s\n", appEnv)
		}
		buildParts := make([]string, 0, 3)
		if release.JobName != "" {
			buildParts = append(buildParts, release.JobName)
		}
		if release.BuildNumber > 0 {
			buildParts = append(buildParts, fmt.Sprintf("#%d", release.BuildNumber))
		}
		if release.BuildStatus != "" {
			buildParts = append(buildParts, "("+release.BuildStatus+")")
		}
		if len(buildParts) > 0 {
			fmt.Fprintf(&b, "**构建**: %s\n", strings.Join(buildParts, " "))
		}
		if release.BuildURL != "" {
			fmt.Fprintf(&b, "**构建链接**: %s\n", release.BuildURL)
		}
	}
	if rep.Summary != "" {
		fmt.Fprintf(&b, "**摘要**: %s\n", rep.Summary)
	}

	if len(rep.Reasons) > 0 {
		b.WriteString("\n**失败原因**\n")
		for _, reason := range rep.Reasons {
			fmt.Fprintf(&b, "- %s\n", reason.Message)
		}
	}

	if rep.Kubernetes.Checked {
		b.WriteString("\n**Kubernetes 检查**\n")
		for _, check := range rep.Kubernetes.Checks {
			line := fmt.Sprintf("- 步骤 %s：%s", check.StepID, passLabel(check.Healthy))
			if target := deploymentLabel(check.Namespace, check.Deployment); target != "" {
				line += "，" + target
			}
			if check.Status != "" {
				line += "，状态 " + check.Status
			}
			if len(check.FailedChecks) > 0 {
				line += "，未通过检查 " + strings.Join(check.FailedChecks, ", ")
			}
			b.WriteString(truncateText(line, 240) + "\n")
		}
		for _, diagnosis := range rep.Kubernetes.Diagnosis {
			line := fmt.Sprintf("- 步骤 %s：%s，故障 %d 个", diagnosis.StepID, passLabel(diagnosis.Healthy), diagnosis.FaultCount)
			if target := deploymentLabel(diagnosis.Namespace, diagnosis.Deployment); target != "" {
				line += "，" + target
			}
			if len(diagnosis.Faults) > 0 {
				codes := make([]string, 0, len(diagnosis.Faults))
				for _, fault := range diagnosis.Faults {
					if fault.Code != "" {
						codes = append(codes, fault.Code)
					}
				}
				if len(codes) > 0 {
					line += "（" + strings.Join(codes, ", ") + "）"
				}
			}
			b.WriteString(truncateText(line, 240) + "\n")
		}
	}

	if rep.Prometheus.Checked {
		b.WriteString("\n**Prometheus 指标检查**\n")
		for _, check := range rep.Prometheus.Checks {
			line := fmt.Sprintf("- 步骤 %s：%s", check.StepID, passLabel(check.Healthy))
			if check.Status != "" {
				line += fmt.Sprintf("（status=%s）", check.Status)
			}
			details := metricDetails(check)
			if len(details) > 0 {
				line += "：" + strings.Join(details, "、")
			} else if len(check.FailedMetrics) > 0 || len(check.NoDataMetrics) > 0 {
				names := append(append([]string{}, check.FailedMetrics...), check.NoDataMetrics...)
				line += "：" + strings.Join(names, ", ")
			}
			b.WriteString(truncateText(line, 240) + "\n")
		}
	}

	if len(rep.FailedSteps) > 0 {
		b.WriteString("\n**失败步骤**\n")
		for _, failed := range rep.FailedSteps {
			line := fmt.Sprintf("- %s", failed.StepID)
			if failed.Tool != "" {
				line += fmt.Sprintf("（%s）", failed.Tool)
			}
			line += "：" + failed.Status
			if failed.Attempts > 0 {
				line += fmt.Sprintf("，尝试 %d 次", failed.Attempts)
			}
			if failed.Error != "" {
				line += "，" + failed.Error
			}
			b.WriteString(truncateText(line, 240) + "\n")
		}
	}

	fmt.Fprintf(&b, "\n**详情**: `/api/v1/runs/%s/report`\n", rep.RunID)
	return truncateUTF8(b.String(), maxBytes)
}

func metricDetails(check report.PrometheusCheck) []string {
	details := make([]string, 0, len(check.Metrics))
	for _, metric := range check.Metrics {
		switch metric.Status {
		case "failed":
			detail := metric.Name
			if metric.Value != nil {
				detail += fmt.Sprintf("=%g%s", *metric.Value, unitSuffix(metric.Unit))
			}
			detail += fmt.Sprintf("（阈值 %g）", metric.Threshold)
			details = append(details, detail)
		case "no_data":
			details = append(details, metric.Name+"（无数据）")
		}
	}
	return details
}

func unitSuffix(unit string) string {
	if unit == "" {
		return ""
	}
	return " " + unit
}

func deploymentLabel(namespace, deployment string) string {
	switch {
	case namespace != "" && deployment != "":
		return fmt.Sprintf("Deployment %s/%s", namespace, deployment)
	case deployment != "":
		return "Deployment " + deployment
	case namespace != "":
		return "namespace " + namespace
	default:
		return ""
	}
}

func joinNonEmpty(sep string, values ...string) string {
	parts := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, sep)
}

func truncateText(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) <= maxRunes || maxRunes <= 0 {
		return value
	}
	return string(runes[:maxRunes]) + "..."
}

// truncateUTF8 shortens content to at most maxBytes without splitting runes.
func truncateUTF8(content string, maxBytes int) string {
	if maxBytes <= 0 || len(content) <= maxBytes {
		return content
	}
	suffix := "\n...(内容已截断)"
	if maxBytes <= len(suffix) {
		return ""
	}
	limit := maxBytes - len(suffix)
	var b strings.Builder
	used := 0
	for _, r := range content {
		size := utf8.RuneLen(r)
		if used+size > limit {
			break
		}
		b.WriteRune(r)
		used += size
	}
	return b.String() + suffix
}
