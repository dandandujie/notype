package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"notype/internal/brain"
	"notype/internal/config"
	"notype/internal/memory"
	"notype/internal/native"
	"notype/internal/overlay"
	"notype/internal/telemetry"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEngineTier0AndTier1JEVTextOnly(t *testing.T) {
	tmpDir := t.TempDir()
	sec := config.NewMemorySecretStore()
	_ = sec.Set(config.KeyOpenRouter, "test-or-key")

	origTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		// Verify zero-image-token fast lane sends object state (not image array) when AX+OCR exists.
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		if _, isObj := reqBody["state"].(map[string]any); !isObj {
			t.Errorf("expected zero-image text-only state object when AX+OCR candidates exist")
		}

		resp := brain.JEVResponse{
			Model: "typesafe/jev-1.14",
			Answers: map[string]brain.JEVAnswer{
				"is_for_me":      {Type: "noul", Noul: 0.99},
				"route":          {Type: "choice", Choice: "ax_action", Confidence: 0.95},
				"action":         {Type: "choice", Choice: "click", Confidence: 0.98},
				"target_control": {Type: "choice", Choice: "item1", Confidence: 0.96},
				"is_risky":       {Type: "noul", Noul: 0.02},
			},
			Usage: brain.JEVUsage{InputTokens: 280, OutputTokens: 0},
		}
		b, _ := json.Marshal(resp)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(b)),
		}, nil
	})
	defer func() { http.DefaultTransport = origTransport }()

	cfgMgr, err := config.NewManager(tmpDir, sec)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgMgr.Get()
	cfg.Mode = config.ModeBackground
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatal(err)
	}

	ledger, err := telemetry.NewLedger(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	mock := native.NewMockDriver()

	var overlayUpdates []overlay.State
	eng := NewEngine(cfgMgr, mock, ledger, Callbacks{
		OnOverlay: func(st overlay.State) { overlayUpdates = append(overlayUpdates, st) },
	})

	// 1. Tier 0 instant grammar ("向下滚") -> $0, zero model calls.
	rec0, err := eng.Execute(context.Background(), "向下滚")
	if err != nil {
		t.Fatalf("Tier 0 failed: %v", err)
	}
	if rec0.Tier != "tier0-grammar" || rec0.EstimatedUSD != 0 {
		t.Fatalf("unexpected Tier 0 record: %+v", rec0)
	}

	// 2. Tier 1 JEV zero-image-token AX hit ("点击导出") -> executes AXPress without moving cursor!
	rec1, err := eng.Execute(context.Background(), "点击导出")
	if err != nil {
		t.Fatalf("Tier 1 failed: %v", err)
	}
	if rec1.Tier != "tier1-jev" || rec1.StepsExecuted != 1 || rec1.InputTokens != 280 {
		t.Fatalf("unexpected Tier 1 record: %+v", rec1)
	}

	actions := mock.RecordedActions()
	if len(actions) != 2 || actions[1] != "ax:1234:el_1:AXPress:" {
		t.Fatalf("expected Background AXPress action, got: %v", actions)
	}
	if len(overlayUpdates) == 0 {
		t.Fatalf("expected overlay updates to be emitted")
	}

	// 3. TargetContinuity IoU check + KillSwitch double-Esc test.
	a := native.AXElement{Title: "Export", Source: "ax", Bounds: native.Bounds{X: 100, Y: 50, W: 80, H: 30}}
	b := native.AXElement{Title: "Export", Source: "ax", Bounds: native.Bounds{X: 104, Y: 50, W: 80, H: 30}}
	if !TargetContinuityMatches(a, b) {
		t.Fatalf("expected shifted target with high IoU to match")
	}
	now := time.Now()
	if eng.KillSwitch().OnEscape(now) {
		t.Fatalf("single Esc should not trigger killswitch")
	}
	if !eng.KillSwitch().OnEscape(now.Add(400 * time.Millisecond)) {
		t.Fatalf("double Esc within 1s must trigger killswitch")
	}
}

func TestEngineFrameFenceBlocksStaleWindowAndPreemptReleasesModifiers(t *testing.T) {
	tmpDir := t.TempDir()
	sec := config.NewMemorySecretStore()
	_ = sec.Set(config.KeyOpenRouter, "test-or-key")

	mock := native.NewMockDriver()

	origTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		// Simulate the user switching foreground app to Slack while the model is thinking!
		mock.App = native.AppInfo{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", PID: 9999}
		resp := brain.JEVResponse{
			Model: "typesafe/jev-1.14",
			Answers: map[string]brain.JEVAnswer{
				"is_for_me":      {Type: "noul", Noul: 0.99},
				"route":          {Type: "choice", Choice: "ax_action", Confidence: 0.95},
				"action":         {Type: "choice", Choice: "click", Confidence: 0.98},
				"target_control": {Type: "choice", Choice: "item1", Confidence: 0.96},
				"is_risky":       {Type: "noul", Noul: 0.02},
			},
			Usage: brain.JEVUsage{InputTokens: 200, OutputTokens: 0},
		}
		b, _ := json.Marshal(resp)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(b))}, nil
	})
	defer func() { http.DefaultTransport = origTransport }()

	cfgMgr, err := config.NewManager(tmpDir, sec)
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(cfgMgr, mock, nil, Callbacks{})

	_, err = eng.Execute(context.Background(), "点击导出")
	if err == nil {
		t.Fatalf("expected FrameFence to reject stale action after mid-flight window switch")
	}
	actions := mock.RecordedActions()
	if len(actions) != 1 || actions[0] != "release_modifiers" {
		t.Fatalf("expected only release_modifiers (no stale AXPress), got: %v", actions)
	}

	// Physical input preemption must also release modifiers cleanly.
	eng.OnPhysicalInput("user dragged mouse")
	actions = mock.RecordedActions()
	if len(actions) < 2 || actions[len(actions)-1] != "release_modifiers" {
		t.Fatalf("expected OnPhysicalInput to trigger release_modifiers, got: %v", actions)
	}
}

