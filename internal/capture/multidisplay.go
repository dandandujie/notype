package capture

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"strings"

	"notype/internal/native"
)

// ComposedDisplay holds the Skydive MultiDisplayComposition output:
// active/primary monitor in full resolution on top (preserving exact 1:1 coordinates),
// plus secondary monitors stitched as a compact thumbnail strip along the bottom.
type ComposedDisplay struct {
	Frame         native.ScreenFrame
	DisplayCount  int
	MultiDisplay  bool
	LayoutSummary string
	ActiveBoundsW int
	ActiveBoundsH int
	StripOffsetY  int
}

// ComposeDisplays builds a Skydive-style multi-display composite JPEG using pure Go stdlib.
// When only 1 display is present, it returns the primary frame directly with zero re-encoding overhead.
func ComposeDisplays(displays []native.DisplayFrame, stripHeight int) (ComposedDisplay, error) {
	if len(displays) == 0 {
		return ComposedDisplay{}, fmt.Errorf("no displays captured")
	}

	primaryIdx := 0
	for i, d := range displays {
		if d.Primary {
			primaryIdx = i
			break
		}
	}
	primary := displays[primaryIdx]

	var secondaries []native.DisplayFrame
	for i, d := range displays {
		if i == primaryIdx || d.Frame.JPEGBASE64 == "" {
			continue
		}
		secondaries = append(secondaries, d)
	}

	if len(secondaries) == 0 || primary.Frame.JPEGBASE64 == "" {
		return ComposedDisplay{
			Frame:         primary.Frame,
			DisplayCount:  len(displays),
			MultiDisplay:  false,
			ActiveBoundsW: primary.Frame.Width,
			ActiveBoundsH: primary.Frame.Height,
			LayoutSummary: fmt.Sprintf("Single Display: %s (%dx%d)", firstNonEmpty(primary.Name, "Primary"), primary.Frame.Width, primary.Frame.Height),
		}, nil
	}

	if stripHeight <= 0 {
		stripHeight = 140
	}

	priImg, err := decodeJPEGBase64(primary.Frame.JPEGBASE64)
	if err != nil {
		return ComposedDisplay{}, fmt.Errorf("decode primary display: %w", err)
	}
	priBounds := priImg.Bounds()
	priW := priBounds.Dx()
	priH := priBounds.Dy()

	const (
		dividerH = 6
		pad      = 8
		gap      = 8
		borderPx = 2
	)
	totalH := priH + dividerH + pad + stripHeight + pad
	canvas := image.NewRGBA(image.Rect(0, 0, priW, totalH))

	// Fill dark slate backdrop for divider & thumbnail strip.
	bg := color.RGBA{R: 13, G: 16, B: 22, A: 255}
	for y := priH; y < totalH; y++ {
		for x := 0; x < priW; x++ {
			canvas.SetRGBA(x, y, bg)
		}
	}
	// Draw subtle cyan separator line between active display and secondary thumbnail strip.
	accent := color.RGBA{R: 56, G: 189, B: 248, A: 255}
	for x := 0; x < priW; x++ {
		canvas.SetRGBA(x, priH+2, accent)
		canvas.SetRGBA(x, priH+3, accent)
	}

	// Copy primary display at (0, 0) untouched so active coordinates map 1:1.
	draw.Draw(canvas, image.Rect(0, 0, priW, priH), priImg, priBounds.Min, draw.Src)

	// Stitch secondary display thumbnails along the bottom strip.
	stripY := priH + dividerH + pad
	curX := pad
	maxSlotW := (priW - pad*2 - gap*(len(secondaries)-1)) / len(secondaries)
	if maxSlotW < 80 {
		maxSlotW = 80
	}

	var descParts []string
	descParts = append(descParts, fmt.Sprintf("#1 %s (%dx%d @ %d,%d, active top full-res — use these coordinates)",
		firstNonEmpty(primary.Name, "Primary"), primary.Frame.Width, primary.Frame.Height, primary.OriginX, primary.OriginY))

	for idx, sec := range secondaries {
		secImg, err := decodeJPEGBase64(sec.Frame.JPEGBASE64)
		if err != nil {
			continue
		}
		sb := secImg.Bounds()
		if sb.Dx() <= 0 || sb.Dy() <= 0 {
			continue
		}
		scaleH := float64(stripHeight-borderPx*2) / float64(sb.Dy())
		scaleW := float64(maxSlotW-borderPx*2) / float64(sb.Dx())
		scale := scaleH
		if scaleW < scale {
			scale = scaleW
		}
		tw := int(float64(sb.Dx()) * scale)
		th := int(float64(sb.Dy()) * scale)
		if tw < 16 || th < 16 || curX+tw+borderPx*2 > priW {
			break
		}

		// Draw 2px cyan border around thumbnail.
		drawRectBorder(canvas, image.Rect(curX, stripY, curX+tw+borderPx*2, stripY+th+borderPx*2), borderPx, accent)
		dstRect := image.Rect(curX+borderPx, stripY+borderPx, curX+borderPx+tw, stripY+borderPx+th)
		scaleDown(canvas, dstRect, secImg, sb)
		curX += tw + borderPx*2 + gap

		descParts = append(descParts, fmt.Sprintf("#%d %s (%dx%d @ %d,%d, bottom thumbnail strip)",
			idx+2, firstNonEmpty(sec.Name, "Secondary"), sec.Frame.Width, sec.Frame.Height, sec.OriginX, sec.OriginY))
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: 75}); err != nil {
		return ComposedDisplay{}, fmt.Errorf("encode composite jpeg: %w", err)
	}
	sum := sha256.Sum256(buf.Bytes())

	outFrame := primary.Frame
	outFrame.ImageWidth = priW
	outFrame.ImageHeight = totalH
	outFrame.Hash = hex.EncodeToString(sum[:])
	outFrame.JPEGBASE64 = base64.StdEncoding.EncodeToString(buf.Bytes())

	return ComposedDisplay{
		Frame:         outFrame,
		DisplayCount:  len(displays),
		MultiDisplay:  true,
		LayoutSummary: "Multi-Display Composite: " + strings.Join(descParts, " | "),
		ActiveBoundsW: primary.Frame.Width,
		ActiveBoundsH: primary.Frame.Height,
		StripOffsetY:  priH + dividerH,
	}, nil
}

