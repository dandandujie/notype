package voice

import (
	"net/url"
	"testing"
)

func TestCommandPauseDetector(t *testing.T) {
	var d CommandPauseDetector
	if d.ShouldSubmit(0.002, 0.1) {
		t.Fatalf("silence alone should not submit")
	}
	if d.ShouldSubmit(0.05, 0.2) || d.ShouldSubmit(0.06, 0.3) || d.ShouldSubmit(0.05, 0.4) {
		t.Fatalf("active speech should not submit yet")
	}
	if d.ShouldSubmit(0.001, 0.7) {
		t.Fatalf("0.3s pause should not submit (< 0.55s)")
	}
	if !d.ShouldSubmit(0.001, 1.0) {
		t.Fatalf("0.6s pause after >=3 speech samples must auto-submit")
	}
}

func TestLocalWhisperRejectsNonLoopback(t *testing.T) {
	remoteURL := (&url.URL{Scheme: "http", Host: "10.0.0.5:8178", Path: "/v1/audio/transcriptions"}).String()
	if _, err := NewLocalWhisperClient(remoteURL, "zh"); err == nil {
		t.Fatalf("expected non-loopback host to be rejected")
	}
	c, err := NewLocalWhisperClient("", "zh")
	if err != nil || c == nil {
		t.Fatalf("expected default loopback URL to succeed, err=%v", err)
	}
}
