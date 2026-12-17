package capture

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"notype/internal/native"
)

// redundantContainerRoles are layout wrappers dropped when they carry no text/value,
// matching Skydive ComputerUseCore's tree compaction pass.
var redundantContainerRoles = map[string]bool{
	"AXGroup":      true,
	"AXScrollArea": true,
	"AXSplitGroup": true,
	"AXLayoutArea": true,
	"AXWindow":     true,
	"Pane":         true,
	"Window":       true,
	"Group":        true,
}

// CompactAXElements prunes invisible/off-screen nodes, flattens empty layout containers,
// converts URL links to concise Markdown, and deduplicates overlapping AX + OCR hits
// (preserving AX over OCR for cursor-free Background actuation).
func CompactAXElements(elements []native.AXElement, screenW, screenH int) []native.AXElement {
	out := make([]native.AXElement, 0, len(elements))
	for _, el := range elements {
		if el.Bounds.W < 2 || el.Bounds.H < 2 {
			continue
		}
		if screenW > 0 && screenH > 0 {
			if el.Bounds.X+el.Bounds.W <= 0 || el.Bounds.Y+el.Bounds.H <= 0 ||
				el.Bounds.X >= float64(screenW) || el.Bounds.Y >= float64(screenH) {
				continue
			}
		}

		el.Title = strings.TrimSpace(el.Title)
		el.Label = strings.TrimSpace(el.Label)
		el.Value = strings.TrimSpace(el.Value)

		// Prune empty layout containers with no semantic label.
		if redundantContainerRoles[el.Role] && el.Title == "" && el.Label == "" && el.Value == "" {
			continue
		}

		// Compact AXLink with URL value into short Markdown.
		if el.Role == "AXLink" && (strings.HasPrefix(el.Value, "http://") || strings.HasPrefix(el.Value, "https://")) {
			text := el.Title
			if text == "" {
				text = el.Label
			}
			if text != "" {
				el.Title = fmt.Sprintf("[%s](%s)", text, el.Value)
				el.Value = ""
			}
		}

		// Deduplicate overlapping identical-label controls (keep AX before OCR).
		dup := false
		normLabel := normalizeLabel(el)
		if normLabel != "" {
			for i := range out {
				if normalizeLabel(out[i]) == normLabel && boundsIoU(out[i].Bounds, el.Bounds) >= 0.45 {
					if out[i].Source == "ocr" && el.Source != "ocr" {
						out[i] = el
					}
					dup = true
					break
				}
			}
		}
		if !dup {
			out = append(out, el)
		}
	}
	return out
}

func normalizeLabel(el native.AXElement) string {
	s := el.Title
	if s == "" {
		s = el.Label
	}
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func boundsIoU(a, b native.Bounds) float64 {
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

// AXDiffResult holds either a full compacted control snapshot or an incremental diff
// against the previous frame of the same foreground window.
type AXDiffResult struct {
	IsFull  bool
	All     []native.AXElement
	Added   []native.AXElement
	Changed []native.AXElement
	Removed []string
}

// FormatForPrompt renders either a compact full list or an incremental diff block
// to minimize Tier 2 Planner input tokens on multi-step runs.
func (d AXDiffResult) FormatForPrompt(maxItems int) string {
	if maxItems <= 0 {
		maxItems = 60
	}
	var sb strings.Builder
	if d.IsFull {
		limit := len(d.All)
		if limit > maxItems {
			limit = maxItems
		}
		for i := 0; i < limit; i++ {
			writeElementLine(&sb, "", d.All[i])
		}
		return sb.String()
	}

	fmt.Fprintf(&sb, "[AX INCREMENTAL DIFF vs previous frame: +%d added, ~%d changed, -%d removed; unchanged controls remain valid]\n",
		len(d.Added), len(d.Changed), len(d.Removed))
	count := 0
	for _, el := range d.Added {
		if count >= maxItems {
			break
		}
		writeElementLine(&sb, "+ ", el)
		count++
	}
	for _, el := range d.Changed {
		if count >= maxItems {
			break
		}
		writeElementLine(&sb, "~ ", el)
		count++
	}
	if len(d.Removed) > 0 && count < maxItems {
		rem := d.Removed
		if len(rem) > 20 {
			rem = rem[:20]
		}
		fmt.Fprintf(&sb, "- removed: %s\n", strings.Join(rem, ", "))
	}
	return sb.String()
}

func writeElementLine(sb *strings.Builder, prefix string, el native.AXElement) {
	src := el.Source
	if src == "" {
		src = "ax"
	}
	fmt.Fprintf(sb, "%s%s [%s] %s | title=%q | label=%q | rect=(%.0f,%.0f,%.0f,%.0f)\n",
		prefix, el.ID, src, el.Role, el.Title, el.Label, el.Bounds.X, el.Bounds.Y, el.Bounds.W, el.Bounds.H)
}

// AXDiffer tracks the last compacted control snapshot per foreground app/PID
// and emits incremental diffs when fewer than 40% of controls changed.
type AXDiffer struct {
	mu      sync.Mutex
	lastKey string
	lastSig map[string]string
}

func NewAXDiffer() *AXDiffer {
	return &AXDiffer{lastSig: map[string]string{}}
}

func (d *AXDiffer) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastKey = ""
	d.lastSig = map[string]string{}
}

func elementSignature(el native.AXElement) string {
	qx := int(math.Round(el.Bounds.X / 4.0))
	qy := int(math.Round(el.Bounds.Y / 4.0))
	qw := int(math.Round(el.Bounds.W / 4.0))
	qh := int(math.Round(el.Bounds.H / 4.0))
	return fmt.Sprintf("%s|%s|%s|%s|%v|%d,%d,%d,%d",
		el.Role, el.Title, el.Label, el.Value, el.Enabled, qx, qy, qw, qh)
}

func (d *AXDiffer) Diff(app native.AppInfo, compacted []native.AXElement) AXDiffResult {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := fmt.Sprintf("%s:%d", app.BundleID, app.PID)
	currSig := make(map[string]string, len(compacted))
	for _, el := range compacted {
		currSig[el.ID] = elementSignature(el)
	}

	if d.lastKey != key || len(d.lastSig) == 0 {
		d.lastKey = key
		d.lastSig = currSig
		return AXDiffResult{IsFull: true, All: compacted}
	}

	var added, changed []native.AXElement
	for _, el := range compacted {
		prev, ok := d.lastSig[el.ID]
		if !ok {
			added = append(added, el)
		} else if prev != currSig[el.ID] {
			changed = append(changed, el)
		}
	}
	var removed []string
	for id := range d.lastSig {
		if _, ok := currSig[id]; !ok {
			removed = append(removed, id)
		}
	}

	prevTotal := len(d.lastSig)
	d.lastSig = currSig

	deltaCount := len(added) + len(changed) + len(removed)
	if prevTotal > 0 && float64(deltaCount)/float64(prevTotal) > 0.40 {
		return AXDiffResult{IsFull: true, All: compacted}
	}

	return AXDiffResult{
		IsFull:  false,
		All:     compacted,
		Added:   added,
		Changed: changed,
		Removed: removed,
	}
}
