package voice

import (
	"context"
	"sync"
	"time"
)

// EarlyStats tracks speculative early-transcription hits and discards (ported from freefall/audio/early.py).
type EarlyStats struct {
	Started   int   `json:"started"`
	Used      int   `json:"used"`
	Discarded int   `json:"discarded"`
	WaitMs    int64 `json:"waitMs"`
}

// TranscribeFunc transcribes a snapshot of WAV bytes into text.
type TranscribeFunc func(ctx context.Context, wav []byte) (string, error)

// EarlyTranscriber starts local Whisper transcription during the pause at the end
// of a user's request, before push-to-talk release or VAD hangover finishes.
// If the user speaks again before release, the speculative result is discarded cleanly.
type EarlyTranscriber struct {
	mu           sync.Mutex
	transcribe   TranscribeFunc
	pauseWindow  time.Duration
	speechThresh float64
	resumeThresh float64

	hasSpeech   bool
	lastSpeech  time.Time
	earlyCancel context.CancelFunc
	earlyDone   chan struct{}
	earlyText   string
	earlyErr    error
	earlyActive bool

	Stats EarlyStats
}

func NewEarlyTranscriber(fn TranscribeFunc) *EarlyTranscriber {
	return &EarlyTranscriber{
		transcribe:   fn,
		pauseWindow:  320 * time.Millisecond,
		speechThresh: 0.012,
		resumeThresh: 0.008, // Stricter than speechThresh so quiet last words aren't dropped
	}
}

// Feed observes an incoming audio frame's RMS level and full WAV snapshot.
func (e *EarlyTranscriber) Feed(rms float64, now time.Time, wavSnapshot func() []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.earlyActive {
		if rms >= e.resumeThresh {
			// Speaker resumed talking: cancel and discard the speculative run.
			if e.earlyCancel != nil {
				e.earlyCancel()
			}
			e.earlyActive = false
			e.earlyText = ""
			e.earlyErr = nil
			e.Stats.Discarded++
			e.lastSpeech = now
		}
		return
	}

	if rms >= e.speechThresh {
		e.hasSpeech = true
		e.lastSpeech = now
		return
	}

	if e.hasSpeech && now.Sub(e.lastSpeech) >= e.pauseWindow && e.transcribe != nil {
		wav := wavSnapshot()
		if len(wav) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		done := make(chan struct{})
		e.earlyCancel = cancel
		e.earlyDone = done
		e.earlyActive = true
		e.Stats.Started++

		go func() {
			defer close(done)
			txt, err := e.transcribe(ctx, wav)
			e.mu.Lock()
			if e.earlyDone == done && e.earlyActive {
				e.earlyText = txt
				e.earlyErr = err
			}
			e.mu.Unlock()
		}()
	}
}

// Finish returns the speculative transcript immediately if it wasn't invalidated,
// otherwise transcribes fullWAV from scratch.
func (e *EarlyTranscriber) Finish(ctx context.Context, fullWAV []byte) (string, error) {
	e.mu.Lock()
	active := e.earlyActive
	done := e.earlyDone
	e.mu.Unlock()

	if active && done != nil {
		start := time.Now()
		select {
		case <-done:
			e.mu.Lock()
			stillActive := e.earlyActive
			txt, err := e.earlyText, e.earlyErr
			e.earlyActive = false
			if stillActive && err == nil && txt != "" {
				e.Stats.Used++
				e.Stats.WaitMs = time.Since(start).Milliseconds()
				e.mu.Unlock()
				return txt, nil
			}
			e.mu.Unlock()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	if e.transcribe == nil {
		return "", nil
	}
	return e.transcribe(ctx, fullWAV)
}
