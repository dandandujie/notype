package capture

import (
	"strings"
	"testing"

	"notype/internal/native"
)

func TestCompactAXElements(t *testing.T) {
	in := []native.AXElement{
		// Invisible zero-area node -> dropped
		{ID: "el_zero", Source: "ax", Role: "AXButton", Title: "Hidden", Bounds: native.Bounds{X: 10, Y: 10, W: 0, H: 20}},
		// Off-screen node -> dropped
		{ID: "el_off", Source: "ax", Role: "AXButton", Title: "Off", Bounds: native.Bounds{X: 1600, Y: 10, W: 80, H: 30}},
		// Empty redundant layout container -> dropped
		{ID: "el_grp", Source: "ax", Role: "AXGroup", Bounds: native.Bounds{X: 0, Y: 0, W: 400, H: 400}},
		// Link with URL value -> converted to Markdown
		{ID: "el_lnk", Source: "ax", Role: "AXLink", Title: "Docs", Value: "https://example.com", Bounds: native.Bounds{X: 100, Y: 100, W: 60, H: 20}},
		// Duplicate OCR + AX on same button -> AX kept, OCR dropped
		{ID: "ocr_1", Source: "ocr", Role: "OCRText", Title: "Export", Bounds: native.Bounds{X: 200, Y: 50, W: 80, H: 30}},
		{ID: "el_1", Source: "ax", Role: "AXButton", Title: "Export", Bounds: native.Bounds{X: 202, Y: 50, W: 78, H: 30}},
	}

	out := CompactAXElements(in, 1440, 900)
	if len(out) != 2 {
		t.Fatalf("expected 2 compacted elements, got %d: %+v", len(out), out)
	}
	if out[0].Title != "[Docs](https://example.com)" {
		t.Errorf("expected Markdown link title, got %q", out[0].Title)
	}
	if out[1].ID != "el_1" || out[1].Source != "ax" {
		t.Errorf("expected AX element el_1 to win dedup over OCR, got %+v", out[1])
	}
}

func TestAXDifferIncrementalAndFullReset(t *testing.T) {
	differ := NewAXDiffer()
	app := native.AppInfo{Name: "Safari", BundleID: "com.apple.Safari", PID: 100}

	base := []native.AXElement{
		{ID: "el_1", Source: "ax", Role: "AXButton", Title: "Back", Enabled: true, Bounds: native.Bounds{X: 10, Y: 10, W: 40, H: 30}},
		{ID: "el_2", Source: "ax", Role: "AXButton", Title: "Forward", Enabled: true, Bounds: native.Bounds{X: 60, Y: 10, W: 40, H: 30}},
		{ID: "el_3", Source: "ax", Role: "AXButton", Title: "Reload", Enabled: true, Bounds: native.Bounds{X: 110, Y: 10, W: 40, H: 30}},
		{ID: "el_4", Source: "ax", Role: "AXTextField", Title: "URL", Enabled: true, Bounds: native.Bounds{X: 160, Y: 10, W: 300, H: 30}},
		{ID: "el_5", Source: "ax", Role: "AXButton", Title: "Share", Enabled: true, Bounds: native.Bounds{X: 480, Y: 10, W: 40, H: 30}},
	}

	first := differ.Diff(app, base)
	if !first.IsFull {
		t.Fatalf("expected first snapshot to be full")
	}

	// Change only 1 element (20% < 40%) -> must emit incremental diff.
	next := append([]native.AXElement(nil), base...)
	next[3].Value = "https://github.com"
	second := differ.Diff(app, next)
	if second.IsFull {
		t.Fatalf("expected incremental diff when only 1/5 elements changed")
	}
	if len(second.Changed) != 1 || second.Changed[0].ID != "el_4" {
		t.Fatalf("expected el_4 changed, got %+v", second.Changed)
	}
	formatted := second.FormatForPrompt(60)
	if !strings.Contains(formatted, "[AX INCREMENTAL DIFF") || strings.Contains(formatted, "Back") {
		t.Fatalf("expected compact diff without unchanged Back button, got:\n%s", formatted)
	}

	// Switching app PID must trigger a full snapshot again.
	otherApp := native.AppInfo{Name: "Notes", BundleID: "com.apple.Notes", PID: 202}
	third := differ.Diff(otherApp, base)
	if !third.IsFull {
		t.Fatalf("expected full snapshot after switching foreground app")
	}
}
