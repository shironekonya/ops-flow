package report

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"opsflow/internal/model"
)

// Build aggregates one finished workflow run and its step runs into a
// deterministic health report. Hard failure rules:
//
//   - the run ended FAILED (or has failed steps) or CANCELLED;
//   - any kubernetes.release_check step reported healthy=false (includes timeouts);
//   - any kubernetes.diagnose step reported healthy=false;
//   - any prometheus.metrics_check step reported healthy=false (includes no_data);
//   - the run is SUCCESS but no supported health check output was found.
//
// The result is failed when at least one reason exists, otherwise passed.
func Build(run *model.WorkflowRun, steps []model.StepRun, now time.Time) *Report {
	if run == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	toolByStep := make(map[string]string, len(run.Steps))
	order := make(map[string]int, len(run.Steps))
	for i, step := range run.Steps {
		toolByStep[step.ID] = step.Type
		order[step.ID] = i
	}

	ordered := append([]model.StepRun(nil), steps...)
	sort.SliceStable(ordered, func(i, j int) bool {
		oi, iOK := order[ordered[i].StepID]
		oj, jOK := order[ordered[j].StepID]
		if iOK && jOK {
			return oi < oj
		}
		if iOK != jOK {
			return iOK
		}
		return ordered[i].StepID < ordered[j].StepID
	})

	rep := &Report{
		RunID:       run.ID,
		WorkflowID:  run.WorkflowID,
		RunStatus:   string(run.Status),
		Reasons:     []Reason{},
		Release:     releaseInfo(run.Input),
		FailedSteps: []StepFailure{},
		Kubernetes: KubernetesSummary{
			Checks:    []KubernetesCheck{},
			Diagnosis: []KubernetesDiagnosis{},
		},
		Prometheus:  PrometheusSummary{Checks: []PrometheusCheck{}},
		GeneratedAt: now,
	}
	if run.StartedAt != nil {
		started := run.StartedAt.UTC()
		rep.StartedAt = &started
	}
	if run.FinishedAt != nil {
		finished := run.FinishedAt.UTC()
		rep.FinishedAt = &finished
	}
	if run.StartedAt != nil && run.FinishedAt != nil && run.FinishedAt.After(*run.StartedAt) {
		rep.DurationMS = run.FinishedAt.Sub(*run.StartedAt).Milliseconds()
	}

	for _, stepRun := range ordered {
		tool := toolByStep[stepRun.StepID]
		if stepRun.Status == model.StatusFailed || stepRun.Status == model.StatusCancelled {
			failure := StepFailure{
				StepID:   stepRun.StepID,
				Tool:     tool,
				Status:   string(stepRun.Status),
				Attempts: stepRun.Attempts,
			}
			if stepRun.Error != nil {
				failure.Error = strings.TrimSpace(*stepRun.Error)
			}
			rep.FailedSteps = append(rep.FailedSteps, failure)
		}
		if stepRun.Status != model.StatusSuccess {
			continue
		}
		output, ok := asMap(stepRun.Output)
		if !ok || len(output) == 0 {
			continue
		}
		switch tool {
		case ToolKubernetesReleaseCheck:
			check, ok := parseReleaseCheck(stepRun.StepID, output)
			if !ok {
				continue
			}
			rep.Kubernetes.Checks = append(rep.Kubernetes.Checks, check)
			if !check.Healthy {
				rep.Reasons = append(rep.Reasons, Reason{
					Code:    ReasonKubernetesUnhealthy,
					Message: releaseCheckMessage(check),
				})
			}
		case ToolKubernetesDiagnose:
			diagnosis, ok := parseDiagnosis(stepRun.StepID, output)
			if !ok {
				continue
			}
			rep.Kubernetes.Diagnosis = append(rep.Kubernetes.Diagnosis, diagnosis)
			if !diagnosis.Healthy {
				rep.Reasons = append(rep.Reasons, Reason{
					Code:    ReasonDiagnosisUnhealthy,
					Message: diagnosisMessage(diagnosis),
				})
			}
		case ToolPrometheusMetricsCheck:
			check, ok := parseMetricsCheck(stepRun.StepID, output)
			if !ok {
				continue
			}
			rep.Prometheus.Checks = append(rep.Prometheus.Checks, check)
			if !check.Healthy {
				rep.Reasons = append(rep.Reasons, Reason{
					Code:    ReasonPromUnhealthy,
					Message: metricsCheckMessage(check),
				})
			}
		}
	}

	rep.Kubernetes.Checked = len(rep.Kubernetes.Checks) > 0 || len(rep.Kubernetes.Diagnosis) > 0
	rep.Kubernetes.Healthy = kubernetesHealthy(rep.Kubernetes)
	rep.Prometheus.Checked = len(rep.Prometheus.Checks) > 0
	rep.Prometheus.Healthy = prometheusHealthy(rep.Prometheus)

	switch {
	case run.Status == model.StatusFailed || (run.Status == model.StatusSuccess && len(rep.FailedSteps) > 0):
		message := "工作流执行失败"
		if len(rep.FailedSteps) > 0 {
			ids := make([]string, 0, len(rep.FailedSteps))
			for _, failed := range rep.FailedSteps {
				ids = append(ids, failed.StepID)
			}
			message += fmt.Sprintf("，失败步骤：%s", strings.Join(ids, ", "))
		}
		rep.Reasons = append([]Reason{{Code: ReasonRunFailed, Message: message}}, rep.Reasons...)
	case run.Status == model.StatusCancelled:
		rep.Reasons = append([]Reason{{Code: ReasonRunCancelled, Message: "工作流被取消"}}, rep.Reasons...)
	}
	if run.Status == model.StatusSuccess && !rep.Kubernetes.Checked && !rep.Prometheus.Checked {
		rep.Reasons = append(rep.Reasons, Reason{
			Code:    ReasonNoHealthChecks,
			Message: "工作流执行成功，但没有可汇总的健康检查结果",
		})
	}

	if len(rep.Reasons) > 0 {
		rep.Result = ResultFailed
		rep.Healthy = false
	} else {
		rep.Result = ResultPassed
		rep.Healthy = true
	}
	rep.Summary = buildSummary(rep)
	return rep
}

