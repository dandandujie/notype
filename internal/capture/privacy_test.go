package capture

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"notype/internal/native"
)

func encodeTestJPEG(img image.Image) string {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestCropJPEGAndPrivateMask(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			img.SetRGBA(x, y, color.RGBA{220, 220, 220, 255})
		}
	}
	b64 := encodeTestJPEG(img)

	cropped, cw, ch, err := CropJPEG(b64, 200, 100, 40, 20, 80, 40)
	if err != nil || cropped == "" || cw != 80 || ch != 40 {
		t.Fatalf("CropJPEG unexpected result: cw=%d ch=%d err=%v", cw, ch, err)
	}

	masked, litOutside, err := MaskOutsideRects(b64, 200, 100, []native.Bounds{{X: 50, Y: 25, W: 60, H: 40}}, 4)
	if err != nil || masked == "" {
		t.Fatalf("MaskOutsideRects failed: err=%v", err)
	}
	if litOutside > MaxLitOutside {
		t.Fatalf("expected litOutside <= %.2f after masking, got %.4f", MaxLitOutside, litOutside)
	}
}
