package capture

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"math"

	"notype/internal/native"
)

const (
	// LitThreshold matches freefall/privacy.py: gray level above which a pixel counts as content.
	LitThreshold = 24
	// MaxLitOutside matches freefall/privacy.py: max share of lit pixels allowed outside masked rects (2%).
	MaxLitOutside = 0.02
)

// CropJPEG crops a logical screen rectangle (x, y, w, h) out of a base64 JPEG frame
// for Skydive/Freefall's `inspect X Y W H` zoom-in turn.
func CropJPEG(jpegBase64 string, logicalW, logicalH int, x, y, w, h float64) (string, int, int, error) {
	if jpegBase64 == "" {
		return "", 0, 0, fmt.Errorf("empty frame for inspect crop")
	}
	raw, err := base64.StdEncoding.DecodeString(jpegBase64)
	if err != nil {
		return "", 0, 0, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, err
	}
	b := img.Bounds()
	imgW, imgH := b.Dx(), b.Dy()
	if logicalW <= 0 {
		logicalW = imgW
	}
	if logicalH <= 0 {
		logicalH = imgH
	}

	scaleX := float64(imgW) / float64(logicalW)
	scaleY := float64(imgH) / float64(logicalH)

	x0 := clampInt(int(math.Floor(x*scaleX)), 0, imgW-1)
	y0 := clampInt(int(math.Floor(y*scaleY)), 0, imgH-1)
	x1 := clampInt(int(math.Ceil((x+w)*scaleX)), x0+1, imgW)
	y1 := clampInt(int(math.Ceil((y+h)*scaleY)), y0+1, imgH)

	cw, ch := x1-x0, y1-y0
	cropped := image.NewRGBA(image.Rect(0, 0, cw, ch))
	for py := 0; py < ch; py++ {
		for px := 0; px < cw; px++ {
			cropped.Set(px, py, img.At(b.Min.X+x0+px, b.Min.Y+y0+py))
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, cropped, &jpeg.Options{Quality: 85}); err != nil {
		return "", 0, 0, err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), cw, ch, nil
}

// MaskOutsideRects ports freefall/privacy.py: blacks out all pixels outside the
// union of `allowed` logical rectangles (grown by `pad` px) and returns the masked
// base64 JPEG plus the measured `litOutside` fraction (0..1).
func MaskOutsideRects(jpegBase64 string, logicalW, logicalH int, allowed []native.Bounds, pad float64) (string, float64, error) {
	if jpegBase64 == "" || len(allowed) == 0 {
		return jpegBase64, 0, nil
	}
	raw, err := base64.StdEncoding.DecodeString(jpegBase64)
	if err != nil {
		return "", 1, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 1, err
	}
	b := img.Bounds()
	imgW, imgH := b.Dx(), b.Dy()
	if logicalW <= 0 {
		logicalW = imgW
	}
	if logicalH <= 0 {
		logicalH = imgH
	}
	scaleX := float64(imgW) / float64(logicalW)
	scaleY := float64(imgH) / float64(logicalH)

	rects := make([]pxRect, 0, len(allowed))
	for _, r := range allowed {
		if r.W <= 0 || r.H <= 0 {
			continue
		}
		rects = append(rects, pxRect{
			x0: clampInt(int(math.Floor((r.X-pad)*scaleX)), 0, imgW),
			y0: clampInt(int(math.Floor((r.Y-pad)*scaleY)), 0, imgH),
			x1: clampInt(int(math.Ceil((r.X+r.W+pad)*scaleX)), 0, imgW),
			y1: clampInt(int(math.Ceil((r.Y+r.H+pad)*scaleY)), 0, imgH),
		})
	}
	if len(rects) == 0 {
		return jpegBase64, 0, nil
	}

	out := image.NewRGBA(image.Rect(0, 0, imgW, imgH))
	black := color.RGBA{0, 0, 0, 255}
	for py := 0; py < imgH; py++ {
		for px := 0; px < imgW; px++ {
			inside := false
			for _, rc := range rects {
				if px >= rc.x0 && px < rc.x1 && py >= rc.y0 && py < rc.y1 {
					inside = true
					break
				}
			}
			if inside {
				out.Set(px, py, img.At(b.Min.X+px, b.Min.Y+py))
			} else {
				out.SetRGBA(px, py, black)
			}
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 72}); err != nil {
		return "", 1, err
	}
	encoded := buf.Bytes()
	lit := measureLitOutside(encoded, rects)
	return base64.StdEncoding.EncodeToString(encoded), lit, nil
}

type pxRect struct{ x0, y0, x1, y1 int }

func measureLitOutside(jpegBytes []byte, rects []pxRect) float64 {
	img, _, err := image.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		return 1
	}
	b := img.Bounds()
	imgW, imgH := b.Dx(), b.Dy()
	var outsideTotal, outsideLit int
	for py := 0; py < imgH; py++ {
		for px := 0; px < imgW; px++ {
			inside := false
			for _, rc := range rects {
				if px >= rc.x0 && px < rc.x1 && py >= rc.y0 && py < rc.y1 {
					inside = true
					break
				}
			}
			if inside {
				continue
			}
			outsideTotal++
			r, g, bl, _ := img.At(b.Min.X+px, b.Min.Y+py).RGBA()
			luma := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			if luma > LitThreshold {
				outsideLit++
			}
		}
	}
	if outsideTotal == 0 {
		return 0
	}
	return float64(outsideLit) / float64(outsideTotal)
}

// BoundingBoxOfElements computes a single padded union box around detected app controls.
func BoundingBoxOfElements(els []native.AXElement, marginX, marginY float64) (native.Bounds, bool) {
	if len(els) == 0 {
		return native.Bounds{}, false
	}
	minX, minY := math.MaxFloat64, math.MaxFloat64
	maxX, maxY := -math.MaxFloat64, -math.MaxFloat64
	found := false
	for _, el := range els {
		if el.Bounds.W <= 0 || el.Bounds.H <= 0 {
			continue
		}
		found = true
		if el.Bounds.X < minX {
			minX = el.Bounds.X
		}
		if el.Bounds.Y < minY {
			minY = el.Bounds.Y
		}
		if el.Bounds.X+el.Bounds.W > maxX {
			maxX = el.Bounds.X + el.Bounds.W
		}
		if el.Bounds.Y+el.Bounds.H > maxY {
			maxY = el.Bounds.Y + el.Bounds.H
		}
	}
	if !found {
		return native.Bounds{}, false
	}
	x0 := math.Max(0, minX-marginX)
	y0 := math.Max(0, minY-marginY)
	return native.Bounds{
		X: x0,
		Y: y0,
		W: (maxX + marginX) - x0,
		H: (maxY + marginY) - y0,
	}, true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
