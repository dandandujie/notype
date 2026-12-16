package capture

import (
	"context"
	"image"
	"image/color"
	"testing"
	"time"

	"notype/internal/native"
)

func solidImage(c color.RGBA) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestChangeGateAndFrameRing(t *testing.T) {
	gate := NewChangeGate(1.5, 2*time.Second)
	t0 := time.Now()
	dark := solidImage(color.RGBA{10, 10, 10, 255})
	bright := solidImage(color.RGBA{220, 220, 220, 255})

	keep, changed, _ := gate.Check(dark, t0)
	if !keep || !changed {
		t.Fatalf("first frame must be kept and marked changed")
	}
	keep, changed, _ = gate.Check(dark, t0.Add(200*time.Millisecond))
	if keep || changed {
		t.Fatalf("identical frame within heartbeat should be dropped")
	}
	keep, changed, _ = gate.Check(dark, t0.Add(2500*time.Millisecond))
	if !keep || changed {
		t.Fatalf("identical frame past heartbeat should be kept as unchanged heartbeat")
	}
	keep, changed, score := gate.Check(bright, t0.Add(2600*time.Millisecond))
	if !keep || !changed || score < 100 {
		t.Fatalf("bright frame should trigger change, score=%.2f", score)
	}

	ring := NewFrameRing(4)
	_, seq0, _ := ring.Latest()
	go func() {
		time.Sleep(20 * time.Millisecond)
		ring.Push(native.ScreenFrame{Hash: "abc", Changed: true})
	}()
	f, ok := ring.WaitForChange(context.Background(), seq0, 500*time.Millisecond)
	if !ok || f.Hash != "abc" {
		t.Fatalf("WaitForChange failed to wake on changed frame: ok=%v hash=%q", ok, f.Hash)
	}
}
