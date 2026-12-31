package executor

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"ops-platform/internal/jenkinsclient"
	"ops-platform/internal/task"
)

// JenkinsClient is the subset of jenkinsclient used by the jenkins_build handler.
type JenkinsClient interface {
	GetJob(ctx context.Context, job string) (*jenkinsclient.Job, error)
	TriggerBuild(ctx context.Context, job string, params map[string]string) (string, error)
	WaitForBuild(ctx context.Context, queueURL string, poll time.Duration) (*jenkinsclient.QueueItem, error)
	WaitFinish(ctx context.Context, job string, number int, poll time.Duration) (*jenkinsclient.Build, error)
}

// JenkinsBuild triggers a Jenkins job and waits for its result.
type JenkinsBuild struct {
	Client  JenkinsClient
	Poll    time.Duration
	Timeout time.Duration
}

// Type implements Handler.
func (h JenkinsBuild) Type() string { return "jenkins_build" }

// Execute implements Handler.
//
// 参数：job（缺省取 command）、param.<NAME> 作为构建参数、timeout、poll。
func (h JenkinsBuild) Execute(ctx context.Context, t *task.Task) Outcome {
	params := withDefaults(t)
	job := paramOr(params, "job", t.Command)
	if job == "" {
		return failure(nil, "job is required, set params.job or command")
	}

	timeout, err := paramDuration(params, "timeout", h.Timeout)
	if err != nil {
		return failure(nil, "%v", err)
	}
	poll, err := paramDuration(params, "poll", h.Poll)
	if err != nil {
		return failure(nil, "%v", err)
	}

	buildParams := map[string]string{}
	for k, v := range params {
		if name, ok := strings.CutPrefix(k, "param."); ok {
			buildParams[name] = v
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var lines []string
	meta, err := h.Client.GetJob(runCtx, job)
	if err != nil {
		return failure(lines, "read job %s: %v", job, err)
	}
	lines = append(lines, fmt.Sprintf("job=%s buildable=%t parameters=%d", job, meta.Buildable, len(meta.Parameters)))

	queueURL, err := h.Client.TriggerBuild(runCtx, job, buildParams)
	if err != nil {
		return failure(lines, "trigger job %s: %v", job, err)
	}
	lines = append(lines, "queue="+queueURL)

	item, err := h.Client.WaitForBuild(runCtx, queueURL, poll)
	if err != nil {
		return failure(lines, "wait for build to start: %v", err)
	}
	lines = append(lines, fmt.Sprintf("build=#%d", item.BuildNumber))

	build, err := h.Client.WaitFinish(runCtx, job, item.BuildNumber, poll)
	if err != nil {
		return failure(lines, "wait for build #%d: %v", item.BuildNumber, err)
	}
	lines = append(lines, fmt.Sprintf("result=%s duration=%s url=%s",
		build.Result, time.Duration(build.DurationMS)*time.Millisecond, build.URL))

	out := Outcome{
		ExitCode: 0,
		Log:      logLines(lines),
		Data: map[string]string{
			"job":          job,
			"build_number": strconv.Itoa(build.Number),
			"result":       build.Result,
		},
	}
	if build.Result != "SUCCESS" {
		out.ExitCode = 1
		out.Error = fmt.Sprintf("build #%d finished with %s", build.Number, build.Result)
	}
	return out
}
