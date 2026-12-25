package kubernetes

import (
	"context"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"opsflow/internal/k8sclient"
)

// podStatus returns Pod status, readiness and container restart counts.
// It accepts either a single "pod" or a "deployment" / "label_selector" filter.
func podStatus(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error) {
	ns, err := namespaceOf(client, input)
	if err != nil {
		return nil, invalidInput(PodStatus, err.Error())
	}
	podName, err := optionalString(input, "pod")
	if err != nil {
		return nil, invalidInput(PodStatus, err.Error())
	}
	deploymentName, err := optionalString(input, "deployment")
	if err != nil {
		return nil, invalidInput(PodStatus, err.Error())
	}
	labelSelector, err := optionalString(input, "label_selector")
	if err != nil {
		return nil, invalidInput(PodStatus, err.Error())
	}
	if deploymentName != "" && podName != "" {
		return nil, invalidInput(PodStatus, "pod and deployment are mutually exclusive")
	}

	core := client.Interface().CoreV1()
	var pods []corev1.Pod
	if podName != "" {
		pod, err := core.Pods(ns).Get(ctx, podName, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		pods = []corev1.Pod{*pod}
	} else {
		selector, err := deploymentLabelSelector(ctx, client, PodStatus, ns, deploymentName, labelSelector)
		if err != nil {
			return nil, err
		}
		list, err := core.Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return nil, err
		}
		pods = list.Items
	}

	sort.Slice(pods, func(i, j int) bool { return pods[i].Name < pods[j].Name })
	items := make([]map[string]any, 0, len(pods))
	var allFaults []Fault
	for i := range pods {
		items = append(items, podInfo(&pods[i]))
		allFaults = append(allFaults, DetectPodFaults(&pods[i])...)
	}
	return map[string]any{
		"namespace": ns,
		"count":     len(items),
		"pods":      items,
		"faults":    faultsToMaps(allFaults),
	}, nil
}

// deploymentLabelSelector builds a label selector from an optional Deployment
// name and/or an explicit label_selector string.
func deploymentLabelSelector(ctx context.Context, client *k8sclient.Client, tool, namespace, deploymentName, labelSelector string) (string, error) {
	var parts []string
	if deploymentName != "" {
		dep, err := client.Interface().AppsV1().Deployments(namespace).Get(ctx, deploymentName, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		if dep.Spec.Selector != nil && len(dep.Spec.Selector.MatchLabels) > 0 {
			parts = append(parts, labels.SelectorFromSet(dep.Spec.Selector.MatchLabels).String())
		}
	}
	if labelSelector != "" {
		if _, err := labels.Parse(labelSelector); err != nil {
			return "", invalidInput(tool, "invalid label_selector: "+err.Error())
		}
		parts = append(parts, labelSelector)
	}
	return strings.Join(parts, ","), nil
}

func podInfo(pod *corev1.Pod) map[string]any {
	restarts := int32(0)
	containers := make([]map[string]any, 0, len(pod.Status.ContainerStatuses))
	for _, cs := range pod.Status.ContainerStatuses {
		restarts += cs.RestartCount
		item := map[string]any{
			"name":                    cs.Name,
			"ready":                   cs.Ready,
			"restart_count":           cs.RestartCount,
			"waiting_reason":          "",
			"waiting_message":         "",
			"last_termination_reason": "",
			"exit_code":               0,
		}
		if cs.State.Waiting != nil {
			item["waiting_reason"] = cs.State.Waiting.Reason
			item["waiting_message"] = cs.State.Waiting.Message
		}
		if cs.LastTerminationState.Terminated != nil {
			item["last_termination_reason"] = cs.LastTerminationState.Terminated.Reason
			item["exit_code"] = cs.LastTerminationState.Terminated.ExitCode
		}
		containers = append(containers, item)
	}
	return map[string]any{
		"name":               pod.Name,
		"namespace":          pod.Namespace,
		"phase":              string(pod.Status.Phase),
		"ready":              podConditionTrue(pod, corev1.PodReady),
		"restart_count":      restarts,
		"node_name":          pod.Spec.NodeName,
		"pod_ip":             pod.Status.PodIP,
		"container_statuses": containers,
		"faults":             faultCodes(DetectPodFaults(pod)),
	}
}

func podConditionTrue(pod *corev1.Pod, condType corev1.PodConditionType) bool {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == condType {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}
