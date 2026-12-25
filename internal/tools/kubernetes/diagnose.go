package kubernetes

import (
	"context"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"opsflow/internal/k8sclient"
)

// diagnose aggregates Deployment, Pod and Event state for one Deployment and
// returns all detected faults in a single call. It is a read-only composite
// tool intended for workflow-driven health checks.
func diagnose(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error) {
	ns, err := namespaceOf(client, input)
	if err != nil {
		return nil, invalidInput(Diagnose, err.Error())
	}
	name, err := requiredName(input, "deployment")
	if err != nil {
		return nil, invalidInput(Diagnose, err.Error())
	}
	limit, err := limitOf(input, defaultEventLimit, maxEventLimit)
	if err != nil {
		return nil, invalidInput(Diagnose, err.Error())
	}

	iface := client.Interface()
	dep, err := iface.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	selector := ""
	if dep.Spec.Selector != nil && len(dep.Spec.Selector.MatchLabels) > 0 {
		selector = labels.SelectorFromSet(dep.Spec.Selector.MatchLabels).String()
	}
	podList, err := iface.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, err
	}
	eventList, err := iface.CoreV1().Events(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	// Collect deployment-level faults and all pod-level faults.
	faults := DetectDeploymentFaults(dep)
	podNames := make(map[string]struct{}, len(podList.Items))
	for _, pod := range podList.Items {
		podNames[pod.Name] = struct{}{}
		faults = append(faults, DetectPodFaults(&pod)...)
	}

	// Filter events to the Deployment's pods and sort newest first.
	events := make([]corev1.Event, 0, len(eventList.Items))
	for _, ev := range eventList.Items {
		if _, ok := podNames[ev.InvolvedObject.Name]; ok {
			events = append(events, ev)
		}
	}
	sort.Slice(events, func(i, j int) bool { return eventTime(&events[i]).After(eventTime(&events[j])) })
	if len(events) > limit {
		events = events[:limit]
	}
	eventItems := make([]map[string]any, 0, len(events))
	for i := range events {
		ev := &events[i]
		eventItems = append(eventItems, map[string]any{
			"type":                 ev.Type,
			"reason":               ev.Reason,
			"message":              ev.Message,
			"count":                ev.Count,
			"first_timestamp":      formatTime(ev.FirstTimestamp),
			"last_timestamp":       formatTime(ev.LastTimestamp),
			"involved_object_kind": ev.InvolvedObject.Kind,
			"involved_object_name": ev.InvolvedObject.Name,
		})
	}

	desired := int32(0)
	if dep.Spec.Replicas != nil {
		desired = *dep.Spec.Replicas
	}
	return map[string]any{
		"namespace":   ns,
		"deployment":  dep.Name,
		"healthy":     len(faults) == 0,
		"fault_count": len(faults),
		"faults":      faultsToMaps(faults),
		"deployment_status": map[string]any{
			"replicas":           desired,
			"ready_replicas":     dep.Status.ReadyReplicas,
			"available_replicas": dep.Status.AvailableReplicas,
			"updated_replicas":   dep.Status.UpdatedReplicas,
		},
		"pod_count": len(podList.Items),
		"events":    eventItems,
	}, nil
}
