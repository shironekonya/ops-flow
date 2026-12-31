// Package k8sclient wraps the Kubernetes API for the two operations the release flow
// needs: update a Deployment container image and wait until the rollout is ready.
package k8sclient

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Client is a thin wrapper over the Kubernetes API.
type Client struct {
	cs kubernetes.Interface
}

// New builds a client from a kubeconfig path. An empty path falls back to in-cluster config.
func New(kubeconfigPath, contextName string) (*Client, error) {
	cfg, err := restConfig(kubeconfigPath, contextName)
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes client: %w", err)
	}
	return &Client{cs: cs}, nil
}

// NewWithClientset wraps an existing clientset, used by tests.
func NewWithClientset(cs kubernetes.Interface) *Client {
	return &Client{cs: cs}
}

func restConfig(kubeconfigPath, contextName string) (*rest.Config, error) {
	if strings.TrimSpace(kubeconfigPath) == "" {
		cfg, err := rest.InClusterConfig()
		if err != nil {
			return nil, fmt.Errorf("build in-cluster config: %w (pass a kubeconfig for out-of-cluster use)", err)
		}
		return cfg, nil
	}

	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfigPath
	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig %s: %w", kubeconfigPath, err)
	}
	return cfg, nil
}

// ContainerImage returns the image a container currently runs.
func (c *Client) ContainerImage(ctx context.Context, namespace, deployment, container string) (string, error) {
	_, ctr, err := c.container(ctx, namespace, deployment, container)
	if err != nil {
		return "", err
	}
	return ctr.Image, nil
}

// SetImage updates one container image of a Deployment and returns the previous image.
// When the image already matches nothing is written, so no needless rollout is triggered.
func (c *Client) SetImage(ctx context.Context, namespace, deployment, container, image string) (string, error) {
	if strings.TrimSpace(image) == "" {
		return "", errors.New("image is empty")
	}

	d, ctr, err := c.container(ctx, namespace, deployment, container)
	if err != nil {
		return "", err
	}
	previous := ctr.Image
	if previous == image {
		return previous, nil
	}

	for i := range d.Spec.Template.Spec.Containers {
		if d.Spec.Template.Spec.Containers[i].Name == ctr.Name {
			d.Spec.Template.Spec.Containers[i].Image = image
		}
	}
	if _, err := c.cs.AppsV1().Deployments(namespace).Update(ctx, d, metav1.UpdateOptions{}); err != nil {
		return "", fmt.Errorf("update deployment %s/%s: %w", namespace, deployment, err)
	}
	return previous, nil
}

// RolloutStatus is the observable state of a Deployment rollout.
type RolloutStatus struct {
	Desired            int32
	Updated            int32
	Available          int32
	Ready              int32
	Generation         int64
	ObservedGeneration int64
}

// String renders the status for logs.
func (s RolloutStatus) String() string {
	return fmt.Sprintf("desired=%d updated=%d available=%d ready=%d generation=%d observed=%d",
		s.Desired, s.Updated, s.Available, s.Ready, s.Generation, s.ObservedGeneration)
}

// WaitReady polls a Deployment until its rollout completes or the timeout expires.
func (c *Client) WaitReady(ctx context.Context, namespace, deployment string, timeout, poll time.Duration) (*RolloutStatus, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if poll <= 0 {
		poll = 2 * time.Second
	}

	deadline := time.Now().Add(timeout)
	for {
		status, ready, err := c.rollout(ctx, namespace, deployment)
		if err != nil {
			return nil, err
		}
		if ready {
			return status, nil
		}
		if time.Now().After(deadline) {
			return status, fmt.Errorf("deployment %s/%s not ready within %s: %s", namespace, deployment, timeout, status)
		}
		select {
		case <-ctx.Done():
			return status, fmt.Errorf("waiting for deployment %s/%s: %w", namespace, deployment, ctx.Err())
		case <-time.After(poll):
		}
	}
}

func (c *Client) rollout(ctx context.Context, namespace, deployment string) (*RolloutStatus, bool, error) {
	d, err := c.cs.AppsV1().Deployments(namespace).Get(ctx, deployment, metav1.GetOptions{})
	if err != nil {
		return nil, false, fmt.Errorf("get deployment %s/%s: %w", namespace, deployment, err)
	}

	desired := int32(1)
	if d.Spec.Replicas != nil {
		desired = *d.Spec.Replicas
	}
	status := &RolloutStatus{
		Desired:            desired,
		Updated:            d.Status.UpdatedReplicas,
		Available:          d.Status.AvailableReplicas,
		Ready:              d.Status.ReadyReplicas,
		Generation:         d.Generation,
		ObservedGeneration: d.Status.ObservedGeneration,
	}

	ready := d.Status.ObservedGeneration >= d.Generation &&
		d.Status.UpdatedReplicas == desired &&
		d.Status.AvailableReplicas >= desired &&
		d.Status.Replicas == desired
	return status, ready, nil
}

// container resolves a container by name. An empty name is only allowed when the
// Deployment has exactly one container.
func (c *Client) container(ctx context.Context, namespace, deployment, container string) (*appsv1.Deployment, *corev1.Container, error) {
	d, err := c.cs.AppsV1().Deployments(namespace).Get(ctx, deployment, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("get deployment %s/%s: %w", namespace, deployment, err)
	}

	containers := d.Spec.Template.Spec.Containers
	if len(containers) == 0 {
		return nil, nil, fmt.Errorf("deployment %s/%s has no containers", namespace, deployment)
	}
	if strings.TrimSpace(container) == "" {
		if len(containers) > 1 {
			return nil, nil, fmt.Errorf("deployment %s/%s has %d containers, pass the container name explicitly",
				namespace, deployment, len(containers))
		}
		return d, &containers[0], nil
	}
	for i := range containers {
		if containers[i].Name == container {
			return d, &containers[i], nil
		}
	}
	return nil, nil, fmt.Errorf("container %q not found in deployment %s/%s", container, namespace, deployment)
}
