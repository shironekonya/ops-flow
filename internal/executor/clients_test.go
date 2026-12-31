package executor_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"ops-platform/internal/executor"
	"ops-platform/internal/jenkinsclient"
	"ops-platform/internal/k8sclient"
	"ops-platform/internal/promclient"
	"ops-platform/internal/task"
)

// --- jenkins_build ---

type fakeJenkins struct {
	job        *jenkinsclient.Job
	jobErr     error
	queueURL   string
	triggerErr error
	build      *jenkinsclient.Build
	buildErr   error
	params     map[string]string
}

func (f *fakeJenkins) GetJob(context.Context, string) (*jenkinsclient.Job, error) {
	return f.job, f.jobErr
}

func (f *fakeJenkins) TriggerBuild(_ context.Context, _ string, params map[string]string) (string, error) {
	f.params = params
	return f.queueURL, f.triggerErr
}

func (f *fakeJenkins) WaitForBuild(context.Context, string, time.Duration) (*jenkinsclient.QueueItem, error) {
	return &jenkinsclient.QueueItem{ID: 228, BuildNumber: 7, BuildURL: "http://jenkins/job/x/7/"}, nil
}

func (f *fakeJenkins) WaitFinish(context.Context, string, int, time.Duration) (*jenkinsclient.Build, error) {
	return f.build, f.buildErr
}

func TestJenkinsBuildHandlerSuccess(t *testing.T) {
	fake := &fakeJenkins{
		job:      &jenkinsclient.Job{Name: "deploy", Buildable: true, Parameters: []jenkinsclient.JobParameter{{Name: "ENV"}}},
		queueURL: "http://jenkins/queue/item/228/",
		build:    &jenkinsclient.Build{Number: 7, Result: "SUCCESS", DurationMS: 4200, URL: "http://jenkins/job/deploy/7/"},
	}
	h := executor.JenkinsBuild{Client: fake, Poll: time.Millisecond, Timeout: time.Minute}

	out := h.Execute(context.Background(), &task.Task{
		Type:    "jenkins_build",
		Command: "deploy",
		Params:  map[string]string{"param.ENV": "prod"},
	})

	if out.ExitCode != 0 || out.Error != "" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if out.Data["build_number"] != "7" || out.Data["result"] != "SUCCESS" {
		t.Fatalf("unexpected data: %v", out.Data)
	}
	if fake.params["ENV"] != "prod" {
		t.Fatalf("build params not forwarded: %v", fake.params)
	}
	if !strings.Contains(out.Log, "queue=") || !strings.Contains(out.Log, "result=SUCCESS") {
		t.Fatalf("unexpected log: %q", out.Log)
	}
}

func TestJenkinsBuildHandlerFailureResult(t *testing.T) {
	fake := &fakeJenkins{
		job:      &jenkinsclient.Job{Name: "deploy"},
		queueURL: "http://jenkins/queue/item/1/",
		build:    &jenkinsclient.Build{Number: 3, Result: "FAILURE", URL: "http://jenkins/job/deploy/3/"},
	}
	h := executor.JenkinsBuild{Client: fake, Poll: time.Millisecond, Timeout: time.Minute}

	out := h.Execute(context.Background(), &task.Task{Type: "jenkins_build", Command: "deploy"})
	if out.ExitCode != 1 {
		t.Fatalf("exit code = %d, want 1", out.ExitCode)
	}
	if !strings.Contains(out.Error, "FAILURE") {
		t.Fatalf("unexpected error: %q", out.Error)
	}
}

func TestJenkinsBuildHandlerRequiresJob(t *testing.T) {
	h := executor.JenkinsBuild{Client: &fakeJenkins{}, Timeout: time.Minute}
	out := h.Execute(context.Background(), &task.Task{Type: "jenkins_build"})
	if out.ExitCode != 1 || !strings.Contains(out.Error, "job is required") {
		t.Fatalf("unexpected outcome: %+v", out)
	}
}

// --- k8s_deploy ---

type fakeK8s struct {
	current  string
	previous string
	setErr   error
	waited   bool
	waitErr  error
}

func (f *fakeK8s) ContainerImage(context.Context, string, string, string) (string, error) {
	return f.current, nil
}

func (f *fakeK8s) SetImage(context.Context, string, string, string, string) (string, error) {
	return f.previous, f.setErr
}

func (f *fakeK8s) WaitReady(context.Context, string, string, time.Duration, time.Duration) (*k8sclient.RolloutStatus, error) {
	f.waited = true
	if f.waitErr != nil {
		return &k8sclient.RolloutStatus{Desired: 2, Available: 1}, f.waitErr
	}
	return &k8sclient.RolloutStatus{Desired: 2, Updated: 2, Available: 2, Ready: 2}, nil
}

