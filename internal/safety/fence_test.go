package safety

import (
	"errors"
	"testing"
	"time"

	"notype/internal/native"
)

func TestFrameFenceRejectsStaleWindowAndDisplay(t *testing.T) {
	fence := NewFrameFence()
	safari := native.AppInfo{Name: "Safari", BundleID: "com.apple.Safari", PID: 100}
	slack := native.AppInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", PID: 200}

	g1 := fence.Stamp(safari, 1440, 900)
	if g1 != 1 {
		t.Fatalf("expected gen=1, got %d", g1)
	}
	if err := fence.Validate(g1, safari, 1440, 900); err != nil {
		t.Fatalf("expected same window/display to validate, got %v", err)
	}

	// Mid-flight window switch -> must return ErrStaleDisplayInput.
	if err := fence.Validate(g1, slack, 1440, 900); !errors.Is(err, ErrStaleDisplayInput) {
		t.Fatalf("expected ErrStaleDisplayInput on PID switch, got %v", err)
	}

	// Mid-flight monitor switch -> must return ErrStaleDisplayInput.
	if err := fence.Validate(g1, safari, 2560, 1440); !errors.Is(err, ErrStaleDisplayInput) {
		t.Fatalf("expected ErrStaleDisplayInput on display size switch, got %v", err)
	}

	// Stamping new window increments generation and invalidates g1.
	g2 := fence.Stamp(slack, 1440, 900)
	if g2 != 2 {
		t.Fatalf("expected gen=2, got %d", g2)
	}
	if err := fence.Validate(g1, slack, 1440, 900); !errors.Is(err, ErrStaleDisplayInput) {
		t.Fatalf("expected stale generation g1 to be rejected after g2")
	}
}

func TestPreemptionGuardCooldownAndCallback(t *testing.T) {
	called := ""
	guard := NewPreemptionGuard(60*time.Millisecond, func(reason string) {
		called = reason
	})

	if guard.InCooldown() {
		t.Fatalf("expected not in cooldown initially")
	}

	guard.Trigger("physical mouse drag")
	if called != "physical mouse drag" {
		t.Fatalf("expected callback reason 'physical mouse drag', got %q", called)
	}
	if !guard.InCooldown() {
		t.Fatalf("expected guard to be in cooldown right after Trigger")
	}

	time.Sleep(80 * time.Millisecond)
	if guard.InCooldown() {
		t.Fatalf("expected cooldown to expire")
	}
}
