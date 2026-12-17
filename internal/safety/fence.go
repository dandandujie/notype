package safety

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"notype/internal/native"
)

// ErrStaleDisplayInput is returned when a model-planned action targets a window or display
// generation that has already been superseded by a focus/display switch (Skydive DisplayFrameFence).
var ErrStaleDisplayInput = errors.New("stale display input: active window or display changed")

// FrameFence tracks a monotonic generation counter for the active foreground window and display
// geometry, rejecting stale coordinate/element actions after a window or monitor switch.
type FrameFence struct {
	mu       sync.RWMutex
	gen      uint64
	bundleID string
	pid      int
	width    int
	height   int
}

func NewFrameFence() *FrameFence {
	return &FrameFence{}
}

// Stamp records the current observation's window and screen dimensions, incrementing the
// generation whenever the foreground process or display geometry changes.
func (f *FrameFence) Stamp(app native.AppInfo, screenW, screenH int) uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.gen == 0 || f.pid != app.PID || f.bundleID != app.BundleID ||
		(screenW > 0 && f.width > 0 && (f.width != screenW || f.height != screenH)) {
		f.gen++
		f.bundleID = app.BundleID
		f.pid = app.PID
		if screenW > 0 {
			f.width = screenW
		}
		if screenH > 0 {
			f.height = screenH
		}
	}
	return f.gen
}

// Generation returns the current frame generation.
func (f *FrameFence) Generation() uint64 {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.gen
}

// Validate verifies that the live foreground window still matches expectedGen before injecting input.
func (f *FrameFence) Validate(expectedGen uint64, liveApp native.AppInfo, liveW, liveH int) error {
	f.mu.RLock()
	defer f.mu.RUnlock()

	if expectedGen == 0 {
		return nil
	}
	if f.gen != expectedGen {
		return fmt.Errorf("%w (expected gen=%d, current gen=%d)", ErrStaleDisplayInput, expectedGen, f.gen)
	}
	if f.pid > 0 && liveApp.PID > 0 && liveApp.PID != f.pid {
		return fmt.Errorf("%w (expected %s pid=%d, now %s pid=%d)", ErrStaleDisplayInput, f.bundleID, f.pid, liveApp.BundleID, liveApp.PID)
	}
	if f.width > 0 && liveW > 0 && (liveW != f.width || liveH != f.height) {
		return fmt.Errorf("%w (display %dx%d -> %dx%d)", ErrStaleDisplayInput, f.width, f.height, liveW, liveH)
	}
	return nil
}

// PreemptionGuard implements Skydive's Shared Control physical input preemption:
// when the user touches the physical mouse or keyboard mid-run, it triggers an immediate
// abort + modifier release + short settle cooldown so queued model actions are discarded.
type PreemptionGuard struct {
	mu            sync.Mutex
	cooldown      time.Duration
	cooldownUntil time.Time
	lastReason    string
	onPreempt     func(reason string)
}

func NewPreemptionGuard(cooldown time.Duration, onPreempt func(reason string)) *PreemptionGuard {
	if cooldown <= 0 {
		cooldown = 450 * time.Millisecond
	}
	return &PreemptionGuard{
		cooldown:  cooldown,
		onPreempt: onPreempt,
	}
}

// Trigger marks a physical user takeover, enters the settle cooldown, and invokes onPreempt.
func (g *PreemptionGuard) Trigger(reason string) {
	if reason == "" {
		reason = "检测到物理键鼠介入"
	}
	g.mu.Lock()
	g.cooldownUntil = time.Now().Add(g.cooldown)
	g.lastReason = reason
	cb := g.onPreempt
	g.mu.Unlock()

	if cb != nil {
		cb(reason)
	}
}

// InCooldown reports whether the guard is currently inside the post-takeover settle window.
func (g *PreemptionGuard) InCooldown() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return time.Now().Before(g.cooldownUntil)
}

// LastReason returns the most recent preemption reason.
func (g *PreemptionGuard) LastReason() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastReason
}
