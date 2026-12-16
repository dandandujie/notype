package voice

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestEarlyTranscriberHitAndDiscard(t *testing.T) {
	var calls atomic.Int32
	et := NewEarlyTranscriber(func(ctx context.Context, wav []byte) (string, error) {
		calls.Add(1)
		return "open safari", nil
	})

	t0 := time.Now()
	wav := []byte("fakewav")
	et.Feed(0.05, t0, func() []byte { return wav })
	et.Feed(0.001, t0.Add(400*time.Millisecond), func() []byte { return wav })

	txt, err := et.Finish(context.Background(), wav)
	if err != nil || txt != "open safari" {
		t.Fatalf("expected early hit 'open safari', got %q err=%v", txt, err)
	}
	if et.Stats.Used != 1 || calls.Load() != 1 {
		t.Fatalf("expected 1 early hit and 1 transcribe call, used=%d calls=%d", et.Stats.Used, calls.Load())
	}

	// Now verify resume-speaking discards speculative run.
	et2 := NewEarlyTranscriber(func(ctx context.Context, wav []byte) (string, error) {
		return "full transcript", nil
	})
	et2.Feed(0.05, t0, func() []byte { return wav })
	et2.Feed(0.001, t0.Add(400*time.Millisecond), func() []byte { return wav })
	et2.Feed(0.02, t0.Add(500*time.Millisecond), func() []byte { return wav })
	if et2.Stats.Discarded != 1 {
		t.Fatalf("expected resumed speech to discard early run, discarded=%d", et2.Stats.Discarded)
	}
}
