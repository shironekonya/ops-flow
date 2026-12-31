package executor

import (
	"fmt"
	"strings"
)

// DefaultMaxLogBytes is the default cap for a captured task log.
const DefaultMaxLogBytes = 64 << 10

// limitedBuffer collects output up to a byte limit and records what was dropped.
// os/exec serialises writes when stdout and stderr point at the same writer,
// which is how the merged log stays intact.
type limitedBuffer struct {
	limit   int
	buf     strings.Builder
	dropped int
}

func newLimitedBuffer(limit int) *limitedBuffer {
	if limit <= 0 {
		limit = DefaultMaxLogBytes
	}
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		b.buf.Write(p[:remaining])
	}
	if len(p) > remaining {
		b.dropped += len(p) - remaining
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	if b.dropped == 0 {
		return b.buf.String()
	}
	return b.buf.String() + fmt.Sprintf("\n... [truncated: %d bytes dropped, limit %d bytes]\n", b.dropped, b.limit)
}

// truncate applies the same limit to in-process output that never went through a pipe.
func truncate(s string, limit int) string {
	if limit <= 0 {
		limit = DefaultMaxLogBytes
	}
	if len(s) <= limit {
		return s
	}
	return s[:limit] + fmt.Sprintf("\n... [truncated: %d bytes dropped, limit %d bytes]\n", len(s)-limit, limit)
}
