// Command prom-check runs one PromQL query against Prometheus and prints the samples.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"ops-platform/internal/promclient"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "prom-check: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		baseURL = flag.String("url", os.Getenv("PROM_URL"), "Prometheus base URL, e.g. http://127.0.0.1:9090")
		query   = flag.String("query", "up", "PromQL expression to evaluate")
		timeout = flag.Duration("timeout", 15*time.Second, "request timeout")
	)
	flag.Parse()

	c, err := promclient.New(promclient.Config{
		BaseURL:     *baseURL,
		Timeout:     *timeout,
		Username:    os.Getenv("PROM_USER"),
		Password:    os.Getenv("PROM_PASSWORD"),
		BearerToken: os.Getenv("PROM_TOKEN"),
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	startedAt := time.Now()
	res, err := c.InstantQuery(ctx, *query)
	if err != nil {
		return err
	}

	fmt.Printf("query:       %s\n", *query)
	fmt.Printf("result_type: %s\n", res.Type)
	fmt.Printf("samples:     %d\n", len(res.Samples))
	fmt.Printf("took:        %s\n", time.Since(startedAt).Round(time.Millisecond))
	for _, s := range res.Samples {
		fmt.Printf("  %-60s %v\n", formatLabels(s.Labels), s.Value)
	}
	return nil
}

func formatLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s=%q", k, labels[k])
	}
	b.WriteString("}")
	return b.String()
}
