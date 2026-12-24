package kubernetes

import (
	"context"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"opsflow/internal/k8sclient"
)

const defaultEventLimit = 50
const maxEventLimit = 500

// podEvents returns Kubernetes Events for a Pod or all Pods of a Deployment.
func podEvents(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error) {
	ns, err := namespaceOf(client, input)
	if err != nil {
		return nil, invalidInput(PodEvents, err.Error())
	}
	podName, err := optionalString(input, "pod")
	if err != nil {
		return nil, invalidInput(PodEvents, err.Error())
	}
	deploymentName, err := optionalString(input, "deployment")
	if err != nil {
		return nil, invalidInput(PodEvents, err.Error())
	}
	if podName != "" && deploymentName != "" {
		return nil, invalidInput(PodEvents, "pod and deployment are mutually exclusive")
	}
	limit, err := limitOf(input, defaultEventLimit, maxEventLimit)
	if err != nil {
		return nil, invalidInput(PodEvents, err.Error())
	}

	core := client.Interface().CoreV1()

	// Build the set of pod names whose events should be returned.
	var allowed map[string]struct{}
	if podName != "" {
		allowed = map[string]struct{}{podName: {}}
	} else if deploymentName != "" {
		selector, err := deploymentLabelSelector(ctx, client, PodEvents, ns, deploymentName, "")
		if err != nil {
			return nil, err
		}
		list, err := core.Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return nil, err
		}
		allowed = make(map[string]struct{}, len(list.Items))
		for _, pod := range list.Items {
			allowed[pod.Name] = struct{}{}
		}
	}

	eventList, err := core.Events(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	events := make([]corev1.Event, 0, len(eventList.Items))
	for _, ev := range eventList.Items {
		if allowed != nil {
			if _, ok := allowed[ev.InvolvedObject.Name]; !ok {
				continue
			}
		}
		events = append(events, ev)
	}
	sort.Slice(events, func(i, j int) bool {
		return eventTime(&events[i]).After(eventTime(&events[j]))
	})
	if len(events) > limit {
		events = events[:limit]
	}

	items := make([]map[string]any, 0, len(events))
	for i := range events {
		ev := &events[i]
		items = append(items, map[string]any{
			"type":                 ev.Type,
			"reason":               ev.Reason,
			"message":              ev.Message,
			"count":                ev.Count,
			"source":               ev.Source.Component,
			"first_timestamp":      formatTime(ev.FirstTimestamp),
			"last_timestamp":       formatTime(ev.LastTimestamp),
			"involved_object_kind": ev.InvolvedObject.Kind,
			"involved_object_name": ev.InvolvedObject.Name,
		})
	}
	return map[string]any{
		"namespace": ns,
		"count":     len(items),
		"events":    items,
	}, nil
}

func limitOf(input map[string]any, def, max int) (int, error) {
	raw, ok := input["limit"]
	if !ok || raw == nil {
		return def, nil
	}
	value, ok := toInt(raw)
	if !ok || value <= 0 {
		return 0, fmt.Errorf("limit must be a positive integer")
	}
	if value > max {
		return max, nil
	}
	return value, nil
}

func eventTime(ev *corev1.Event) time.Time {
	if !ev.LastTimestamp.IsZero() {
		return ev.LastTimestamp.Time
	}
	return ev.EventTime.Time
}

func formatTime(t metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}