func kubernetesHealthy(summary KubernetesSummary) bool {
	if !summary.Checked {
		return false
	}
	for _, check := range summary.Checks {
		if !check.Healthy {
			return false
		}
	}
	for _, diagnosis := range summary.Diagnosis {
		if !diagnosis.Healthy {
			return false
		}
	}
	return true
}

func prometheusHealthy(summary PrometheusSummary) bool {
	if !summary.Checked {
		return false
	}
	for _, check := range summary.Checks {
		if !check.Healthy {
			return false
		}
	}
	return true
}

func buildSummary(rep *Report) string {
	if rep.Result == ResultPassed {
		parts := make([]string, 0, 3)
		if len(rep.Kubernetes.Checks) > 0 {
			parts = append(parts, fmt.Sprintf("Kubernetes 发布检查通过（%d 项）", len(rep.Kubernetes.Checks)))
		}
		if len(rep.Kubernetes.Diagnosis) > 0 {
			parts = append(parts, "Kubernetes 故障诊断无异常")
		}
		if len(rep.Prometheus.Checks) > 0 {
			parts = append(parts, "Prometheus 指标检查通过")
		}
		if len(parts) == 0 {
			return "发布验证通过"
		}
		return "发布验证通过：" + strings.Join(parts, "；")
	}
	messages := make([]string, 0, len(rep.Reasons))
	for _, reason := range rep.Reasons {
		messages = append(messages, reason.Message)
	}
	return "发布验证失败：" + strings.Join(messages, "；")
}

