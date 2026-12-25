package kubernetes

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

// Fault codes produced by the pure diagnosis functions.
const (
	FaultPodPending              = "POD_PENDING"
	FaultCrashLoopBackOff        = "CRASH_LOOP_BACK_OFF"
	FaultImagePullBackOff        = "IMAGE_PULL_BACK_OFF"
	FaultOOMKilled               = "OOM_KILLED"
	FaultReadinessProbeFailed    = "READINESS_PROBE_FAILED"
	FaultReplicasInsufficient    = "REPLICAS_INSUFFICIENT"
	FaultDeploymentRolloutFailed = "DEPLOYMENT_ROLLOUT_FAILED"
)

// Severity levels for a detected fault.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Fault is one identified abnormal signal. It is a pure data structure with no
// API dependency so callers can serialize it directly to JSON.
type Fault struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Resource string `json:"resource"`
	Message  string `json:"message"`
}

// DetectPodFaults identifies abnormal signals in a Pod and its containers.
// It is a pure function to make fault-injection testing straightforward.
func DetectPodFaults(pod *corev1.Pod) []Fault {
	if pod == nil {
		return nil
	}
	resource := "pod/" + pod.Name
	var faults []Fault

	if pod.Status.Phase == corev1.PodPending {
		faults = append(faults, Fault{
			Code:     FaultPodPending,
			Severity: SeverityWarning,
			Resource: resource,
			Message:  "pod is in Pending phase",
		})
	}

	for _, cs := range pod.Status.ContainerStatuses {
		target := resource + "/container/" + cs.Name
		if cs.State.Waiting != nil {
			reason := cs.State.Waiting.Reason
			switch reason {
			case "CrashLoopBackOff":
				faults = append(faults, Fault{
					Code:     FaultCrashLoopBackOff,
					Severity: SeverityError,
					Resource: target,
					Message:  "container is in CrashLoopBackOff",
				})
			case "ImagePullBackOff", "ErrImagePull":
				faults = append(faults, Fault{
					Code:     FaultImagePullBackOff,
					Severity: SeverityError,
					Resource: target,
					Message:  fmt.Sprintf("container image pull failed (%s)", reason),
				})
			}
		}
		if isOOMKilled(cs) {
			faults = append(faults, Fault{
				Code:     FaultOOMKilled,
				Severity: SeverityError,
				Resource: target,
				Message:  "container was killed due to out-of-memory",
			})
		}
		if cs.State.Running != nil && !cs.Ready {
			faults = append(faults, Fault{
				Code:     FaultReadinessProbeFailed,
				Severity: SeverityWarning,
				Resource: target,
				Message:  "container is running but not ready (readiness probe failed)",
			})
		}
	}

	// Some clusters report readiness probe errors on the Pod Ready condition.
	if !hasFault(faults, FaultReadinessProbeFailed) {
		for _, cond := range pod.Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status != corev1.ConditionTrue &&
				strings.Contains(strings.ToLower(cond.Message), "readiness probe") {
				faults = append(faults, Fault{
					Code:     FaultReadinessProbeFailed,
					Severity: SeverityWarning,
					Resource: resource,
					Message:  cond.Message,
				})
				break
			}
		}
	}
	return faults
}

func isOOMKilled(cs corev1.ContainerStatus) bool {
	for _, terminated := range []*corev1.ContainerStateTerminated{
		cs.State.Terminated,
		cs.LastTerminationState.Terminated,
	} {
		if terminated == nil {
			continue
		}
		if terminated.Reason == "OOMKilled" || terminated.ExitCode == 137 {
			return true
		}
	}
	return false
}

// DetectDeploymentFaults identifies replica shortages and failed rollouts.
func DetectDeploymentFaults(dep *appsv1.Deployment) []Fault {
	if dep == nil {
		return nil
	}
	resource := "deployment/" + dep.Name
	var faults []Fault

	desired := int32(0)
	if dep.Spec.Replicas != nil {
		desired = *dep.Spec.Replicas
	}
	if desired > 0 && (dep.Status.ReadyReplicas < desired || dep.Status.AvailableReplicas < desired) {
		faults = append(faults, Fault{
			Code:     FaultReplicasInsufficient,
			Severity: SeverityError,
			Resource: resource,
			Message: fmt.Sprintf("replicas insufficient: desired %d, ready %d, available %d",
				desired, dep.Status.ReadyReplicas, dep.Status.AvailableReplicas),
		})
	}

	for _, cond := range dep.Status.Conditions {
		if (cond.Type == appsv1.DeploymentProgressing && cond.Status == corev1.ConditionFalse) ||
			(cond.Type == appsv1.DeploymentReplicaFailure && cond.Status == corev1.ConditionTrue) {
			message := cond.Message
			if message == "" {
				message = fmt.Sprintf("deployment %s condition is %s", cond.Type, cond.Status)
			}
			faults = append(faults, Fault{
				Code:     FaultDeploymentRolloutFailed,
				Severity: SeverityError,
				Resource: resource,
				Message:  message,
			})
			break
		}
	}
	return faults
}

func hasFault(faults []Fault, code string) bool {
	for _, f := range faults {
		if f.Code == code {
			return true
		}
	}
	return false
}

// faultToMap converts a Fault into the snake_case map used by tool outputs.
func faultToMap(f Fault) map[string]any {
	return map[string]any{
		"code":     f.Code,
		"severity": f.Severity,
		"resource": f.Resource,
		"message":  f.Message,
	}
}

func faultsToMaps(faults []Fault) []map[string]any {
	result := make([]map[string]any, 0, len(faults))
	for _, f := range faults {
		result = append(result, faultToMap(f))
	}
	return result
}

func faultCodes(faults []Fault) []string {
	result := make([]string, 0, len(faults))
	for _, f := range faults {
		result = append(result, f.Code)
	}
	return result
}
