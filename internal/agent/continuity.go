package agent

import (
	"math"

	"notype/internal/native"
)

// TargetContinuityMatches implements TipTour's LocalTargetContinuity.swift check:
// verifies a target control is still in the same place (IoU >= 0.6) before clicking,
// preventing stale clicks if a window shifted during model inference.
func TargetContinuityMatches(cur, prev native.AXElement) bool {
	if cur.Title != prev.Title || cur.Source != prev.Source {
		return false
	}
	return BoundsIoU(cur.Bounds, prev.Bounds) >= 0.6
}

// BoundsIoU computes Intersection-over-Union between two logical screen rects.
func BoundsIoU(a, b native.Bounds) float64 {
	if a.W <= 0 || a.H <= 0 || b.W <= 0 || b.H <= 0 {
		return 0
	}
	x1 := math.Max(a.X, b.X)
	y1 := math.Max(a.Y, b.Y)
	x2 := math.Min(a.X+a.W, b.X+b.W)
	y2 := math.Min(a.Y+a.H, b.Y+b.H)
	if x2 <= x1 || y2 <= y1 {
		return 0
	}
	inter := (x2 - x1) * (y2 - y1)
	union := a.W*a.H + b.W*b.H - inter
	if union <= 0 {
		return 0
	}
	return inter / union
}