func releaseInfo(input model.JSONObject) *ReleaseInfo {
	if len(input) == 0 {
		return nil
	}
	info := &ReleaseInfo{
		JobName:     asString(input["job_name"]),
		BuildNumber: asInt(input["build_number"]),
		BuildStatus: asString(input["status"]),
		BuildURL:    asString(input["build_url"]),
		Application: asString(input["application"]),
		Environment: asString(input["environment"]),
	}
	if info.JobName == "" && info.BuildNumber == 0 && info.BuildStatus == "" &&
		info.BuildURL == "" && info.Application == "" && info.Environment == "" {
		return nil
	}
	return info
}

func parseReleaseCheck(stepID string, output map[string]any) (KubernetesCheck, bool) {
	healthy, ok := asBool(output["healthy"])
	if !ok {
		return KubernetesCheck{}, false
	}
	return KubernetesCheck{
		StepID:       stepID,
		Tool:         ToolKubernetesReleaseCheck,
		Healthy:      healthy,
		Status:       asString(output["status"]),
		Deployment:   asString(output["deployment"]),
		Namespace:    asString(output["namespace"]),
		TimedOut:     asBoolValue(output["timed_out"]),
		Attempts:     asInt(output["attempts"]),
		ElapsedMS:    asInt64(output["elapsed_ms"]),
		FailedChecks: asStringSlice(output["failed_checks"]),
		Reason:       asString(output["reason"]),
	}, true
}

func parseDiagnosis(stepID string, output map[string]any) (KubernetesDiagnosis, bool) {
	healthy, ok := asBool(output["healthy"])
	if !ok {
		return KubernetesDiagnosis{}, false
	}
	diagnosis := KubernetesDiagnosis{
		StepID:     stepID,
		Tool:       ToolKubernetesDiagnose,
		Healthy:    healthy,
		Deployment: asString(output["deployment"]),
		Namespace:  asString(output["namespace"]),
		FaultCount: asInt(output["fault_count"]),
		Faults:     []Fault{},
	}
	if items, ok := asSlice(output["faults"]); ok {
		for _, item := range items {
			faultMap, ok := asMap(item)
			if !ok {
				continue
			}
			diagnosis.Faults = append(diagnosis.Faults, Fault{
				Code:     asString(faultMap["code"]),
				Severity: asString(faultMap["severity"]),
				Resource: asString(faultMap["resource"]),
				Message:  asString(faultMap["message"]),
			})
		}
	}
	if diagnosis.FaultCount == 0 && len(diagnosis.Faults) > 0 {
		diagnosis.FaultCount = len(diagnosis.Faults)
	}
	return diagnosis, true
}

func parseMetricsCheck(stepID string, output map[string]any) (PrometheusCheck, bool) {
	healthy, ok := asBool(output["healthy"])
	if !ok {
		return PrometheusCheck{}, false
	}
	check := PrometheusCheck{
		StepID:        stepID,
		Tool:          ToolPrometheusMetricsCheck,
		Healthy:       healthy,
		Status:        asString(output["status"]),
		Reason:        asString(output["reason"]),
		Samples:       asInt(output["samples"]),
		ElapsedMS:     asInt64(output["elapsed_ms"]),
		FailedMetrics: asStringSlice(output["failed_metrics"]),
		NoDataMetrics: asStringSlice(output["no_data_metrics"]),
		Metrics:       []MetricCheck{},
	}
	if items, ok := asSlice(output["metrics"]); ok {
		for _, item := range items {
			metricMap, ok := asMap(item)
			if !ok {
				continue
			}
			metric := MetricCheck{
				Name:          asString(metricMap["name"]),
				Status:        asString(metricMap["status"]),
				Reason:        asString(metricMap["reason"]),
				Unit:          asString(metricMap["unit"]),
				Threshold:     asFloatValue(metricMap["threshold"]),
				ThresholdType: asString(metricMap["threshold_type"]),
				Message:       asString(metricMap["message"]),
			}
			if value, ok := asFloat(metricMap["value"]); ok {
				metric.Value = &value
			}
			check.Metrics = append(check.Metrics, metric)
		}
	}
	return check, true
}

