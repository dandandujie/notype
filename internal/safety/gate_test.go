package safety

import (
	"testing"

	"notype/internal/brain"
	"notype/internal/config"
	"notype/internal/native"
)

func TestSafetyGate(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Mode = config.ModeBackground

	// 1. Excluded app must be blocked.
	v := Evaluate(cfg, native.AppInfo{Name: "1Password", BundleID: "com.1password.1password"}, brain.Command{Type: brain.CmdClick, X: 10, Y: 10}, nil, 0)
	if !v.Blocked {
		t.Fatalf("expected 1Password to be blocked")
	}

	// 2. Password field must be blocked.
	pwEl := &native.AXElement{ID: "el_4", Role: "AXSecureTextField", Secure: true}
	v = Evaluate(cfg, native.AppInfo{Name: "Safari", BundleID: "com.apple.Safari"}, brain.Command{Type: brain.CmdAXSet, ElementID: "el_4", Text: "123"}, pwEl, 0)
	if !v.Blocked {
		t.Fatalf("expected password field to be blocked")
	}

	// 3. High-risk button ("Send Email") requires confirmation.
	sendEl := &native.AXElement{ID: "el_3", Role: "AXButton", Title: "Send Email"}
	v = Evaluate(cfg, native.AppInfo{Name: "Mail", BundleID: "com.apple.mail"}, brain.Command{Type: brain.CmdAXPress, ElementID: "el_3", Raw: "ax_press el_3"}, sendEl, 0.1)
	if !v.NeedsConfirm {
		t.Fatalf("expected Send Email to require confirmation")
	}

	// 4. JEV high risk probability requires confirmation.
	v = Evaluate(cfg, native.AppInfo{Name: "Safari", BundleID: "com.apple.Safari"}, brain.Command{Type: brain.CmdClick, X: 100, Y: 100, Raw: "click 100 100"}, nil, 0.82)
	if !v.NeedsConfirm {
		t.Fatalf("expected high JEV risk score to require confirmation")
	}

	// 5. Normal safe button is allowed immediately.
	exportEl := &native.AXElement{ID: "el_1", Role: "AXButton", Title: "Export"}
	v = Evaluate(cfg, native.AppInfo{Name: "Safari", BundleID: "com.apple.Safari"}, brain.Command{Type: brain.CmdAXPress, ElementID: "el_1", Raw: "ax_press el_1"}, exportEl, 0.05)
	if !v.Allowed {
		t.Fatalf("expected safe button to be allowed, got: %+v", v)
	}
}
