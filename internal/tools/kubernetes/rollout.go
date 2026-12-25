package kubernetes

import (
	"context"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"opsflow/internal/k8sclient"
)

// rolloutStatus reports Deployment rollout progress and conditions.
func rolloutStatus(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error) {
	ns, err := namespaceOf(client, input)
	if err != nil {
		return nil, invalidInput(RolloutStatus, err.Error())
	}
	name, err := requiredName(input, "deployment")
	if err != nil {
		return nil, invalidInput(RolloutStatus, err.Error())
	}

	dep, err := client.Interface().AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	desired := int32(0)
	if dep.Spec.Replicas != nil {
		desired = *dep.Spec.Replicas
	}
	conditions := make(map[string]string, len(dep.Status.Conditions))
	for _, cond := range dep.Status.Conditions {
		conditions[string(cond.Type)] = string(cond.Status)
	}

	status := rolloutState(dep, desired, conditions)
	complete := status == "complete"
	progressing := status == "progressing"

	return map[string]any{
		"namespace":                 ns,
		"name":                      dep.Name,
		"generation":                dep.Generation,
		"observed_generation":       dep.Status.ObservedGeneration,
		"spec_replicas":             desired,
		"updated_replicas":          dep.Status.UpdatedReplicas,
		"ready_replicas":            dep.Status.ReadyReplicas,
		"available_replicas":        dep.Status.AvailableReplicas,
		"unavailable_replicas":      dep.Status.UnavailableReplicas,
		"progress_deadline_seconds": dep.Spec.ProgressDeadlineSeconds,
		"progressing":               progressing,
		"complete":                  complete,
		"rollout_status":            status,
		"conditions":                conditions,
		"faults":                    faultsToMaps(DetectDeploymentFaults(dep)),
	}, nil
}

func rolloutState(dep *appsv1.Deployment, desired int32, conditions map[string]string) string {
	if cond, ok := conditions[string(appsv1.DeploymentProgressing)]; ok && cond == "False" {
		return "stalled"
	}
	if desired > 0 &&
		dep.Status.UpdatedReplicas >= desired &&
		dep.Status.ReadyReplicas >= desired &&
		dep.Status.AvailableReplicas >= desired &&
		dep.Status.ObservedGeneration >= dep.Generation {
		return "complete"
	}
	return "progressing"
}