func decodeJPEGBase64(b64 string) (image.Image, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	return jpeg.Decode(bytes.NewReader(raw))
}

func scaleDown(dst *image.RGBA, dr image.Rectangle, src image.Image, sr image.Rectangle) {
	dw, dh := dr.Dx(), dr.Dy()
	sw, sh := sr.Dx(), sr.Dy()
	if dw <= 0 || dh <= 0 || sw <= 0 || sh <= 0 {
		return
	}
	for y := 0; y < dh; y++ {
		srcY := sr.Min.Y + (y*sh)/dh
		for x := 0; x < dw; x++ {
			srcX := sr.Min.X + (x*sw)/dw
			r, g, b, a := src.At(srcX, srcY).RGBA()
			dst.SetRGBA(dr.Min.X+x, dr.Min.Y+y, color.RGBA{
				R: uint8(r >> 8),
				G: uint8(g >> 8),
				B: uint8(b >> 8),
				A: uint8(a >> 8),
			})
		}
	}
}

func drawRectBorder(img *image.RGBA, r image.Rectangle, thickness int, c color.RGBA) {
	for t := 0; t < thickness; t++ {
		for x := r.Min.X + t; x < r.Max.X-t; x++ {
			img.SetRGBA(x, r.Min.Y+t, c)
			img.SetRGBA(x, r.Max.Y-1-t, c)
		}
		for y := r.Min.Y + t; y < r.Max.Y-t; y++ {
			img.SetRGBA(r.Min.X+t, y, c)
			img.SetRGBA(r.Max.X-1-t, y, c)
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