func TestK8sDeployHandlerSuccess(t *testing.T) {
	fake := &fakeK8s{current: "nginx:1.25", previous: "nginx:1.25"}
	h := executor.K8sDeploy{Client: fake, Poll: time.Millisecond, Timeout: time.Minute}

	out := h.Execute(context.Background(), &task.Task{
		Type:   "k8s_deploy",
		Params: map[string]string{"namespace": "ns", "deployment": "app", "image": "nginx:1.26"},
	})

	if out.ExitCode != 0 || out.Error != "" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if out.Data["previous_image"] != "nginx:1.25" || out.Data["image"] != "nginx:1.26" {
		t.Fatalf("unexpected data: %v", out.Data)
	}
	if !fake.waited {
		t.Fatal("handler did not wait for readiness")
	}
}

func TestK8sDeployHandlerRequiresParams(t *testing.T) {
	h := executor.K8sDeploy{Client: &fakeK8s{}, Timeout: time.Minute}
	out := h.Execute(context.Background(), &task.Task{Type: "k8s_deploy", Params: map[string]string{"namespace": "ns"}})
	if out.ExitCode != 1 || !strings.Contains(out.Error, "required") {
		t.Fatalf("unexpected outcome: %+v", out)
	}
}

func TestK8sDeployHandlerRolloutFailure(t *testing.T) {
	fake := &fakeK8s{previous: "nginx:1.25", waitErr: errors.New("not ready within 1m")}
	h := executor.K8sDeploy{Client: fake, Poll: time.Millisecond, Timeout: time.Minute}

	out := h.Execute(context.Background(), &task.Task{
		Type:   "k8s_deploy",
		Params: map[string]string{"namespace": "ns", "deployment": "app", "image": "nginx:1.26"},
	})
	if out.ExitCode != 1 || !strings.Contains(out.Error, "not ready") {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if !strings.Contains(out.Log, "last_status=") {
		t.Fatalf("log should keep the last status: %q", out.Log)
	}
}

// --- prometheus_verify ---

type fakeProm struct {
	result *promclient.QueryResult
	err    error
}

func (f *fakeProm) InstantQuery(context.Context, string) (*promclient.QueryResult, error) {
	return f.result, f.err
}

func TestPrometheusVerifyHandlerPass(t *testing.T) {
	fake := &fakeProm{result: &promclient.QueryResult{Type: "vector", Samples: []promclient.Sample{
		{Labels: map[string]string{"job": "api"}, Value: 1},
		{Labels: map[string]string{"job": "web"}, Value: 2},
	}}}
	h := executor.PrometheusVerify{Client: fake, Timeout: time.Minute}

	out := h.Execute(context.Background(), &task.Task{Type: "prometheus_verify", Command: "up"})
	if out.ExitCode != 0 || out.Error != "" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	if out.Data["samples"] != "2" || out.Data["violated"] != "0" {
		t.Fatalf("unexpected data: %v", out.Data)
	}
}

func TestPrometheusVerifyHandlerViolation(t *testing.T) {
	fake := &fakeProm{result: &promclient.QueryResult{Type: "vector", Samples: []promclient.Sample{
		{Labels: map[string]string{"job": "api"}, Value: 0},
	}}}
	h := executor.PrometheusVerify{Client: fake, Timeout: time.Minute}

	out := h.Execute(context.Background(), &task.Task{
		Type:   "prometheus_verify",
		Params: map[string]string{"query": "up", "operator": ">=", "threshold": "1"},
	})
	if out.ExitCode != 1 || !strings.Contains(out.Error, "violated") {
		t.Fatalf("unexpected outcome: %+v", out)
	}
}

func TestPrometheusVerifyHandlerEmptyAndBadOperator(t *testing.T) {
	h := executor.PrometheusVerify{Client: &fakeProm{result: &promclient.QueryResult{Type: "vector"}}, Timeout: time.Minute}
	out := h.Execute(context.Background(), &task.Task{Type: "prometheus_verify", Command: "up"})
	if out.ExitCode != 1 || !strings.Contains(out.Error, "no samples") {
		t.Fatalf("unexpected outcome: %+v", out)
	}

	out = h.Execute(context.Background(), &task.Task{
		Type:   "prometheus_verify",
		Params: map[string]string{"query": "up", "operator": "~="},
	})
	if out.ExitCode != 1 || !strings.Contains(out.Error, "unsupported operator") {
		t.Fatalf("unexpected outcome: %+v", out)
	}
}
