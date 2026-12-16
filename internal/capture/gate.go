package capture

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"sync"
	"time"

	"notype/internal/native"
)

const (
	thumbW = 96
	thumbH = 60
)

// ChangeGate ports freefall/capture/gate.py: keeps a frame only when the 96x60
// grayscale thumbnail mean absolute difference >= Threshold (default 1.5/255)
// or when Heartbeat has elapsed so the model never works from a stale screen.
type ChangeGate struct {
	mu        sync.Mutex
	Threshold float64
	Heartbeat time.Duration
	lastThumb []uint8
	lastKept  time.Time
	hasKept   bool
}

func NewChangeGate(threshold float64, heartbeat time.Duration) *ChangeGate {
	if threshold <= 0 {
		threshold = 1.5
	}
	if heartbeat <= 0 {
		heartbeat = 2 * time.Second
	}
	return &ChangeGate{
		Threshold: threshold,
		Heartbeat: heartbeat,
	}
}

// Check evaluates decoded image pixels against the previous kept thumbnail.
// Returns (keep, changed, diffScore).
func (g *ChangeGate) Check(img image.Image, now time.Time) (bool, bool, float64) {
	th := grayThumb(img)
	g.mu.Lock()
	defer g.mu.Unlock()

	score := diffThumb(g.lastThumb, th)
	changed := score >= g.Threshold
	heartbeat := !g.hasKept || now.Sub(g.lastKept) >= g.Heartbeat
	keep := changed || heartbeat
	if keep {
		g.lastThumb = th
		g.lastKept = now
		g.hasKept = true
	}
	return keep, changed, score
}

// CheckJPEG decodes JPEG/PNG bytes and runs ChangeGate.Check.
func (g *ChangeGate) CheckJPEG(raw []byte, now time.Time) (bool, bool, float64, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return true, true, 255.0, err
	}
	keep, changed, score := g.Check(img, now)
	return keep, changed, score, nil
}

func grayThumb(img image.Image) []uint8 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]uint8, thumbW*thumbH)
	if w <= 0 || h <= 0 {
		return out
	}
	for y := 0; y < thumbH; y++ {
		sy := b.Min.Y + y*h/thumbH
		row := y * thumbW
		for x := 0; x < thumbW; x++ {
			sx := b.Min.X + x*w/thumbW
			r, g, bl, _ := img.At(sx, sy).RGBA()
			// ITU-R BT.601 luma in 0..255
			luma := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			out[row+x] = uint8(luma)
		}
	}
	return out
}

func diffThumb(a, b []uint8) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 255.0
	}
	var sum float64
	for i := range a {
		sum += math.Abs(float64(a[i]) - float64(b[i]))
	}
	return sum / float64(len(a))
}

// FrameRing ports freefall/capture/ring.py: thread-safe ring buffer of recent
// frames with monotonic change counter and WaitForChange notification so the
// planner reacts to real screen updates instead of blind fixed sleeps.
type FrameRing struct {
	mu      sync.Mutex
	maxSize int
	frames  []native.ScreenFrame
	changes uint64
	notify  chan struct{}
}

func NewFrameRing(size int) *FrameRing {
	if size <= 0 {
		size = 8
	}
	return &FrameRing{
		maxSize: size,
		frames:  make([]native.ScreenFrame, 0, size),
		notify:  make(chan struct{}),
	}
}

func (r *FrameRing) Push(f native.ScreenFrame) uint64 {
	r.mu.Lock()
	if len(r.frames) >= r.maxSize {
		copy(r.frames, r.frames[1:])
		r.frames[len(r.frames)-1] = f
	} else {
		r.frames = append(r.frames, f)
	}
	if f.Changed {
		r.changes++
	}
	ch := r.changes
	close(r.notify)
	r.notify = make(chan struct{})
	r.mu.Unlock()
	return ch
}

func (r *FrameRing) Latest() (native.ScreenFrame, uint64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.frames) == 0 {
		return native.ScreenFrame{}, r.changes, false
	}
	return r.frames[len(r.frames)-1], r.changes, true
}

// WaitForChange blocks until a changed frame arrives after `sinceChanges`, or timeout/ctx expires.
func (r *FrameRing) WaitForChange(ctx context.Context, sinceChanges uint64, timeout time.Duration) (native.ScreenFrame, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		r.mu.Lock()
		if r.changes > sinceChanges && len(r.frames) > 0 {
			f := r.frames[len(r.frames)-1]
			r.mu.Unlock()
			return f, true
		}
		waitCh := r.notify
		r.mu.Unlock()

		select {
		case <-waitCh:
		case <-timer.C:
			f, _, ok := r.Latest()
			return f, ok
		case <-ctx.Done():
			return native.ScreenFrame{}, false
		}
	}
}
