package brain

import "testing"

func TestStreamGuardDedupeReorderAndDiverge(t *testing.T) {
	g := NewStreamGuard()

	// Out-of-order chunk arrives first, then gap fills.
	if got := g.FeedDelta(StreamDelta{Attempt: 0, Offset: 11, Text: "done \"ok\"\n"}); got != "" {
		t.Fatalf("expected buffered empty string, got %q", got)
	}
	if g.Missing() != 1 {
		t.Fatalf("expected 1 missing chunk, got %d", g.Missing())
	}
	if got := g.FeedDelta(StreamDelta{Attempt: 0, Offset: 0, Text: "click 10 20"}); got != "click 10 20done \"ok\"\n" {
		t.Fatalf("unexpected reassembled text: %q", got)
	}

	// Duplicate chunk is ignored.
	if got := g.FeedDelta(StreamDelta{Attempt: 0, Offset: 0, Text: "click 10 20"}); got != "" || g.Repeats != 1 {
		t.Fatalf("expected duplicate dropped, got=%q repeats=%d", got, g.Repeats)
	}

	// Retried attempt that diverges from already-executed prefix trips circuit breaker.
	g.FeedDelta(StreamDelta{Attempt: 1, Offset: 0, Text: "click 99 99"})
	if g.Diverged == "" {
		t.Fatalf("expected diverged stream to stop")
	}
}