func releaseCheckMessage(check KubernetesCheck) string {
	detail := strings.Join(check.FailedChecks, ", ")
	if detail == "" {
		detail = check.Reason
	}
	if detail == "" {
		detail = "未知检查项"
	}
	prefix := "Kubernetes 发布检查未通过"
	if check.TimedOut {
		prefix = "Kubernetes 发布检查超时"
	}
	return fmt.Sprintf("%s（步骤 %s%s）：%s", prefix, check.StepID, targetSuffix(check.Deployment, check.Namespace), detail)
}

func diagnosisMessage(diagnosis KubernetesDiagnosis) string {
	codes := make([]string, 0, len(diagnosis.Faults))
	for _, fault := range diagnosis.Faults {
		if fault.Code != "" {
			codes = append(codes, fault.Code)
		}
	}
	detail := strings.Join(codes, ", ")
	if detail == "" {
		detail = "未知故障"
	}
	return fmt.Sprintf("Kubernetes 故障诊断发现 %d 个故障（步骤 %s%s）：%s",
		diagnosis.FaultCount, diagnosis.StepID, targetSuffix(diagnosis.Deployment, diagnosis.Namespace), detail)
}

func metricsCheckMessage(check PrometheusCheck) string {
	if check.Status == "no_data" {
		return fmt.Sprintf("Prometheus 指标验证无数据（步骤 %s）：无数据指标 %s",
			check.StepID, joinOr(check.NoDataMetrics, check.Reason))
	}
	parts := make([]string, 0, 2)
	if len(check.FailedMetrics) > 0 {
		parts = append(parts, "失败指标 "+strings.Join(check.FailedMetrics, ", "))
	}
	if len(check.NoDataMetrics) > 0 {
		parts = append(parts, "无数据指标 "+strings.Join(check.NoDataMetrics, ", "))
	}
	detail := strings.Join(parts, "；")
	if detail == "" {
		detail = check.Reason
	}
	if detail == "" {
		detail = "未知原因"
	}
	return fmt.Sprintf("Prometheus 指标验证未通过（步骤 %s）：%s", check.StepID, detail)
}

func joinOr(values []string, fallback string) string {
	if len(values) > 0 {
		return strings.Join(values, ", ")
	}
	if fallback != "" {
		return fallback
	}
	return "未知"
}

func targetSuffix(deployment, namespace string) string {
	switch {
	case deployment != "" && namespace != "":
		return fmt.Sprintf("，Deployment %s/%s", namespace, deployment)
	case deployment != "":
		return fmt.Sprintf("，Deployment %s", deployment)
	case namespace != "":
		return fmt.Sprintf("，namespace %s", namespace)
	default:
		return ""
	}
}

func asMap(value any) (map[string]any, bool) {
	switch v := value.(type) {
	case map[string]any:
		return v, true
	case model.JSONObject:
		return map[string]any(v), true
	default:
		return nil, false
	}
}

func asSlice(value any) ([]any, bool) {
	switch v := value.(type) {
	case []any:
		return v, true
	case []map[string]any:
		result := make([]any, len(v))
		for i := range v {
			result[i] = v[i]
		}
		return result, true
	default:
		return nil, false
	}
}

func asBool(value any) (bool, bool) {
	v, ok := value.(bool)
	return v, ok
}

func asBoolValue(value any) bool {
	v, _ := value.(bool)
	return v
}

func asString(value any) string {
	v, _ := value.(string)
	return strings.TrimSpace(v)
}

func asStringSlice(value any) []string {
	result := []string{}
	switch v := value.(type) {
	case []string:
		for _, item := range v {
			if item = strings.TrimSpace(item); item != "" {
				result = append(result, item)
			}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				result = append(result, strings.TrimSpace(s))
			}
		}
	}
	return result
}

func asInt(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int32:
		return int(v)
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	}
	return 0
}

func asInt64(value any) int64 {
	switch v := value.(type) {
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
	}
	return 0
}

func asFloat(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func asFloatValue(value any) float64 {
	f, _ := asFloat(value)
	return f
}