func TestEngineClickPacingCancelAndComplete(t *testing.T) {
	tmpDir := t.TempDir()
	sec := config.NewMemorySecretStore()
	_ = sec.Set(config.KeyOpenRouter, "test-or-key")

	origTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		resp := brain.JEVResponse{
			Model: "typesafe/jev-1.14",
			Answers: map[string]brain.JEVAnswer{
				"is_for_me":      {Type: "noul", Noul: 0.99},
				"route":          {Type: "choice", Choice: "ax_action", Confidence: 0.95},
				"action":         {Type: "choice", Choice: "click", Confidence: 0.98},
				"target_control": {Type: "choice", Choice: "item1", Confidence: 0.96},
				"is_risky":       {Type: "noul", Noul: 0.01},
			},
			Usage: brain.JEVUsage{InputTokens: 180},
		}
		b, _ := json.Marshal(resp)
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(b))}, nil
	})
	defer func() { http.DefaultTransport = origTransport }()

	cfgMgr, err := config.NewManager(tmpDir, sec)
	if err != nil {
		t.Fatal(err)
	}
	cfg := cfgMgr.Get()
	cfg.Mode = config.ModeDrive
	cfg.ClickPacingMs = 300
	if err := cfgMgr.Save(cfg); err != nil {
		t.Fatal(err)
	}

	mock := native.NewMockDriver()
	sawPacing := make(chan struct{}, 1)
	eng := NewEngine(cfgMgr, mock, nil, Callbacks{
		OnOverlay: func(st overlay.State) {
			if st.Pacing != nil {
				select {
				case sawPacing <- struct{}{}:
				default:
				}
			}
		},
	})

	// 1. Cancel mid-countdown -> click must never fire.
	go func() {
		<-sawPacing
		eng.CancelClickPacing()
	}()
	_, err = eng.Execute(context.Background(), "点击导出")
	if !errors.Is(err, ErrClickPacingCancelled) {
		t.Fatalf("expected ErrClickPacingCancelled, got %v", err)
	}
	for _, act := range mock.RecordedActions() {
		if strings.HasPrefix(act, "click:") {
			t.Fatalf("click should not have fired after ClickPacing cancel: %v", mock.RecordedActions())
		}
	}

	// 2. Allow shorter countdown to finish -> click fires cleanly.
	cfg.ClickPacingMs = 40
	_ = cfgMgr.Save(cfg)
	_, err = eng.Execute(context.Background(), "点击导出")
	if err != nil {
		t.Fatalf("expected Drive click after pacing to succeed, got %v", err)
	}
	foundClick := false
	for _, act := range mock.RecordedActions() {
		if strings.HasPrefix(act, "click:") {
			foundClick = true
		}
	}
	if !foundClick {
		t.Fatalf("expected click action after pacing completed, got %v", mock.RecordedActions())
	}
}

func TestEngineVFSNoteCommands(t *testing.T) {
	tmpDir := t.TempDir()
	sec := config.NewMemorySecretStore()
	cfgMgr, err := config.NewManager(tmpDir, sec)
	if err != nil {
		t.Fatal(err)
	}
	vfs, err := memory.NewVFS(tmpDir, sec)
	if err != nil {
		t.Fatal(err)
	}
	mock := native.NewMockDriver()
	eng := NewEngine(cfgMgr, mock, nil, Callbacks{})
	eng.SetVFS(vfs)

	cmdW, ok, err := brain.ParseCommandLine(`note_write memory.md "导出快捷键 Cmd+Shift+E"`)
	if err != nil || !ok {
		t.Fatalf("parse note_write: ok=%v err=%v", ok, err)
	}
	if err := eng.executeCommand(context.Background(), "run1", "tier2", cfgMgr.Get(), mock.App, 0, 1440, 900, nil, cmdW, 0); err != nil {
		t.Fatalf("execute note_write: %v", err)
	}
	cmdA, ok, err := brain.ParseCommandLine(`note_append memory.md "首选中文提示"`)
	if err != nil || !ok {
		t.Fatalf("parse note_append: ok=%v err=%v", ok, err)
	}
	if err := eng.executeCommand(context.Background(), "run1", "tier2", cfgMgr.Get(), mock.App, 0, 1440, 900, nil, cmdA, 0); err != nil {
		t.Fatalf("execute note_append: %v", err)
	}
	got, err := vfs.Read("memory.md")
	if err != nil || !strings.Contains(got, "Cmd+Shift+E") || !strings.Contains(got, "首选中文提示") {
		t.Fatalf("unexpected VFS content: %q err=%v", got, err)
	}
}
