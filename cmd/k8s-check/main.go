// Command k8s-check updates a Deployment container image and waits for the rollout to be ready.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"ops-platform/internal/k8sclient"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "k8s-check: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		kubeconfig  = flag.String("kubeconfig", defaultKubeconfig(), "path to kubeconfig, empty means in-cluster config")
		contextName = flag.String("context", "", "kubeconfig context, default is current-context")
		namespace   = flag.String("namespace", "default", "namespace of the deployment")
		deployment  = flag.String("deployment", "", "deployment name")
		container   = flag.String("container", "", "container name, optional when the pod has a single container")
		image       = flag.String("image", "", "image to roll out")
		timeout     = flag.Duration("timeout", 5*time.Minute, "rollout wait timeout")
		poll        = flag.Duration("poll", 2*time.Second, "rollout status poll interval")
		restore     = flag.Bool("restore", false, "roll back to the previous image after the new image is ready")
	)
	flag.Parse()

	if *deployment == "" || *image == "" {
		return errors.New("-deployment and -image are required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := k8sclient.New(*kubeconfig, *contextName)
	if err != nil {
		return err
	}

	current, err := client.ContainerImage(ctx, *namespace, *deployment, *container)
	if err != nil {
		return err
	}
	fmt.Printf("target:    %s/%s\n", *namespace, *deployment)
	fmt.Printf("container: %s\n", containerLabel(*container))
	fmt.Printf("current:   %s\n", current)
	fmt.Printf("desired:   %s\n", *image)

	previous, err := client.SetImage(ctx, *namespace, *deployment, *container, *image)
	if err != nil {
		return err
	}
	fmt.Printf("updated:   %s -> %s\n", previous, *image)

	status, err := client.WaitReady(ctx, *namespace, *deployment, *timeout, *poll)
	if err != nil {
		if status != nil {
			fmt.Printf("last_status: %s\n", status)
		}
		return fmt.Errorf("wait for rollout: %w", err)
	}
	fmt.Printf("ready:     %s\n", status)
	fmt.Printf("took:      rollout reached ready within %s\n", *timeout)

	if !*restore {
		return nil
	}

	fmt.Printf("restore:   rolling back to %s\n", previous)
	rolled, err := client.SetImage(ctx, *namespace, *deployment, *container, previous)
	if err != nil {
		return err
	}
	status, err = client.WaitReady(ctx, *namespace, *deployment, *timeout, *poll)
	if err != nil {
		return fmt.Errorf("wait for restore: %w", err)
	}
	fmt.Printf("restored:  %s -> %s\n", rolled, previous)
	fmt.Printf("ready:     %s\n", status)
	return nil
}

func containerLabel(container string) string {
	if container == "" {
		return "(single container)"
	}
	return container
}

func defaultKubeconfig() string {
	if path := os.Getenv("KUBECONFIG"); path != "" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".kube", "config")
}
