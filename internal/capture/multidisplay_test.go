package capture

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"

	"notype/internal/native"
)

func makeTestJPEG(w, h int, c color.RGBA) string {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80})
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestComposeDisplaysSingleAndMulti(t *testing.T) {
	priB64 := makeTestJPEG(640, 400, color.RGBA{R: 20, G: 80, B: 200, A: 255})
	secB64 := makeTestJPEG(320, 180, color.RGBA{R: 200, G: 90, B: 30, A: 255})

	pri := native.DisplayFrame{
		DisplayID: "1",
		Name:      "Built-in Retina",
		Primary:   true,
		OriginX:   0,
		OriginY:   0,
		Frame: native.ScreenFrame{
			Width:       1440,
			Height:      900,
			ImageWidth:  640,
			ImageHeight: 400,
			JPEGBASE64:  priB64,
		},
	}

	// 1. Single display fast-path: zero re-encoding.
	single, err := ComposeDisplays([]native.DisplayFrame{pri}, 120)
	if err != nil {
		t.Fatalf("ComposeDisplays single: %v", err)
	}
	if single.MultiDisplay || single.Frame.JPEGBASE64 != priB64 {
		t.Fatalf("expected single display fast path without re-encoding")
	}

	// 2. Multi-display composition: primary full-res top + secondary thumbnail strip bottom.
	sec := native.DisplayFrame{
		DisplayID: "2",
		Name:      "External 4K",
		Primary:   false,
		OriginX:   1440,
		OriginY:   0,
		Frame: native.ScreenFrame{
			Width:       1920,
			Height:      1080,
			ImageWidth:  320,
			ImageHeight: 180,
			JPEGBASE64:  secB64,
		},
	}
	multi, err := ComposeDisplays([]native.DisplayFrame{pri, sec}, 120)
	if err != nil {
		t.Fatalf("ComposeDisplays multi: %v", err)
	}
	if !multi.MultiDisplay || multi.DisplayCount != 2 {
		t.Fatalf("expected MultiDisplay=true count=2, got %+v", multi)
	}
	if multi.Frame.Width != 1440 || multi.Frame.Height != 900 {
		t.Fatalf("active logical bounds must stay 1440x900, got %dx%d", multi.Frame.Width, multi.Frame.Height)
	}
	if multi.Frame.ImageWidth != 640 || multi.Frame.ImageHeight <= 400 {
		t.Fatalf("expected composite height > 400, got %dx%d", multi.Frame.ImageWidth, multi.Frame.ImageHeight)
	}
	if !strings.Contains(multi.LayoutSummary, "Built-in Retina") || !strings.Contains(multi.LayoutSummary, "External 4K") {
		t.Fatalf("unexpected layout summary: %s", multi.LayoutSummary)
	}
}
