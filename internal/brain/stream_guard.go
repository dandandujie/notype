package brain

import (
	"fmt"
	"strings"
)

const maxPendingChunks = 256

// StreamDelta represents a positioned text chunk from a streaming provider that
// may retry, reconnect, or deliver duplicate/out-of-order deltas.
type StreamDelta struct {
	Attempt int
	Offset  int
	Text    string
}

// StreamGuard ports freefall/brain/stream_guard.py so each streamed command line
// executes at most once:
//   - duplicate chunks at an already-seen offset are dropped;
//   - out-of-order chunks ahead of a gap wait until the gap fills;
//   - a retried attempt must match the prefix already executed, or Diverged is set
//     and the turn stops so the planner never runs half of two different plans.
type StreamGuard struct {
	Text      string // Contiguous text emitted to the command parser so far
	Attempt   int
	got       string
	pending   map[int]string
	Repeats   int
	Reordered int
	Restarts  int
	Diverged  string
}

func NewStreamGuard() *StreamGuard {
	return &StreamGuard{
		pending: make(map[int]string),
	}
}

// Missing returns the number of out-of-order chunks still waiting on a gap.
func (g *StreamGuard) Missing() int {
	return len(g.pending)
}

// FeedPlain passes through an unpositioned delta (normal SSE stream).
func (g *StreamGuard) FeedPlain(chunk string) string {
	if g.Diverged != "" || chunk == "" {
		return ""
	}
	g.got += chunk
	return g.emit()
}

// FeedDelta validates a positioned/retried delta and returns only new contiguous text.
func (g *StreamGuard) FeedDelta(d StreamDelta) string {
	if g.Diverged != "" {
		return ""
	}
	if d.Attempt < g.Attempt {
		g.Repeats++
		return ""
	}
	if d.Attempt > g.Attempt {
		g.Attempt = d.Attempt
		g.Restarts++
		g.got = ""
		clear(g.pending)
	}
	if d.Offset < 0 {
		return g.stop("negative chunk offset")
	}
	end := d.Offset + len(d.Text)
	have := len(g.got)

	if end <= have {
		if g.got[d.Offset:end] != d.Text {
			return g.stop("duplicate offset arrived with conflicting text")
		}
		g.Repeats++
		return ""
	}

	if d.Offset > have {
		if prev, exists := g.pending[d.Offset]; exists {
			if prev != d.Text {
				return g.stop("conflicting pending chunk at same offset")
			}
			g.Repeats++
			return ""
		}
		if len(g.pending) >= maxPendingChunks {
			return g.stop("too many out-of-order chunks")
		}
		g.pending[d.Offset] = d.Text
		g.Reordered++
		return ""
	}

	// d.Offset <= have < end: verify overlap, append suffix, and drain pending.
	overlap := have - d.Offset
	if overlap > 0 && g.got[d.Offset:have] != d.Text[:overlap] {
		return g.stop("overlapping chunk disagreed with prior text")
	}
	g.got += d.Text[overlap:]

	for {
		next, ok := g.pending[len(g.got)]
		if !ok {
			break
		}
		delete(g.pending, len(g.got))
		g.got += next
	}

	return g.emit()
}

func (g *StreamGuard) emit() string {
	emitted := len(g.Text)
	if len(g.got) <= emitted {
		if !strings.HasPrefix(g.Text, g.got) {
			return g.stop("retried attempt diverged from already-executed commands")
		}
		return ""
	}
	if !strings.HasPrefix(g.got, g.Text) {
		return g.stop(fmt.Sprintf("retried attempt %d disagreed with already-executed prefix", g.Attempt))
	}
	fresh := g.got[emitted:]
	g.Text = g.got
	return fresh
}

func (g *StreamGuard) stop(reason string) string {
	g.Diverged = reason
	return ""
}
