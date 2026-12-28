package kubernetes

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"opsflow/internal/k8sclient"
)

// Defaults for kubernetes.release_check. Polling interval, wait timeout and the
// restart threshold are configurable per call (timeout_seconds,
// interval_seconds, max_restarts), so workflows can tune them without code
// changes.
const (
	defaultReleaseWaitSeconds     = 60.0
	defaultReleaseIntervalSeconds = 2.0
	defaultReleaseMaxRestarts     = 5
	minReleaseInterval            = time.Millisecond

	// releaseCheckContextMargin keeps the execution context alive slightly
	// longer than the wait timeout so the final observation can be returned as
	// a structured result instead of a context deadline error.
	releaseCheckContextMargin = 15 * time.Second
)

// releaseCheckParams holds the validated parameters of one release check call.
type releaseCheckParams struct {
	namespace   string
	deployment  string
	timeout     time.Duration
	interval    time.Duration
	maxRestarts int32
}

// releaseCheck waits until the Deployment rollout is healthy (all checks pass)
// or the wait timeout expires. A timeout is reported as a structured failed
// check (healthy=false, timed_out=true) rather than a tool error so workflows
// can aggregate the result; API failures still return categorized errors.
func releaseCheck(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error) {
	params, err := parseReleaseCheckParams(client, input)
	if err != nil {
		return nil, invalidInput(ReleaseCheck, err.Error())
	}

	start := time.Now()
	deadline := start.Add(params.timeout)
	attempts := 0
	for {
		attempts++
		eval, err := evaluateRelease(ctx, client, params)
		if err != nil {
			return nil, err
		}
		if eval.healthy {
			return buildReleaseOutput(params, eval, attempts, time.Since(start), false), nil
		}

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return buildReleaseOutput(params, eval, attempts, time.Since(start), true), nil
		}
		wait := params.interval
		if wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// releaseEvaluation is the result of one polling observation.
type releaseEvaluation struct {
	healthy          bool
	checks           []map[string]any
	failedChecks     []string
	rolloutStatus    string
	deploymentStatus map[string]any
	podSummary       map[string]any
	pods             []map[string]any
}

func evaluateRelease(ctx context.Context, client *k8sclient.Client, params releaseCheckParams) (*releaseEvaluation, error) {
	iface := client.Interface()
	dep, err := iface.AppsV1().Deployments(params.namespace).Get(ctx, params.deployment, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	selector := ""
	if dep.Spec.Selector != nil && len(dep.Spec.Selector.MatchLabels) > 0 {
		selector = labels.SelectorFromSet(dep.Spec.Selector.MatchLabels).String()
	}
	list, err := iface.CoreV1().Pods(params.namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, err
	}
	pods := make([]corev1.Pod, 0, len(list.Items))
	for _, pod := range list.Items {
		// Pods being deleted are leftovers from the previous ReplicaSet and must
		// not keep the new rollout from becoming healthy.
		if pod.DeletionTimestamp != nil {
			continue
		}
		pods = append(pods, pod)
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })

	desired := int32(0)
	if dep.Spec.Replicas != nil {
		desired = *dep.Spec.Replicas
	}
	conditions := make(map[string]string, len(dep.Status.Conditions))
	for _, cond := range dep.Status.Conditions {
		conditions[string(cond.Type)] = string(cond.Status)
	}
	rollout := rolloutState(dep, desired, conditions)

	podItems := make([]map[string]any, 0, len(pods))
	readyPods := 0
	maxRestart := int32(0)
	restartsExceeded := 0
	notReadyNames := make([]string, 0)
	for i := range pods {
		pod := &pods[i]
		ready := podConditionTrue(pod, corev1.PodReady)
		if ready {
			readyPods++
		} else {
			notReadyNames = append(notReadyNames, pod.Name)
		}
		restarts := int32(0)
		for _, cs := range pod.Status.ContainerStatuses {
			restarts += cs.RestartCount
		}
		if restarts > maxRestart {
			maxRestart = restarts
		}
		exceeded := restarts > params.maxRestarts
		if exceeded {
			restartsExceeded++
		}
		podItems = append(podItems, map[string]any{
			"name":              pod.Name,
			"phase":             string(pod.Status.Phase),
			"ready":             ready,
			"restart_count":     restarts,
			"restarts_exceeded": exceeded,
		})
	}

	checks := make([]map[string]any, 0, 7)
	failedChecks := make([]string, 0)
	addCheck := func(id string, passed bool, message string) {
		checks = append(checks, map[string]any{
			"id":      id,
			"passed":  passed,
			"message": message,
		})
		if !passed {
			failedChecks = append(failedChecks, id)
		}
	}

	addCheck("generation_observed",
		dep.Status.ObservedGeneration >= dep.Generation,
		fmt.Sprintf("generation %d, observed %d", dep.Generation, dep.Status.ObservedGeneration))
	addCheck("desired_replicas",
		dep.Status.Replicas == desired,
		fmt.Sprintf("desired %d, reported %d", desired, dep.Status.Replicas))
	addCheck("updated_replicas",
		dep.Status.UpdatedReplicas >= desired,
		fmt.Sprintf("desired %d, updated %d", desired, dep.Status.UpdatedReplicas))
	addCheck("available_replicas",
		dep.Status.AvailableReplicas >= desired,
		fmt.Sprintf("desired %d, available %d", desired, dep.Status.AvailableReplicas))

	podsReady := readyPods >= int(desired) && len(notReadyNames) == 0
	podMessage := fmt.Sprintf("desired %d, ready %d", desired, readyPods)
	if len(notReadyNames) > 0 {
		podMessage = fmt.Sprintf("%s; not ready: %v", podMessage, notReadyNames)
	}
	addCheck("pods_ready", podsReady, podMessage)

	addCheck("restart_count",
		restartsExceeded == 0,
		fmt.Sprintf("max restarts %d, threshold %d", maxRestart, params.maxRestarts))

	rolloutComplete := rollout == "complete" || (desired == 0 && dep.Status.ObservedGeneration >= dep.Generation && dep.Status.Replicas == 0)
	addCheck("rollout_complete", rolloutComplete, "rollout_status="+rollout)

	return &releaseEvaluation{
		healthy:       len(failedChecks) == 0,
		checks:        checks,
		failedChecks:  failedChecks,
		rolloutStatus: rollout,
		deploymentStatus: map[string]any{
			"generation":           dep.Generation,
			"observed_generation":  dep.Status.ObservedGeneration,
			"desired_replicas":     desired,
			"replicas":             dep.Status.Replicas,
			"updated_replicas":     dep.Status.UpdatedReplicas,
			"ready_replicas":       dep.Status.ReadyReplicas,
			"available_replicas":   dep.Status.AvailableReplicas,
			"unavailable_replicas": dep.Status.UnavailableReplicas,
		},
		podSummary: map[string]any{
			"total":             len(pods),
			"ready":             readyPods,
			"not_ready":         len(pods) - readyPods,
			"max_restart_count": maxRestart,
		},
		pods: podItems,
	}, nil
}

func buildReleaseOutput(params releaseCheckParams, eval *releaseEvaluation, attempts int, elapsed time.Duration, timedOut bool) map[string]any {
	status := "ready"
	reason := "all release checks passed"
	if timedOut {
		status = "timeout"
		reason = fmt.Sprintf("release check timed out after %s; failed checks: %v", params.timeout, eval.failedChecks)
	}
	return map[string]any{
		"namespace":         params.namespace,
		"deployment":        params.deployment,
		"healthy":           eval.healthy,
		"status":            status,
		"timed_out":         timedOut,
		"reason":            reason,
		"attempts":          attempts,
		"elapsed_ms":        elapsed.Milliseconds(),
		"timeout_seconds":   params.timeout.Seconds(),
		"interval_seconds":  params.interval.Seconds(),
		"max_restarts":      params.maxRestarts,
		"checks":            eval.checks,
		"failed_checks":     eval.failedChecks,
		"rollout_status":    eval.rolloutStatus,
		"deployment_status": eval.deploymentStatus,
		"pod_summary":       eval.podSummary,
		"pods":              eval.pods,
	}
}

func parseReleaseCheckParams(client *k8sclient.Client, input map[string]any) (releaseCheckParams, error) {
	var params releaseCheckParams
	ns, err := namespaceOf(client, input)
	if err != nil {
		return params, err
	}
	name, err := requiredName(input, "deployment")
	if err != nil {
		return params, err
	}
	timeout, err := secondsOf(input, "timeout_seconds", defaultReleaseWaitSeconds)
	if err != nil {
		return params, err
	}
	interval, err := secondsOf(input, "interval_seconds", defaultReleaseIntervalSeconds)
	if err != nil {
		return params, err
	}
	if interval < minReleaseInterval {
		return params, fmt.Errorf("interval_seconds must be at least %g", minReleaseInterval.Seconds())
	}
	maxRestarts, err := maxRestartsOf(input)
	if err != nil {
		return params, err
	}
	params.namespace = ns
	params.deployment = name
	params.timeout = timeout
	params.interval = interval
	params.maxRestarts = maxRestarts
	return params, nil
}

func secondsOf(input map[string]any, key string, def float64) (time.Duration, error) {
	raw, ok := input[key]
	if !ok || raw == nil {
		return time.Duration(def * float64(time.Second)), nil
	}
	value, ok := toFloat(raw)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive number", key)
	}
	return time.Duration(value * float64(time.Second)), nil
}

func maxRestartsOf(input map[string]any) (int32, error) {
	raw, ok := input["max_restarts"]
	if !ok || raw == nil {
		return defaultReleaseMaxRestarts, nil
	}
	value, ok := toInt(raw)
	if !ok || value < 0 {
		return 0, fmt.Errorf("max_restarts must be a non-negative integer")
	}
	return int32(value), nil
}

func validateReleaseCheckInput(client *k8sclient.Client) validateFunc {
	return func(input map[string]any) error {
		if _, err := parseReleaseCheckParams(client, input); err != nil {
			return invalidInput(ReleaseCheck, err.Error())
		}
		return nil
	}
}

func prepareReleaseCheckContext(client *k8sclient.Client) contextFunc {
	return func(ctx context.Context, input map[string]any) (context.Context, context.CancelFunc) {
		timeout, err := secondsOf(input, "timeout_seconds", defaultReleaseWaitSeconds)
		if err != nil {
			return client.Context(ctx)
		}
		return context.WithTimeout(ctx, timeout+releaseCheckContextMargin)
	}
}
