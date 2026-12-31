// Command jenkins-check triggers one Jenkins job and follows it to its final result.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"ops-platform/internal/jenkinsclient"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "jenkins-check: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		baseURL = flag.String("url", os.Getenv("JENKINS_URL"), "Jenkins base URL, e.g. http://jenkins.example.com:8080")
		job     = flag.String("job", "", "job name, use folder/job for nested jobs")
		timeout = flag.Duration("timeout", 10*time.Minute, "overall wait timeout")
		poll    = flag.Duration("poll", 2*time.Second, "poll interval for queue and build status")
		params  paramsFlag
	)
	flag.Var(&params, "param", "build parameter in k=v form, repeatable")
	flag.Parse()

	if strings.TrimSpace(*job) == "" {
		return errors.New("-job is required")
	}

	client, err := jenkinsclient.New(jenkinsclient.Config{
		BaseURL:  *baseURL,
		User:     os.Getenv("JENKINS_USER"),
		APIToken: os.Getenv("JENKINS_TOKEN"),
		Timeout:  30 * time.Second,
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	meta, err := client.GetJob(ctx, *job)
	if err != nil {
		return fmt.Errorf("read job %s: %w", *job, err)
	}

	fmt.Printf("job:        %s\n", *job)
	fmt.Printf("buildable:  %t\n", meta.Buildable)
	fmt.Printf("params:     %s\n", params)
	if len(meta.Parameters) > 0 {
		fmt.Printf("parameters:\n")
		for _, p := range meta.Parameters {
			fmt.Printf("  - %-24s default=%q (%s)\n", p.Name, p.DefaultValue, p.Type)
		}
	}

	queueURL, err := client.TriggerBuild(ctx, *job, params)
	if err != nil {
		return fmt.Errorf("trigger build: %w", err)
	}
	fmt.Printf("triggered: queue item %s\n", queueURL)

	item, err := client.WaitForBuild(ctx, queueURL, *poll)
	if err != nil {
		return fmt.Errorf("wait for build to start: %w", err)
	}
	fmt.Printf("started:  build #%d\n", item.BuildNumber)

	build, err := client.WaitFinish(ctx, *job, item.BuildNumber, *poll)
	if err != nil {
		return fmt.Errorf("wait for build to finish: %w", err)
	}

	fmt.Printf("result:   %s\n", build.Result)
	fmt.Printf("duration: %s\n", time.Duration(build.DurationMS)*time.Millisecond)
	fmt.Printf("url:      %s\n", build.URL)

	if build.Result != "SUCCESS" {
		return fmt.Errorf("build #%d finished with %s", build.Number, build.Result)
	}
	return nil
}

// paramsFlag collects repeated -param k=v flags.
type paramsFlag map[string]string

func (p paramsFlag) String() string {
	if len(p) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+p[k])
	}
	return "{" + strings.Join(pairs, ", ") + "}"
}

func (p paramsFlag) Set(value string) error {
	k, v, ok := strings.Cut(value, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return fmt.Errorf("parameter %q must be k=v", value)
	}
	p[strings.TrimSpace(k)] = v
	return nil
}
