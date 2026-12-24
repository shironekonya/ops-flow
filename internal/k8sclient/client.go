// Package k8sclient initializes and wraps the Kubernetes client-go clientset
// for read-only status queries used by OpsFlow tools.
package k8sclient

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"opsflow/internal/tools"
)

// Config configures the Kubernetes client.
type Config struct {
	KubeconfigPath string
	Namespace      string
	Timeout        time.Duration
}

func (c Config) withDefaults() Config {
	c.KubeconfigPath = strings.TrimSpace(c.KubeconfigPath)
	c.Namespace = strings.TrimSpace(c.Namespace)
	if c.Namespace == "" {
		c.Namespace = "default"
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	return c
}

// Client provides read-only access to a Kubernetes cluster.
type Client struct {
	iface     kubernetes.Interface
	namespace string
	timeout   time.Duration
}

// New builds a Client from kubeconfig (explicit path or default discovery) and
// falls back to in-cluster config when no kubeconfig is available.
func New(cfg Config) (*Client, error) {
	explicitNamespace := strings.TrimSpace(cfg.Namespace) != ""
	cfg = cfg.withDefaults()
	restCfg, ns, err := loadRESTConfig(cfg)
	if err != nil {
		return nil, err
	}
	if !explicitNamespace && ns != "" {
		cfg.Namespace = ns
	}
	iface, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("create kubernetes clientset: %w", err)
	}
	return NewWithInterface(iface, cfg), nil
}

// NewWithInterface builds a Client around an injected clientset, primarily for
// tests using k8s.io/client-go/kubernetes/fake.
func NewWithInterface(iface kubernetes.Interface, cfg Config) *Client {
	cfg = cfg.withDefaults()
	return &Client{iface: iface, namespace: cfg.Namespace, timeout: cfg.Timeout}
}

func loadRESTConfig(cfg Config) (*rest.Config, string, error) {
	var restCfg *rest.Config
	var err error
	var namespace string
	if cfg.KubeconfigPath != "" {
		loading := &clientcmd.ClientConfigLoadingRules{ExplicitPath: cfg.KubeconfigPath}
		clientCfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loading, nil)
		restCfg, err = clientCfg.ClientConfig()
		if err != nil {
			return nil, "", fmt.Errorf("load kubeconfig %q: %w", cfg.KubeconfigPath, err)
		}
		if ns, _, nsErr := clientCfg.Namespace(); nsErr == nil {
			namespace = ns
		}
	} else {
		loading := clientcmd.NewDefaultClientConfigLoadingRules()
		clientCfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loading, &clientcmd.ConfigOverrides{})
		restCfg, err = clientCfg.ClientConfig()
		if err == nil {
			if ns, _, nsErr := clientCfg.Namespace(); nsErr == nil {
				namespace = ns
			}
		} else {
			inCluster, icErr := rest.InClusterConfig()
			if icErr != nil {
				return nil, "", fmt.Errorf("load kubeconfig: %w (in-cluster: %v)", err, icErr)
			}
			restCfg = inCluster
		}
	}
	restCfg.Timeout = cfg.Timeout
	return restCfg, namespace, nil
}

// Interface returns the underlying clientset.
func (c *Client) Interface() kubernetes.Interface { return c.iface }

// Namespace returns the default namespace.
func (c *Client) Namespace() string { return c.namespace }

// Context derives a timeout-bounded context for a Kubernetes API call.
func (c *Client) Context(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, c.timeout)
}

// WrapError maps a Kubernetes API error to a categorized *tools.ToolError.
// Permission and not-found errors are business failures (not retried); API
// timeouts are transient system failures (retried by the executor).
func (c *Client) WrapError(tool, resource string, err error) error {
	if err == nil {
		return nil
	}
	var toolErr *tools.ToolError
	if errors.As(err, &toolErr) {
		return toolErr
	}
	message := fmt.Sprintf("%s query failed", resource)
	switch {
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": permission denied", Err: err}
	case apierrors.IsNotFound(err):
		return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": resource not found", Err: err}
	case errors.Is(err, context.DeadlineExceeded), apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return &tools.ToolError{Category: tools.CategoryTimeout, Tool: tool, Message: message + ": api timeout", Err: err}
	case errors.Is(err, context.Canceled):
		return &tools.ToolError{Category: tools.CategoryExecution, Tool: tool, Message: message + ": canceled", Err: err}
	default:
		return &tools.ToolError{Category: tools.CategoryInternal, Tool: tool, Message: message, Err: err}
	}
}
