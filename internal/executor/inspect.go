package executor

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"ops-platform/internal/task"
)

// InspectTool is an in-process Go inspection tool selected by task.Command.
type InspectTool func(ctx context.Context) (string, error)

// Inspect dispatches go_inspect tasks to a named in-process tool.
// 函数作为 value 存进 map，就是**策略模式**：统一接口，不同实现，按名称分发任务
type Inspect struct {
	Tools map[string]InspectTool
	// Timeout bounds one execution. Zero means no explicit deadline.
	Timeout time.Duration
	// MaxLogBytes truncates the report. Zero uses DefaultMaxLogBytes.
	MaxLogBytes int
}

// NewInspect builds a go_inspect handler over the given tools.
func NewInspect(tools map[string]InspectTool, timeout time.Duration, maxLogBytes int) *Inspect {
	return &Inspect{Tools: tools, Timeout: timeout, MaxLogBytes: maxLogBytes}
}

// Type implements Handler.
func (i *Inspect) Type() string { return "go_inspect" }

// Execute implements Handler.
func (i *Inspect) Execute(ctx context.Context, t *task.Task) Outcome {
	tool, ok := i.Tools[t.Command]
	if !ok {
		return Outcome{ExitCode: 1, Error: fmt.Sprintf("unknown inspect tool %q", t.Command)}
	}

	runCtx := ctx
	if i.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, i.Timeout)
		defer cancel()
	}

	out, err := tool(runCtx)
	if err != nil {
		return Outcome{ExitCode: 1, Log: truncate(out, i.maxLogBytes()), Error: err.Error()}
	}
	return Outcome{ExitCode: 0, Log: truncate(out, i.maxLogBytes())}
}

func (i *Inspect) maxLogBytes() int {
	if i.MaxLogBytes <= 0 {
		return DefaultMaxLogBytes
	}
	return i.MaxLogBytes
}

// BuiltinTools returns the in-process inspection tools available as go_inspect tasks.
func BuiltinTools() map[string]InspectTool {
	return map[string]InspectTool{
		"runtime_info": RuntimeInfo,
	}
}

// RuntimeInfo reports basic Go runtime statistics as the demo inspection tool.
func RuntimeInfo(context.Context) (string, error) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return fmt.Sprintf("go_version=%s\ngoos=%s\ngoarch=%s\ngoroutines=%d\nheap_alloc_bytes=%d\nheap_sys_bytes=%d\ngc_cycles=%d\n",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumGoroutine(),
		m.HeapAlloc, m.HeapSys, m.NumGC), nil
}
