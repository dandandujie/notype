package safety

import (
	"sync"
	"time"
)

// KillSwitch implements Freefall's double-Esc within 1.0s emergency stop
// plus human mouse-move takeover detection.
type KillSwitch struct {
	mu          sync.Mutex
	window      time.Duration
	lastEsc     time.Time
	hasLastEsc  bool
	stopped     bool
	reason      string
	onTrigger   func(reason string)
}

func NewKillSwitch(window time.Duration, onTrigger func(reason string)) *KillSwitch {
	if window <= 0 {
		window = time.Second
	}
	return &KillSwitch{
		window:    window,
		onTrigger: onTrigger,
	}
}

// OnEscape feeds an Esc key-down timestamp; returns true if double-Esc triggered stop.
func (k *KillSwitch) OnEscape(now time.Time) bool {
	k.mu.Lock()
	if k.hasLastEsc {
		dt := now.Sub(k.lastEsc)
		if dt >= 0 && dt <= k.window {
			k.hasLastEsc = false
			k.stopped = true
			k.reason = "Esc pressed twice"
			cb := k.onTrigger
			k.mu.Unlock()
			if cb != nil {
				cb("Esc pressed twice")
			}
			return true
		}
	}
	k.lastEsc = now
	k.hasLastEsc = true
	k.mu.Unlock()
	return false
}

// Trigger stops execution immediately with reason (e.g. "Human moved mouse").
func (k *KillSwitch) Trigger(reason string) {
	k.mu.Lock()
	if k.stopped {
		k.mu.Unlock()
		return
	}
	k.stopped = true
	k.reason = reason
	cb := k.onTrigger
	k.mu.Unlock()
	if cb != nil {
		cb(reason)
	}
}

func (k *KillSwitch) Reset() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.stopped = false
	k.reason = ""
	k.hasLastEsc = false
}

func (k *KillSwitch) Stopped() (bool, string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stopped, k.reason
}
