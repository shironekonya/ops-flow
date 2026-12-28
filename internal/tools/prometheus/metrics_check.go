package prometheus

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"opsflow/internal/model"
	"opsflow/internal/promclient"
)

// Metric names evaluated by prometheus.metrics_check.
const (
	metricAvailability  = "availability"
	metricHTTPErrorRate = "http_error_rate"
	metricCPU           = "cpu"
	metricMemory        = "memory"

	metricsCount = 4
)

// Defaults for prometheus.metrics_check. All thresholds and sampling options
// can be overridden per call, so workflows can tune them without code changes.
const (
	defaultMetricsSamples         = 3
	maxMetricsSamples             = 20
	defaultMetricsIntervalSeconds = 2.0
	minMetricsIntervalSeconds     = 0.001
	maxMetricsIntervalSeconds     = 3600.0
	minMetricsInterval            = time.Millisecond

	defaultAvailabilityMin    = 1.0
	defaultHTTPErrorRateMax   = 0.05
	defaultCPUMax             = 1.0
	defaultMemoryMaxMiB       = 512.0
	metricsCheckContextMargin = 15 * time.Second
)

// metricKind states whether higher or lower values are healthier.
type metricKind string

const (
	metricMin metricKind = "min" // value must be >= threshold (availability)
	metricMax metricKind = "max" // value must be <= threshold (error rate, CPU, memory)
)

func (k metricKind) String() string { return string(k) }

// metricSpec is one evaluated metric with its rendered PromQL and threshold.
type metricSpec struct {
	Name      string
	Query     string
	Unit      string
	Kind      metricKind
	Threshold float64
}

type metricThresholds struct {
	AvailabilityMin  float64
	HTTPErrorRateMax float64
	CPUMax           float64
	MemoryMaxMiB     float64
}

func defaultThresholds() metricThresholds {
	return metricThresholds{
		AvailabilityMin:  defaultAvailabilityMin,
		HTTPErrorRateMax: defaultHTTPErrorRateMax,
		CPUMax:           defaultCPUMax,
		MemoryMaxMiB:     defaultMemoryMaxMiB,
	}
}

type metricsCheckParams struct {
	labels            map[string]string
	specs             []metricSpec
	thresholds        metricThresholds
	samples           int
	interval          time.Duration
	baselineEnabled   bool
	baselineTime      time.Time
	baselineLookback  time.Duration
	baselineTolerance *float64
	perQuery          time.Duration
}

type baselineSample struct {
	value float64
	ok    bool
}

