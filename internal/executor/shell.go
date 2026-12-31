package executor

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"ops-platform/internal/task"
)

// Shell runs an external command and merges stdout/stderr into the task log.
type Shell struct {
	// Timeout bounds one execution. Zero means no explicit deadline.
	Timeout time.Duration
	// MaxLogBytes truncates the captured output. Zero uses DefaultMaxLogBytes.
	MaxLogBytes int
}

// Type implements Handler.
func (s Shell) Type() string { return "shell" }

// Execute implements Handler.
func (s Shell) Execute(ctx context.Context, t *task.Task) Outcome {
	runCtx := ctx
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(runCtx, t.Command, t.Args...) //exec是go标准库提供的命令执行工具
	// 超时只杀直接子进程；WaitDelay 保证孙进程占着管道时 Wait 也能及时返回。
	cmd.WaitDelay = time.Second
	out := newLimitedBuffer(s.maxLogBytes())
	cmd.Stdout = out
	cmd.Stderr = out

	err := cmd.Run()
	res := Outcome{ExitCode: exitCodeOf(err), Log: out.String()}
	switch {
	case err == nil:
		return res
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		res.ExitCode = -1
		res.Error = fmt.Sprintf("task timed out after %s", s.Timeout)
	case errors.Is(ctx.Err(), context.Canceled):
		res.ExitCode = -1
		res.Error = "task canceled during shutdown"
	default:
		res.Error = err.Error()
	}
	return res
}

func (s Shell) maxLogBytes() int {
	if s.MaxLogBytes <= 0 {
		return DefaultMaxLogBytes
	}
	return s.MaxLogBytes
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}
