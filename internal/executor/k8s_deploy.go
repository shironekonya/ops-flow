package executor

import (
	"context"
	"fmt"
	"time"

	"ops-platform/internal/k8sclient"
	"ops-platform/internal/task"
)

// KubernetesClient is the subset of k8sclient used by the k8s_deploy handler.
type KubernetesClient interface {
	ContainerImage(ctx context.Context, namespace, deployment, container string) (string, error)
	SetImage(ctx context.Context, namespace, deployment, container, image string) (string, error)
	WaitReady(ctx context.Context, namespace, deployment string, timeout, poll time.Duration) (*k8sclient.RolloutStatus, error)
}

// K8sDeploy rolls out a new container image and waits until the deployment is ready.
type K8sDeploy struct {
	Client  KubernetesClient
	Poll    time.Duration
	Timeout time.Duration
}

// Type implements Handler.
func (h K8sDeploy) Type() string { return "k8s_deploy" }

// Execute implements Handler.
//
// 参数：namespace、deployment、image（必填），container、timeout、poll（可选）。
func (h K8sDeploy) Execute(ctx context.Context, t *task.Task) Outcome {
	params := withDefaults(t)
	namespace := paramOr(params, "namespace", "")
	deployment := paramOr(params, "deployment", "")
	image := paramOr(params, "image", "")
	container := paramOr(params, "container", "")
	if namespace == "" || deployment == "" || image == "" {
		return failure(nil, "namespace, deployment and image are required params")
	}

	timeout, err := paramDuration(params, "timeout", h.Timeout)
	if err != nil {
		return failure(nil, "%v", err)
	}
	poll, err := paramDuration(params, "poll", h.Poll)
	if err != nil {
		return failure(nil, "%v", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var lines []string
	current, err := h.Client.ContainerImage(runCtx, namespace, deployment, container)
	if err != nil {
		return failure(lines, "read current image: %v", err)
	}
	lines = append(lines, fmt.Sprintf("target=%s/%s container=%s current=%s desired=%s",
		namespace, deployment, containerLabel(container), current, image))

	previous, err := h.Client.SetImage(runCtx, namespace, deployment, container, image)
	if err != nil {
		return failure(lines, "set image: %v", err)
	}
	lines = append(lines, fmt.Sprintf("updated=%s -> %s", previous, image))

	status, err := h.Client.WaitReady(runCtx, namespace, deployment, timeout, poll)
	if err != nil {
		if status != nil {
			lines = append(lines, "last_status="+status.String())
		}
		return failure(lines, "wait for rollout: %v", err)
	}
	lines = append(lines, "ready="+status.String())

	return Outcome{
		ExitCode: 0,
		Log:      logLines(lines),
		Data: map[string]string{
			"namespace":      namespace,
			"deployment":     deployment,
			"container":      container,
			"image":          image,
			"previous_image": previous,
		},
	}
}

func containerLabel(container string) string {
	if container == "" {
		return "(single)"
	}
	return container
}