// metricsCheck samples all four core metrics several times, aggregates each
// with the median (so a single transient spike does not fail a release),
// applies thresholds and an optional pre-release baseline comparison, and
// reports missing metrics as structured no_data results instead of errors.
func metricsCheck(ctx context.Context, client *promclient.Client, input map[string]any) (map[string]any, error) {
	params, err := parseMetricsCheckParams(client, input)
	if err != nil {
		return nil, invalidInput(MetricsCheck, err.Error())
	}

	start := time.Now()
	baselineAt := time.Time{}
	if params.baselineEnabled {
		if params.baselineLookback > 0 {
			baselineAt = start.Add(-params.baselineLookback)
		} else {
			baselineAt = params.baselineTime
		}
	}

	baselines := make(map[string]baselineSample, len(params.specs))
	if params.baselineEnabled {
		for _, spec := range params.specs {
			value, ok, err := queryMetricValue(ctx, client, spec, baselineAt, params.perQuery)
			if err != nil {
				return nil, err
			}
			baselines[spec.Name] = baselineSample{value: value, ok: ok}
		}
	}

	values := make(map[string][]float64, len(params.specs))
	attempts := 0
	for i := 0; i < params.samples; i++ {
		if i > 0 {
			if err := waitInterval(ctx, params.interval); err != nil {
				return nil, err
			}
		}
		attempts++
		for _, spec := range params.specs {
			value, ok, err := queryMetricValue(ctx, client, spec, time.Time{}, params.perQuery)
			if err != nil {
				return nil, err
			}
			if ok {
				values[spec.Name] = append(values[spec.Name], value)
			}
		}
	}

	metricsOut := make([]map[string]any, 0, len(params.specs))
	failedMetrics := make([]string, 0)
	noDataMetrics := make([]string, 0)
	passedCount := 0

	for _, spec := range params.specs {
		sampleValues := values[spec.Name]
		if sampleValues == nil {
			sampleValues = []float64{}
		}
		item := map[string]any{
			"name":            spec.Name,
			"query":           spec.Query,
			"unit":            spec.Unit,
			"threshold_type":  spec.Kind.String(),
			"threshold":       spec.Threshold,
			"sample_values":   sampleValues,
			"data_points":     len(sampleValues),
			"missing_samples": params.samples - len(sampleValues),
		}

		var baselineOut map[string]any
		if params.baselineEnabled {
			baselineOut = emptyBaselineResult()
			if b, ok := baselines[spec.Name]; ok && b.ok {
				baselineOut["status"] = "ok"
				baselineOut["value"] = b.value
			}
		}

		if len(sampleValues) == 0 {
			item["status"] = "no_data"
			item["reason"] = "no_data"
			item["message"] = fmt.Sprintf("%s: no data in %d sample(s)", spec.Name, params.samples)
			item["threshold_exceeded"] = false
			item["baseline_degraded"] = false
			if baselineOut != nil {
				item["baseline"] = baselineOut
			}
			metricsOut = append(metricsOut, item)
			noDataMetrics = append(noDataMetrics, spec.Name)
			continue
		}

		stats := computeStats(sampleValues)
		item["min"] = stats.Min
		item["max"] = stats.Max
		item["mean"] = stats.Mean
		item["median"] = stats.Median
		item["value"] = stats.Median

		thresholdOK := stats.Median >= spec.Threshold
		if spec.Kind == metricMax {
			thresholdOK = stats.Median <= spec.Threshold
		}
		reasons := make([]string, 0, 2)
		messages := make([]string, 0, 2)
		if !thresholdOK {
			reasons = append(reasons, "threshold_exceeded")
			if spec.Kind == metricMin {
				messages = append(messages, fmt.Sprintf("%s median %.6g %s is below minimum %.6g", spec.Name, stats.Median, spec.Unit, spec.Threshold))
			} else {
				messages = append(messages, fmt.Sprintf("%s median %.6g %s exceeds maximum %.6g", spec.Name, stats.Median, spec.Unit, spec.Threshold))
			}
		}

		baselineDegraded := false
		if baselineOut != nil {
			b, degraded, msg := evaluateBaseline(spec, stats.Median, baselines[spec.Name], params.baselineTolerance)
			item["baseline"] = b
			baselineDegraded = degraded
			if degraded {
				reasons = append(reasons, "baseline_degraded")
				messages = append(messages, msg)
			}
		}

		item["threshold_exceeded"] = !thresholdOK
		item["baseline_degraded"] = baselineDegraded
		if len(reasons) > 0 {
			item["status"] = "failed"
			item["reason"] = strings.Join(reasons, ",")
			item["message"] = strings.Join(messages, "; ")
			failedMetrics = append(failedMetrics, spec.Name)
		} else {
			item["status"] = "passed"
			item["reason"] = "ok"
			item["message"] = fmt.Sprintf("%s median %.6g %s within threshold %.6g", spec.Name, stats.Median, spec.Unit, spec.Threshold)
			passedCount++
		}
		metricsOut = append(metricsOut, item)
	}

	status := "passed"
	reason := fmt.Sprintf("all %d metric checks passed", len(params.specs))
	if len(failedMetrics) > 0 {
		status = "failed"
		reason = fmt.Sprintf("%d of %d metric checks failed: %s", len(failedMetrics), len(params.specs), strings.Join(failedMetrics, ", "))
		if len(noDataMetrics) > 0 {
			reason += fmt.Sprintf("; no data: %s", strings.Join(noDataMetrics, ", "))
		}
	} else if len(noDataMetrics) > 0 {
		status = "no_data"
		reason = fmt.Sprintf("no metric data for: %s", strings.Join(noDataMetrics, ", "))
	}

	baselineSummary := map[string]any{"enabled": params.baselineEnabled}
	if params.baselineEnabled {
		baselineSummary["time"] = baselineAt.UTC().Format(time.RFC3339)
		if params.baselineTolerance != nil {
			baselineSummary["tolerance"] = *params.baselineTolerance
		} else {
			baselineSummary["tolerance"] = nil
		}
		baselineSummary["evaluated"] = params.baselineTolerance != nil
	}

	return map[string]any{
		"healthy":                 status == "passed",
		"status":                  status,
		"reason":                  reason,
		"labels":                  params.labels,
		"samples":                 params.samples,
		"attempts":                attempts,
		"sample_interval_seconds": params.interval.Seconds(),
		"elapsed_ms":              time.Since(start).Milliseconds(),
		"thresholds": map[string]any{
			"availability_min":    params.thresholds.AvailabilityMin,
			"http_error_rate_max": params.thresholds.HTTPErrorRateMax,
			"cpu_max":             params.thresholds.CPUMax,
			"memory_max_mib":      params.thresholds.MemoryMaxMiB,
		},
		"baseline":        baselineSummary,
		"metrics":         metricsOut,
		"failed_metrics":  failedMetrics,
		"no_data_metrics": noDataMetrics,
		"summary": map[string]any{
			"passed":  passedCount,
			"failed":  len(failedMetrics),
			"no_data": len(noDataMetrics),
		},
	}, nil
}

