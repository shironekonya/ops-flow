package executor

import (
	"fmt"
	"strings"
	"time"

	"ops-platform/internal/task"
)

// paramOr returns params[key] when non-empty, otherwise the fallback value.
func paramOr(params map[string]string, key, fallback string) string {
	if v := strings.TrimSpace(params[key]); v != "" {
		return v
	}
	return strings.TrimSpace(fallback)
}

// paramDuration parses params[key] as a duration, falling back to def.
func paramDuration(params map[string]string, key string, def time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(params[key])
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("params.%s must be a duration such as 30s or 5m, got %q", key, raw)
	}
	if d <= 0 {
		return 0, fmt.Errorf("params.%s must be positive, got %q", key, raw)
	}
	return d, nil
}

// failure builds a failed outcome that keeps whatever happened so far in the log.
func failure(lines []string, format string, args ...any) Outcome {
	return Outcome{
		ExitCode: 1,
		Log:      logLines(lines),
		Error:    fmt.Sprintf(format, args...),
	}
}

func logLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// withDefaults fills the task params map so handlers can read it safely.
func withDefaults(t *task.Task) map[string]string {
	if t.Params == nil {
		return map[string]string{}
	}
	return t.Params
}
