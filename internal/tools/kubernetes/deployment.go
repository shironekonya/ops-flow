package kubernetes

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"opsflow/internal/k8sclient"
)

// deploymentStatus returns Deployment status plus its associated ReplicaSets.
func deploymentStatus(ctx context.Context, client *k8sclient.Client, input map[string]any) (map[string]any, error) {
	ns, err := namespaceOf(client, input)
	if err != nil {
		return nil, invalidInput(DeploymentStatus, err.Error())
	}
	name, err := requiredName(input, "deployment")
	if err != nil {
		return nil, invalidInput(DeploymentStatus, err.Error())
	}

	apps := client.Interface().AppsV1()
	dep, err := apps.Deployments(ns).Get(ctx, name, metav1.GetOptions{})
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

	replicaSets := listDeploymentReplicaSets(ctx, client, ns, dep.Name, string(dep.UID), dep.Spec.Selector)

	return map[string]any{
		"namespace":            ns,
		"name":                 dep.Name,
		"replicas":             desired,
		"ready_replicas":       dep.Status.ReadyReplicas,
		"available_replicas":   dep.Status.AvailableReplicas,
		"updated_replicas":     dep.Status.UpdatedReplicas,
		"unavailable_replicas": dep.Status.UnavailableReplicas,
		"observed_generation":  dep.Status.ObservedGeneration,
		"ready":                desired > 0 && dep.Status.ReadyReplicas >= desired && dep.Status.AvailableReplicas >= desired,
		"conditions":           conditions,
		"replicasets":          replicaSets,
		"faults":               faultsToMaps(DetectDeploymentFaults(dep)),
	}, nil
}

// listDeploymentReplicaSets lists ReplicaSets matching the Deployment selector,
// preferring those owned by the Deployment UID when available.
func listDeploymentReplicaSets(ctx context.Context, client *k8sclient.Client, namespace, deploymentName, deploymentUID string, selector *metav1.LabelSelector) []map[string]any {
	if selector == nil || len(selector.MatchLabels) == 0 {
		return []map[string]any{}
	}
	list, err := client.Interface().AppsV1().ReplicaSets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(selector.MatchLabels).String(),
	})
	if err != nil {
		// ReplicaSet lookup is supplementary; the Deployment status is still valid.
		return []map[string]any{}
	}
	result := make([]map[string]any, 0, len(list.Items))
	for _, rs := range list.Items {
		if deploymentUID != "" && !ownedBy(&rs, deploymentUID) {
			continue
		}
		desired := int32(0)
		if rs.Spec.Replicas != nil {
			desired = *rs.Spec.Replicas
		}
		result = append(result, map[string]any{
			"name":               rs.Name,
			"deployment":         deploymentName,
			"replicas":           desired,
			"ready_replicas":     rs.Status.ReadyReplicas,
			"available_replicas": rs.Status.AvailableReplicas,
			"revision":           rs.Annotations["deployment.kubernetes.io/revision"],
		})
	}
	return result
}

func ownedBy(rs interface {
	GetOwnerReferences() []metav1.OwnerReference
}, uid string) bool {
	for _, ref := range rs.GetOwnerReferences() {
		if string(ref.UID) == uid {
			return true
		}
	}
	return false
}