func parseMetricsCheckParams(client *promclient.Client, input map[string]any) (metricsCheckParams, error) {
	var params metricsCheckParams
	labels, err := labelsOf(input)
	if err != nil {
		return params, err
	}
	thresholds, err := parseThresholds(input["thresholds"])
	if err != nil {
		return params, err
	}
	samples, err := samplesOf(input)
	if err != nil {
		return params, err
	}
	interval, err := sampleIntervalOf(input)
	if err != nil {
		return params, err
	}
	baselineTime, hasBaselineTime, err := baselineTimeOf(input)
	if err != nil {
		return params, err
	}
	lookback, hasLookback, err := baselineLookbackOf(input)
	if err != nil {
		return params, err
	}
	if hasBaselineTime && hasLookback {
		return params, fmt.Errorf("baseline_time and baseline_lookback_seconds are mutually exclusive")
	}
	tolerance, err := baselineToleranceOf(input)
	if err != nil {
		return params, err
	}
	baselineEnabled := hasBaselineTime || hasLookback
	if tolerance != nil && !baselineEnabled {
		return params, fmt.Errorf("baseline_tolerance requires baseline_time or baseline_lookback_seconds")
	}
	perQuery := client.Timeout()
	if d, ok, err := timeoutOverride(input); err != nil {
		return params, err
	} else if ok {
		perQuery = d
	}
	specs, err := buildMetricSpecs(thresholds, labels)
	if err != nil {
		return params, err
	}
	params = metricsCheckParams{
		labels:            labels,
		specs:             specs,
		thresholds:        thresholds,
		samples:           samples,
		interval:          interval,
		baselineEnabled:   baselineEnabled,
		baselineTime:      baselineTime,
		baselineLookback:  lookback,
		baselineTolerance: tolerance,
		perQuery:          perQuery,
	}
	return params, nil
}

// labelsOf reads the optional labels object plus a shorthand namespace filter.
func labelsOf(input map[string]any) (map[string]string, error) {
	raw, err := stringMap(input, "labels")
	if err != nil {
		return nil, err
	}
	labels := make(map[string]string, len(raw)+1)
	for k, v := range raw {
		labels[k] = v
	}
	ns, err := optionalString(input, "namespace")
	if err != nil {
		return nil, err
	}
	if ns != "" {
		if existing, ok := labels["namespace"]; ok && existing != "" && existing != ns {
			return nil, fmt.Errorf("namespace %q conflicts with labels.namespace %q", ns, existing)
		}
		labels["namespace"] = ns
	}
	return labels, nil
}

func parseThresholds(raw any) (metricThresholds, error) {
	thresholds := defaultThresholds()
	if raw == nil {
		return thresholds, nil
	}
	var entries map[string]any
	switch value := raw.(type) {
	case model.JSONObject:
		entries = value
	case map[string]any:
		entries = value
	default:
		return thresholds, fmt.Errorf("thresholds must be an object")
	}
	for key, value := range entries {
		number, ok := toFloat(value)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
			return thresholds, fmt.Errorf("thresholds.%s must be a non-negative number", key)
		}
		switch key {
		case "availability_min":
			if number > 1 {
				return thresholds, fmt.Errorf("thresholds.availability_min must be between 0 and 1")
			}
			thresholds.AvailabilityMin = number
		case "http_error_rate_max":
			thresholds.HTTPErrorRateMax = number
		case "cpu_max":
			thresholds.CPUMax = number
		case "memory_max_mib":
			thresholds.MemoryMaxMiB = number
		default:
			return thresholds, fmt.Errorf("unknown threshold %q", key)
		}
	}
	return thresholds, nil
}

func samplesOf(input map[string]any) (int, error) {
	raw, ok := input["samples"]
	if !ok || raw == nil {
		return defaultMetricsSamples, nil
	}
	value, ok := toInt(raw)
	if !ok || value < 1 || value > maxMetricsSamples {
		return 0, fmt.Errorf("samples must be an integer between 1 and %d", maxMetricsSamples)
	}
	return value, nil
}

func sampleIntervalOf(input map[string]any) (time.Duration, error) {
	raw, ok := input["sample_interval_seconds"]
	if !ok || raw == nil {
		return time.Duration(defaultMetricsIntervalSeconds * float64(time.Second)), nil
	}
	value, ok := toFloat(raw)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0, fmt.Errorf("sample_interval_seconds must be a positive number")
	}
	if value < minMetricsIntervalSeconds || value > maxMetricsIntervalSeconds {
		return 0, fmt.Errorf("sample_interval_seconds must be between %g and %g", minMetricsIntervalSeconds, maxMetricsIntervalSeconds)
	}
	interval := time.Duration(value * float64(time.Second))
	if interval < minMetricsInterval {
		return 0, fmt.Errorf("sample_interval_seconds must be at least %g", minMetricsIntervalSeconds)
	}
	return interval, nil
}

func baselineTimeOf(input map[string]any) (time.Time, bool, error) {
	raw, ok := input["baseline_time"]
	if !ok || raw == nil {
		return time.Time{}, false, nil
	}
	if text, ok := raw.(string); ok && strings.TrimSpace(text) == "" {
		return time.Time{}, false, nil
	}
	parsed, err := parseTimestamp(raw)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("baseline_time: %w", err)
	}
	if parsed.IsZero() {
		return time.Time{}, false, nil
	}
	return parsed, true, nil
}

func baselineLookbackOf(input map[string]any) (time.Duration, bool, error) {
	raw, ok := input["baseline_lookback_seconds"]
	if !ok || raw == nil {
		return 0, false, nil
	}
	value, ok := toFloat(raw)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0, false, fmt.Errorf("baseline_lookback_seconds must be a positive number")
	}
	if value >= float64(math.MaxInt64)/float64(time.Second) {
		return 0, false, fmt.Errorf("baseline_lookback_seconds is too large")
	}
	return time.Duration(value * float64(time.Second)), true, nil
}

func baselineToleranceOf(input map[string]any) (*float64, error) {
	raw, ok := input["baseline_tolerance"]
	if !ok || raw == nil {
		return nil, nil
	}
	value, ok := toFloat(raw)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return nil, fmt.Errorf("baseline_tolerance must be a non-negative number")
	}
	return &value, nil
}

func buildMetricSpecs(thresholds metricThresholds, labels map[string]string) ([]metricSpec, error) {
	defs := []struct {
		name      string
		template  string
		unit      string
		kind      metricKind
		threshold float64
	}{
		{metricAvailability, TemplateUp, "ratio", metricMin, thresholds.AvailabilityMin},
		{metricHTTPErrorRate, TemplateHTTPErrorRate, "ratio", metricMax, thresholds.HTTPErrorRateMax},
		{metricCPU, TemplateContainerCPU, "cores", metricMax, thresholds.CPUMax},
		{metricMemory, TemplateContainerMemory, "MiB", metricMax, thresholds.MemoryMaxMiB},
	}
	specs := make([]metricSpec, 0, len(defs))
	for _, def := range defs {
		query, err := Render(def.template, labels)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", def.name, err)
		}
		specs = append(specs, metricSpec{
			Name:      def.name,
			Query:     query,
			Unit:      def.unit,
			Kind:      def.kind,
			Threshold: def.threshold,
		})
	}
	return specs, nil
}

// queryMetricValue runs one instant query with its own timeout and extracts a
// finite scalar value. A zero at means "now". Missing or non-finite data is
// reported as ok=false, not as an error.
func queryMetricValue(ctx context.Context, client *promclient.Client, spec metricSpec, at time.Time, perQuery time.Duration) (float64, bool, error) {
	queryCtx := ctx
	if perQuery > 0 {
		var cancel context.CancelFunc
		queryCtx, cancel = context.WithTimeout(ctx, perQuery)
		defer cancel()
	}
	result, err := client.Query(queryCtx, spec.Query, at)
	if err != nil {
		return 0, false, err
	}
	value, ok := extractMetricValue(spec.Name, result)
	return value, ok, nil
}

// extractMetricValue turns a query result into one number:
//   - availability is the ratio of up instances (sum / series count; non-finite
//     series count as down);
//   - other metrics sum all returned series (their templates already aggregate
//     to a single series).
func extractMetricValue(name string, result *promclient.Result) (float64, bool) {
	if result == nil {
		return 0, false
	}
	finite := make([]float64, 0, len(result.Series))
	nonFinite := 0
	for _, series := range result.Series {
		if len(series.Points) == 0 {
			continue
		}
		value := series.Points[0].Value
		if math.IsNaN(value) || math.IsInf(value, 0) {
			nonFinite++
			continue
		}
		finite = append(finite, value)
	}
	if name == metricAvailability {
		total := len(finite) + nonFinite
		if total == 0 {
			return 0, false
		}
		sum := 0.0
		for _, value := range finite {
			sum += value
		}
		ratio := sum / float64(total)
		if ratio < 0 {
			ratio = 0
		}
		if ratio > 1 {
			ratio = 1
		}
		return ratio, true
	}
	if len(finite) == 0 {
		return 0, false
	}
	sum := 0.0
	for _, value := range finite {
		sum += value
	}
	return sum, true
}

type sampleStats struct {
	DataPoints int
	Min        float64
	Max        float64
	Mean       float64
	Median     float64
}

func computeStats(values []float64) sampleStats {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	n := len(sorted)
	stats := sampleStats{DataPoints: n, Min: sorted[0], Max: sorted[n-1]}
	sum := 0.0
	for _, value := range sorted {
		sum += value
	}
	stats.Mean = sum / float64(n)
	if n%2 == 1 {
		stats.Median = sorted[n/2]
	} else {
		stats.Median = (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return stats
}

func emptyBaselineResult() map[string]any {
	return map[string]any{
		"status":       "no_data",
		"value":        nil,
		"delta":        nil,
		"change_ratio": nil,
		"evaluated":    false,
		"degraded":     false,
	}
}

// evaluateBaseline reports the pre-release baseline, absolute delta and
// relative change, and gates on relative degradation only when a tolerance is
// configured and the baseline is non-zero (relative change is undefined at 0).
func evaluateBaseline(spec metricSpec, current float64, baseline baselineSample, tolerance *float64) (map[string]any, bool, string) {
	out := emptyBaselineResult()
	if !baseline.ok {
		return out, false, fmt.Sprintf("%s: baseline has no data", spec.Name)
	}
	delta := current - baseline.value
	out["status"] = "ok"
	out["value"] = baseline.value
	out["delta"] = delta
	if baseline.value != 0 {
		out["change_ratio"] = delta / math.Abs(baseline.value)
	}
	if tolerance == nil || baseline.value == 0 {
		return out, false, ""
	}
	degraded := current > baseline.value*(1+*tolerance)
	if spec.Kind == metricMin {
		degraded = current < baseline.value*(1-*tolerance)
	}
	out["evaluated"] = true
	out["degraded"] = degraded
	if !degraded {
		return out, false, ""
	}
	return out, true, fmt.Sprintf("%s degraded against baseline %.6g (current %.6g, tolerance %.2f%%)", spec.Name, baseline.value, current, *tolerance*100)
}

func waitInterval(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func validateMetricsCheckInput(client *promclient.Client) func(map[string]any) error {
	return func(input map[string]any) error {
		_, err := parseMetricsCheckParams(client, input)
		return err
	}
}

func prepareMetricsCheckContext(client *promclient.Client) contextFunc {
	return func(ctx context.Context, input map[string]any) (context.Context, context.CancelFunc) {
		budget, err := metricsCheckBudget(client, input)
		if err != nil {
			return context.WithTimeout(ctx, client.Timeout())
		}
		return context.WithTimeout(ctx, budget)
	}
}

// metricsCheckBudget sizes the execution context for the worst case: every
// sample round queries all metrics, plus one baseline query per metric when
// baseline comparison is enabled.
func metricsCheckBudget(client *promclient.Client, input map[string]any) (time.Duration, error) {
	samples, err := samplesOf(input)
	if err != nil {
		return 0, err
	}
	interval, err := sampleIntervalOf(input)
	if err != nil {
		return 0, err
	}
	perQuery := client.Timeout()
	if d, ok, err := timeoutOverride(input); err != nil {
		return 0, err
	} else if ok {
		perQuery = d
	}
	_, hasBaselineTime, err := baselineTimeOf(input)
	if err != nil {
		return 0, err
	}
	_, hasLookback, err := baselineLookbackOf(input)
	if err != nil {
		return 0, err
	}
	queryCount := samples * metricsCount
	if hasBaselineTime || hasLookback {
		queryCount += metricsCount
	}
	waitSeconds := float64(samples-1) * interval.Seconds()
	querySeconds := float64(queryCount) * perQuery.Seconds()
	totalSeconds := waitSeconds + querySeconds + metricsCheckContextMargin.Seconds()
	if totalSeconds >= float64(math.MaxInt64)/float64(time.Second) {
		return time.Duration(math.MaxInt64), nil
	}
	return time.Duration(totalSeconds * float64(time.Second)), nil
}
