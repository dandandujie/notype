package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"notype/internal/brain"
	"notype/internal/capture"
	"notype/internal/config"
	"notype/internal/memory"
	"notype/internal/native"
	"notype/internal/overlay"
	"notype/internal/safety"
	"notype/internal/telemetry"
)

// ErrClickPacingCancelled is returned when the user cancels a Drive click during the ClickPacing countdown.
var ErrClickPacingCancelled = errors.New("click_pacing_cancelled")

// ConfirmationRequest is emitted when SafetyGate requires explicit user approval.
type ConfirmationRequest struct {
	ID              string  `json:"id"`
	Command         string  `json:"command"`
	Reason          string  `json:"reason"`
	RiskProbability float64 `json:"riskProbability"`
	AppName         string  `json:"appName"`
}

// StepEvent streams live progress to the UI timeline.
type StepEvent struct {
	RunID     string `json:"runId"`
	Tier      string `json:"tier"`
	Action    string `json:"action"`
	Detail    string `json:"detail"`
	Status    string `json:"status"` // "running", "executed", "dry-run", "guide", "blocked", "confirm", "done", "error"
	LatencyMs int64  `json:"latencyMs,omitempty"`
}

// Callbacks decouples Engine from MyGo IPC so tests run headlessly.
type Callbacks struct {
	OnOverlay func(overlay.State)
	OnStep    func(StepEvent)
	OnConfirm func(ConfirmationRequest)
	OnRunDone func(telemetry.RunRecord)
}

// Engine coordinates Tier 0 (Grammar), Tier 1 (TypeSafe JEV 1.14 with AX+OCR fusion),
// and Tier 2 (Streaming Line-by-Line Planner).
type Engine struct {
	cfgMgr   *config.Manager
	driver   native.Driver
	grammar  *brain.InstantGrammar
	ledger   *telemetry.Ledger
	cb       Callbacks
	kill     *safety.KillSwitch
	gate     *capture.ChangeGate
	ring     *capture.FrameRing
	axDiffer *capture.AXDiffer
	fence    *safety.FrameFence
	preempt  *safety.PreemptionGuard
	vfs      *memory.VFS

	mu           sync.Mutex
	running      bool
	cancelRun    context.CancelFunc
	pendingConf  map[string]chan bool
	cancelPacing chan struct{}
}

func NewEngine(cfgMgr *config.Manager, driver native.Driver, ledger *telemetry.Ledger, cb Callbacks) *Engine {
	e := &Engine{
		cfgMgr:      cfgMgr,
		driver:      driver,
		grammar:     brain.NewInstantGrammar(),
		ledger:      ledger,
		cb:          cb,
		gate:        capture.NewChangeGate(1.5, 2*time.Second),
		ring:        capture.NewFrameRing(8),
		axDiffer:    capture.NewAXDiffer(),
		fence:       safety.NewFrameFence(),
		pendingConf: map[string]chan bool{},
	}
	e.kill = safety.NewKillSwitch(time.Second, func(reason string) {
		e.Stop()
	})
	e.preempt = safety.NewPreemptionGuard(450*time.Millisecond, func(reason string) {
		e.Stop()
		e.emitStep(StepEvent{Tier: "safety", Action: "preempt", Detail: "物理输入抢占，已释放修饰键并丢弃队列指令: " + reason, Status: "blocked"})
	})
	return e
}

func (e *Engine) KillSwitch() *safety.KillSwitch { return e.kill }

// SetVFS attaches the local encrypted virtual filesystem (memory.md / preferences.md / notes.md).
func (e *Engine) SetVFS(v *memory.VFS) {
	e.mu.Lock()
	e.vfs = v
	e.mu.Unlock()
}

// VFS returns the attached virtual filesystem (may be nil in minimal headless tests).
func (e *Engine) VFS() *memory.VFS {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.vfs
}

// OnPhysicalInput handles Skydive-style Shared Control preemption: immediately cancels
// queued model actions, releases held modifier keys, and enters a brief settle cooldown.
func (e *Engine) OnPhysicalInput(reason string) {
	if e.preempt != nil {
		e.preempt.Trigger(reason)
	}
}

// CancelClickPacing cancels an active Drive-mode ClickPacing countdown without killing the app.
func (e *Engine) CancelClickPacing() bool {
	e.mu.Lock()
	ch := e.cancelPacing
	e.cancelPacing = nil
	e.mu.Unlock()
	if ch == nil {
		return false
	}
	close(ch)
	return true
}

func (e *Engine) IsRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

// Stop cancels any active run immediately (double-Esc / Stop button / physical takeover)
// and releases all modifier keys / mouse buttons so nothing stays jammed.
func (e *Engine) Stop() {
	e.mu.Lock()
	cancel := e.cancelRun
	pacingCh := e.cancelPacing
	e.cancelPacing = nil
	for id, ch := range e.pendingConf {
		select {
		case ch <- false:
		default:
		}
		delete(e.pendingConf, id)
	}
	e.mu.Unlock()
	if pacingCh != nil {
		close(pacingCh)
	}
	if cancel != nil {
		cancel()
	}
	if e.driver != nil {
		relCtx, relCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = e.driver.ReleaseModifiers(relCtx)
		relCancel()
	}
	e.emitOverlay(overlay.State{Active: false})
}

// ResolveConfirmation unblocks a pending high-risk safety confirmation.
func (e *Engine) ResolveConfirmation(id string, approved bool) bool {
	e.mu.Lock()
	ch, ok := e.pendingConf[id]
	if ok {
		delete(e.pendingConf, id)
	}
	e.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- approved:
	default:
	}
	return true
}

func (e *Engine) emitOverlay(st overlay.State) {
	if e.cb.OnOverlay != nil {
		e.cb.OnOverlay(st)
	}
}

func (e *Engine) emitStep(ev StepEvent) {
	if e.cb.OnStep != nil {
		e.cb.OnStep(ev)
	}
}

// Execute runs a single user command through Tier 0 -> Tier 1 (JEV AX+OCR / Box) -> Tier 2 (Streaming Planner).
func (e *Engine) Execute(parentCtx context.Context, prompt string) (telemetry.RunRecord, error) {
	e.kill.Reset()
	e.mu.Lock()
	if e.running && e.cancelRun != nil {
		e.cancelRun()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	e.running = true
	e.cancelRun = cancel
	e.mu.Unlock()

	defer func() {
		cancel()
		e.mu.Lock()
		e.running = false
		e.cancelRun = nil
		e.mu.Unlock()
	}()

	runStart := time.Now()
	runID := fmt.Sprintf("run_%d", runStart.UnixMilli())
	cfg := e.cfgMgr.Get()
	secrets := e.cfgMgr.ResolveSecrets()

	rec := telemetry.RunRecord{
		ID:        runID,
		Timestamp: runStart,
		Prompt:    prompt,
		Mode:      string(cfg.Mode),
		Status:    "ok",
	}

	finish := func(err error) (telemetry.RunRecord, error) {
		rec.Clocks.TotalMs = time.Since(runStart).Milliseconds()
		if err != nil {
			if ctx.Err() != nil {
				rec.Status = "cancelled"
				rec.Summary = "已中止"
			} else {
				rec.Status = "error"
				rec.Summary = safety.Redact(err.Error(), secrets.OpenRouterAPIKey, secrets.TypeSafeAPIKey, secrets.GeminiAPIKey, secrets.PlannerAPIKey)
			}
		}
		if e.ledger != nil {
			_ = e.ledger.Append(rec)
		}
		if e.cb.OnRunDone != nil {
			e.cb.OnRunDone(rec)
		}
		return rec, err
	}

	obsStart := time.Now()
	app, err := e.driver.FrontmostApp(ctx)
	if err != nil {
		app = native.AppInfo{Name: "Unknown"}
	}
	rec.AppName = app.Name

	if safety.IsExcludedApp(app.BundleID, cfg.ExcludedBundleIDs) {
		msg := fmt.Sprintf("已暂停：%s 位于隐私排除列表中，不采集屏幕与控件", app.Name)
		e.emitStep(StepEvent{RunID: runID, Tier: "safety", Action: "block", Detail: msg, Status: "blocked"})
		rec.Status = "blocked"
		rec.Summary = msg
		return finish(nil)
	}

	// --- TIER 0: Instant Local Command Grammar (~1ms, $0) ---
	if cmd, ok := e.grammar.Match(prompt); ok {
		rec.Tier = "tier0-grammar"
		rec.Clocks.ObservationMs = time.Since(obsStart).Milliseconds()
		e.emitOverlay(overlay.State{
			Active:     true,
			Mode:       string(cfg.Mode),
			Tier:       rec.Tier,
			StatusText: fmt.Sprintf("⚡ 即时指令: %s", cmd.Raw),
		})
		dispStart := time.Now()
		if err := e.executeCommand(ctx, runID, rec.Tier, cfg, app, 0, 0, 0, nil, cmd, 0); err != nil {
			return finish(err)
		}
		rec.Clocks.DispatchMs = time.Since(dispStart).Milliseconds()
		rec.StepsExecuted = 1
		rec.Summary = fmt.Sprintf("Tier 0 即时完成: %s", cmd.Raw)
		e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: string(cmd.Type), Detail: rec.Summary, Status: "done", LatencyMs: time.Since(runStart).Milliseconds()})
		return finish(nil)
	}

	// Parallel 3-way perception: AX tree + Vision OCR + change-gated (single or multi-display) screen frame.
	var (
		axEls          []native.AXElement
		ocrEls         []native.AXElement
		frame          native.ScreenFrame
		displaySummary string
		wg             sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		if els, err := e.driver.InspectAX(ctx, app.PID, 80); err == nil {
			axEls = els
		}
	}()
	go func() {
		defer wg.Done()
		if els, err := e.driver.InspectOCR(ctx, 80); err == nil {
			ocrEls = els
		}
	}()
	go func() {
		defer wg.Done()
		if cfg.MultiDisplay {
			if md, ok := e.driver.(native.MultiDisplayCapturer); ok {
				if displays, err := md.CaptureDisplays(ctx, 1280, 420); err == nil && len(displays) > 0 {
					if comp, cerr := capture.ComposeDisplays(displays, 140); cerr == nil {
						frame = comp.Frame
						if comp.MultiDisplay {
							displaySummary = comp.LayoutSummary
						}
						return
					}
				}
			}
		}
		if fr, err := e.driver.CaptureFrame(ctx, 1280); err == nil {
			frame = fr
		}
	}()
	wg.Wait()
	rec.Clocks.ObservationMs = time.Since(obsStart).Milliseconds()

	// Push frame into ChangeGate + FrameRing, and apply PrivateCapture blackout mask if enabled.
	if frame.JPEGBASE64 != "" {
		e.ring.Push(frame)
		if cfg.PrivateCapture {
			if box, ok := capture.BoundingBoxOfElements(axEls, 48, 64); ok {
				if masked, litOut, err := capture.MaskOutsideRects(frame.JPEGBASE64, frame.Width, frame.Height, []native.Bounds{box}, 6); err == nil && litOut <= capture.MaxLitOutside {
					frame.JPEGBASE64 = masked
				}
			}
		}
	}

	// Stamp DisplayFrameFence so mid-flight window/monitor switches reject stale coordinates.
	frameGen := e.fence.Stamp(app, frame.Width, frame.Height)

	// Fuse AX + Vision OCR candidates, compact redundant/offscreen/duplicate nodes, and compute incremental diff.
	rawElements := make([]native.AXElement, 0, len(axEls)+len(ocrEls))
	rawElements = append(rawElements, axEls...)
	rawElements = append(rawElements, ocrEls...)
	elements := capture.CompactAXElements(rawElements, frame.Width, frame.Height)
	axDiff := e.axDiffer.Diff(app, elements)

	elByID := make(map[string]native.AXElement, len(elements))
	for _, el := range elements {
		elByID[el.ID] = el
	}

	jev := brain.NewJEVClient(cfg, secrets)
	planner := brain.NewPlannerClient(cfg, secrets)

	// --- TIER 1: System One Decision Fast Lane (TypeSafe JEV 1.14 or Google Gemini Decision 2) ---
	// When AX+OCR candidates already exist, try zero-image-token Decision first
	// (screen images stay local). Only send image for Box when the active model supports `box`.
	if jev.Enabled() {
		decisionLabel := "JEV"
		if strings.Contains(strings.ToLower(jev.Model), "gemini-decision") {
			decisionLabel = "Gemini Decision 2"
		}
		e.emitOverlay(overlay.State{
			Active:     true,
			Mode:       string(cfg.Mode),
			Tier:       "tier1-jev",
			StatusText: decisionLabel + " 极速定位中…",
		})
		sendImage := len(elements) == 0
		dec, err := jev.DecideAndLocate(ctx, prompt, app, elements, frame, cfg.Mode, sendImage)
		if err == nil {
			rec.Clocks.InferenceMs += dec.LatencyMs
			rec.InputTokens += dec.InputTokens
			rec.EstimatedUSD += telemetry.EstimateDecisionCostUSD(jev.Model, dec.InputTokens)

			if dec.IsForMe < 0.35 {
				rec.Tier = "tier1-jev"
				rec.Summary = decisionLabel + " 判定该指令并非控屏请求，已忽略"
				e.emitOverlay(overlay.State{Active: false})
				return finish(nil)
			}

			// Case 1A: AX or Vision OCR candidate hit!
			if (dec.Route == "ax_action" || dec.Route == "guide_only") && dec.TargetID != "" {
				if el, ok := elByID[dec.TargetID]; ok {
					rec.Tier = "tier1-jev"
					cmd := buildCandidateCommand(cfg.Mode, dec.Route, dec.Action, el)
					dispStart := time.Now()
					if err := e.executeCommand(ctx, runID, rec.Tier, cfg, app, frameGen, frame.Width, frame.Height, elByID, cmd, dec.IsRisky); err != nil {
						return finish(err)
					}
					rec.Clocks.DispatchMs = time.Since(dispStart).Milliseconds()
					rec.StepsExecuted = 1
					rec.Summary = fmt.Sprintf("%s 一步命中 [%s] %s（%dms）", decisionLabel, firstNonEmpty(el.Source, "ax"), firstNonEmpty(el.Title, el.ID), dec.LatencyMs)
					e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: string(cmd.Type), Detail: rec.Summary, Status: "done", LatencyMs: dec.LatencyMs})
					return finish(nil)
				}
			}

			// Case 1B: Visual Box grounding (TypeSafe JEV only; Gemini Decision 2 falls through to Tier 2 Planner).
			if jev.SupportsBox() && dec.Route == "box_click" && dec.TargetBox == nil && !sendImage && frame.JPEGBASE64 != "" {
				if boxDec, err2 := jev.DecideAndLocate(ctx, prompt, app, elements, frame, cfg.Mode, true); err2 == nil {
					dec = boxDec
					rec.Clocks.InferenceMs += boxDec.LatencyMs
					rec.InputTokens += boxDec.InputTokens
					rec.EstimatedUSD += telemetry.EstimateDecisionCostUSD(jev.Model, boxDec.InputTokens)
				}
			}

			if jev.SupportsBox() && (dec.Route == "box_click" || dec.Route == "guide_only") && dec.TargetBox != nil &&
				dec.TargetVisible >= 0.5 && dec.TargetBoxConf >= cfg.JEVBoxThreshold && frame.Width > 0 {
				rec.Tier = "tier1-jev"
				bounds := dec.TargetBox.ToLogicalBounds(frame.Width, frame.Height)
				cx, cy := bounds.Center()
				cmd := buildBoxCommand(cfg.Mode, dec.Route, dec.Action, bounds, cx, cy, prompt)
				dispStart := time.Now()
				if err := e.executeCommand(ctx, runID, rec.Tier, cfg, app, frameGen, frame.Width, frame.Height, elByID, cmd, dec.IsRisky); err != nil {
					return finish(err)
				}
				rec.Clocks.DispatchMs = time.Since(dispStart).Milliseconds()
				rec.StepsExecuted = 1
				rec.Summary = fmt.Sprintf("JEV Box 视觉定位命中 (%.0f, %.0f) 置信度 %.0f%%（%dms）", cx, cy, dec.TargetBoxConf*100, dec.LatencyMs)
				e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: string(cmd.Type), Detail: rec.Summary, Status: "done", LatencyMs: dec.LatencyMs})
				return finish(nil)
			}
		} else {
			e.emitStep(StepEvent{RunID: runID, Tier: "tier1-jev", Action: "fallback", Detail: decisionLabel + " 未命中，自动切换流式 Planner: " + safety.Redact(err.Error(), secrets.OpenRouterAPIKey, secrets.TypeSafeAPIKey, secrets.GeminiAPIKey), Status: "running"})
		}
	}

	// --- TIER 2: Lightweight Streaming Line-by-Line Planner (supports inspect zoom follow-up) ---
	rec.Tier = "tier2-planner"
	if !planner.Enabled() {
		return finish(fmt.Errorf("未配置可用的 JEV 或 Planner API Key，请在设置中填入 OpenRouter / TypeSafe / 模型密钥"))
	}

	steps := 0
	curFrame := frame
	curPrompt := prompt
	for turn := 0; turn < 2; turn++ {
		e.emitOverlay(overlay.State{
			Active:     true,
			Mode:       string(cfg.Mode),
			Tier:       rec.Tier,
			StatusText: fmt.Sprintf("流式规划中 (%s)…", cfg.PlannerModel),
		})

		cmdCh := make(chan brain.Command, 16)
		planErrCh := make(chan error, 1)
		var planUsage brain.PlannerUsage

		axPromptBlock := axDiff.FormatForPrompt(60)
		mergedNote := strings.TrimSpace(cfg.AppNotes[app.Name])
		if displaySummary != "" {
			if mergedNote != "" {
				mergedNote += " | " + displaySummary
			} else {
				mergedNote = displaySummary
			}
		}
		if vfs := e.VFS(); vfs != nil {
			if vfsCtx := vfs.BuildPromptContext(app.Name, 1400); vfsCtx != "" {
				if mergedNote != "" {
					mergedNote += " | " + vfsCtx
				} else {
					mergedNote = vfsCtx
				}
			}
		}

		go func(f native.ScreenFrame, pr, controls, note string) {
			defer close(cmdCh)
			u, err := planner.StreamPlanWithControls(ctx, pr, app, controls, f, cfg.Mode, note, cmdCh)
			planUsage = u
			planErrCh <- err
		}(curFrame, curPrompt, axPromptBlock, mergedNote)

		var inspectCmd *brain.Command
		var noteReadResult string
		for cmd := range cmdCh {
			if ctx.Err() != nil {
				break
			}
			if steps >= cfg.MaxStepsPerRun {
				e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: "limit", Detail: "已达单次最大步数上限", Status: "done"})
				break
			}
			if cmd.Type == brain.CmdInspect {
				cp := cmd
				inspectCmd = &cp
				e.emitOverlay(overlay.State{
					Active: true, Mode: string(cfg.Mode), Tier: rec.Tier,
					StatusText: "局部放大巡检中…",
					Highlights: []overlay.Highlight{{X: cmd.X, Y: cmd.Y, W: cmd.W, H: cmd.H, Label: "inspect 局部放大", Kind: "guide"}},
				})
				e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: "inspect", Detail: fmt.Sprintf("局部放大 (%.0f,%.0f %.0fx%.0f)", cmd.X, cmd.Y, cmd.W, cmd.H), Status: "running"})
				continue
			}
			if cmd.Type == brain.CmdNoteRead {
				if vfs := e.VFS(); vfs != nil {
					if content, err := vfs.Read(cmd.NotePath); err == nil {
						noteReadResult = fmt.Sprintf("[VFS %s]\n%s", cmd.NotePath, content)
						e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: "note_read", Detail: fmt.Sprintf("读取本地记忆 %s (%d 字节)", cmd.NotePath, len(content)), Status: "executed"})
					}
				}
				continue
			}

			jevRisk := 0.0
			if jev.Enabled() && !isReadOnlyCmd(cmd.Type) {
				if chk, err := jev.VerifyStep(ctx, prompt, cmd, app); err == nil {
					jevRisk = chk.IsRisky
					rec.InputTokens += chk.InputTokens
					rec.EstimatedUSD += telemetry.EstimateDecisionCostUSD(jev.Model, chk.InputTokens)
				}
			}

			dispStart := time.Now()
			if err := e.executeCommand(ctx, runID, rec.Tier, cfg, app, frameGen, frame.Width, frame.Height, elByID, cmd, jevRisk); err != nil {
				return finish(err)
			}
			rec.Clocks.DispatchMs += time.Since(dispStart).Milliseconds()
			steps++

			if cmd.Type == brain.CmdDone {
				if cmd.Text != "" {
					rec.Summary = cmd.Text
				}
				inspectCmd = nil
				noteReadResult = ""
				break
			}
		}

		planErr := <-planErrCh
		rec.Clocks.InferenceMs += planUsage.TotalMs
		rec.InputTokens += planUsage.InputTokens
		rec.OutputTokens += planUsage.OutputTokens
		rec.EstimatedUSD += telemetry.EstimateLightweightPlannerCostUSD(planUsage.InputTokens, planUsage.OutputTokens)
		if planErr != nil {
			return finish(planErr)
		}

		if inspectCmd != nil && turn == 0 && frame.JPEGBASE64 != "" {
			if cropped, cw, ch, err := capture.CropJPEG(frame.JPEGBASE64, frame.Width, frame.Height, inspectCmd.X, inspectCmd.Y, inspectCmd.W, inspectCmd.H); err == nil {
				curFrame = native.ScreenFrame{
					Width:       int(inspectCmd.W),
					Height:      int(inspectCmd.H),
					ImageWidth:  cw,
					ImageHeight: ch,
					JPEGBASE64:  cropped,
				}
				curPrompt = fmt.Sprintf("%s\n[Zoomed inspect crop origin=(%.0f,%.0f) size=%.0fx%.0f; add origin offset to screen coordinates]", prompt, inspectCmd.X, inspectCmd.Y, inspectCmd.W, inspectCmd.H)
				continue
			}
		}
		if noteReadResult != "" && turn == 0 {
			curPrompt = prompt + "\n" + noteReadResult
			continue
		}
		break
	}

	rec.StepsExecuted = steps
	if rec.Summary == "" {
		rec.Summary = fmt.Sprintf("流式规划执行 %d 步完成", steps)
	}
	e.emitStep(StepEvent{RunID: runID, Tier: rec.Tier, Action: "done", Detail: rec.Summary, Status: "done", LatencyMs: time.Since(runStart).Milliseconds()})
	return finish(nil)
}

func isReadOnlyCmd(t brain.CommandType) bool {
	switch t {
	case brain.CmdAnnotate, brain.CmdCircle, brain.CmdArrow, brain.CmdAnswer, brain.CmdClear, brain.CmdSay, brain.CmdWait, brain.CmdDone, brain.CmdNoteRead, brain.CmdNoteWrite, brain.CmdNoteAppend:
		return true
	}
	return false
}

func buildCandidateCommand(mode config.ExecutionMode, route, action string, el native.AXElement) brain.Command {
	cx, cy := el.Bounds.Center()
	if mode == config.ModeGuide || route == "guide_only" || action == "point" {
		return brain.Command{
			Type: brain.CmdAnnotate,
			X:    el.Bounds.X, Y: el.Bounds.Y, W: el.Bounds.W, H: el.Bounds.H,
			Text: fmt.Sprintf("目标: %s", firstNonEmpty(el.Title, el.Label, el.Role)),
			Raw:  fmt.Sprintf("box %.0f %.0f %.0f %.0f", el.Bounds.X, el.Bounds.Y, el.Bounds.W, el.Bounds.H),
		}
	}
	// True AX element + single click in Background mode -> zero cursor movement!
	if el.Source != "ocr" && action == "click" && mode == config.ModeBackground {
		return brain.Command{
			Type:      brain.CmdAXPress,
			ElementID: el.ID,
			X:         el.Bounds.X, Y: el.Bounds.Y, W: el.Bounds.W, H: el.Bounds.H,
			Raw:       "ax_press " + el.ID,
		}
	}
	switch action {
	case "double_click":
		return brain.Command{Type: brain.CmdDoubleClick, ElementID: el.ID, X: cx, Y: cy, W: el.Bounds.W, H: el.Bounds.H, Raw: fmt.Sprintf("double %.0f %.0f", cx, cy)}
	case "right_click":
		return brain.Command{Type: brain.CmdRightClick, ElementID: el.ID, X: cx, Y: cy, W: el.Bounds.W, H: el.Bounds.H, Raw: fmt.Sprintf("right_click %.0f %.0f", cx, cy)}
	default:
		return brain.Command{Type: brain.CmdClick, ElementID: el.ID, X: cx, Y: cy, W: el.Bounds.W, H: el.Bounds.H, Raw: fmt.Sprintf("click %.0f %.0f", cx, cy)}
	}
}

func buildBoxCommand(mode config.ExecutionMode, route, action string, b native.Bounds, cx, cy float64, prompt string) brain.Command {
	if mode == config.ModeGuide || route == "guide_only" || action == "point" {
		return brain.Command{
			Type: brain.CmdAnnotate,
			X:    b.X, Y: b.Y, W: b.W, H: b.H,
			Text: prompt,
			Raw:  fmt.Sprintf("box %.0f %.0f %.0f %.0f", b.X, b.Y, b.W, b.H),
		}
	}
	switch action {
	case "double_click":
		return brain.Command{Type: brain.CmdDoubleClick, X: cx, Y: cy, W: b.W, H: b.H, Raw: fmt.Sprintf("double %.0f %.0f", cx, cy)}
	case "right_click":
		return brain.Command{Type: brain.CmdRightClick, X: cx, Y: cy, W: b.W, H: b.H, Raw: fmt.Sprintf("right_click %.0f %.0f", cx, cy)}
	default:
		return brain.Command{Type: brain.CmdClick, X: cx, Y: cy, W: b.W, H: b.H, Raw: fmt.Sprintf("click %.0f %.0f", cx, cy)}
	}
}

func (e *Engine) executeCommand(
	ctx context.Context,
	runID, tier string,
	cfg config.Config,
	app native.AppInfo,
	frameGen uint64,
	screenW, screenH int,
	elByID map[string]native.AXElement,
	cmd brain.Command,
	jevRisk float64,
) error {
	// Skydive DisplayFrameFence parity: abort stale coordinate/element actions if foreground window switched mid-flight.
	if frameGen > 0 && !isReadOnlyCmd(cmd.Type) && cmd.Type != brain.CmdOpenApp {
		if liveApp, err := e.driver.FrontmostApp(ctx); err == nil {
			if ferr := e.fence.Validate(frameGen, liveApp, screenW, screenH); errors.Is(ferr, safety.ErrStaleDisplayInput) {
				_ = e.driver.ReleaseModifiers(context.Background())
				e.emitStep(StepEvent{RunID: runID, Tier: "safety", Action: "fence", Detail: "窗口/屏幕已切换，已拦截过期坐标动作: " + cmd.Raw, Status: "blocked"})
				return ferr
			}
		}
	}

	var targetEl *native.AXElement
	if cmd.ElementID != "" && elByID != nil {
		if el, ok := elByID[cmd.ElementID]; ok {
			cp := el
			targetEl = &cp
		}
	}

	verdict := safety.Evaluate(cfg, app, cmd, targetEl, jevRisk)
	if verdict.Blocked {
		e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: string(cmd.Type), Detail: verdict.Reason, Status: "blocked"})
		return fmt.Errorf("%s", verdict.Reason)
	}

	if verdict.NeedsConfirm {
		confID := fmt.Sprintf("conf_%d", time.Now().UnixNano())
		ch := make(chan bool, 1)
		e.mu.Lock()
		e.pendingConf[confID] = ch
		e.mu.Unlock()

		e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: string(cmd.Type), Detail: verdict.Reason, Status: "confirm"})
		if e.cb.OnConfirm != nil {
			e.cb.OnConfirm(ConfirmationRequest{
				ID:              confID,
				Command:         cmd.Raw,
				Reason:          verdict.Reason,
				RiskProbability: verdict.RiskProbability,
				AppName:         app.Name,
			})
		}

		select {
		case approved := <-ch:
			if !approved {
				return fmt.Errorf("用户拒绝执行高危操作: %s", cmd.Raw)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	if cmd.Type == brain.CmdClear {
		e.emitOverlay(overlay.State{Active: false})
		return nil
	}
	e.showOverlayForCommand(cfg.Mode, tier, cmd, targetEl)

	if cfg.Mode == config.ModeDryRun {
		e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: string(cmd.Type), Detail: "[Dry-run] " + cmd.Raw, Status: "dry-run"})
		return nil
	}
	if cfg.Mode == config.ModeGuide && !isReadOnlyCmd(cmd.Type) {
		e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: "guide", Detail: "[Guide] 仅高亮指引，不点击: " + cmd.Raw, Status: "guide"})
		return nil
	}

	switch cmd.Type {
	case brain.CmdAXPress:
		if cfg.Mode == config.ModeDrive && targetEl != nil {
			cx, cy := targetEl.Bounds.Center()
			if err := e.waitClickPacing(ctx, runID, tier, cfg, app, frameGen, screenW, screenH, cx, cy, firstNonEmpty(targetEl.Title, cmd.Raw), targetEl); err != nil {
				return err
			}
			return e.driver.Click(ctx, cx, cy, "left", 1)
		}
		return e.driver.PerformAX(ctx, app.PID, cmd.ElementID, "AXPress", "")

	case brain.CmdAXSet:
		return e.driver.PerformAX(ctx, app.PID, cmd.ElementID, "AXSetValue", cmd.Text)

	case brain.CmdClick:
		if err := e.waitClickPacing(ctx, runID, tier, cfg, app, frameGen, screenW, screenH, cmd.X, cmd.Y, cmd.Raw, targetEl); err != nil {
			return err
		}
		return e.driver.Click(ctx, cmd.X, cmd.Y, "left", 1)

	case brain.CmdDoubleClick:
		if err := e.waitClickPacing(ctx, runID, tier, cfg, app, frameGen, screenW, screenH, cmd.X, cmd.Y, cmd.Raw, targetEl); err != nil {
			return err
		}
		return e.driver.Click(ctx, cmd.X, cmd.Y, "left", 2)

	case brain.CmdRightClick:
		if err := e.waitClickPacing(ctx, runID, tier, cfg, app, frameGen, screenW, screenH, cmd.X, cmd.Y, cmd.Raw, targetEl); err != nil {
			return err
		}
		return e.driver.Click(ctx, cmd.X, cmd.Y, "right", 1)

	case brain.CmdType:
		return e.driver.TypeText(ctx, cmd.Text)

	case brain.CmdPress:
		return e.driver.PressKey(ctx, cmd.KeyCombo)

	case brain.CmdScroll:
		return e.driver.Scroll(ctx, cmd.DX, cmd.DY, cmd.X, cmd.Y)

	case brain.CmdOpenApp:
		return e.driver.OpenApp(ctx, cmd.AppName)

	case brain.CmdNoteWrite:
		if vfs := e.VFS(); vfs != nil {
			meta, err := vfs.Write(cmd.NotePath, cmd.Text)
			if err != nil {
				return err
			}
			e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: "note_write", Detail: fmt.Sprintf("已写入加密记忆 %s (v%d)", meta.Path, meta.Version), Status: "executed"})
		}
		return nil

	case brain.CmdNoteAppend:
		if vfs := e.VFS(); vfs != nil {
			meta, err := vfs.Append(cmd.NotePath, cmd.Text)
			if err != nil {
				return err
			}
			e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: "note_append", Detail: fmt.Sprintf("已追加加密记忆 %s (v%d)", meta.Path, meta.Version), Status: "executed"})
		}
		return nil

	case brain.CmdNoteRead:
		if vfs := e.VFS(); vfs != nil {
			content, err := vfs.Read(cmd.NotePath)
			if err != nil {
				return err
			}
			e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: "note_read", Detail: fmt.Sprintf("读取 %s: %s", cmd.NotePath, content), Status: "executed"})
		}
		return nil

	case brain.CmdAnnotate, brain.CmdCircle, brain.CmdArrow, brain.CmdAnswer, brain.CmdSay, brain.CmdDone:
		e.emitStep(StepEvent{RunID: runID, Tier: tier, Action: string(cmd.Type), Detail: cmd.Text, Status: "guide"})
		return nil

	case brain.CmdWait:
		select {
		case <-time.After(time.Duration(cmd.Millis) * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// waitClickPacing implements Skydive's Drive-mode ClickPacing countdown cancel bar.
func (e *Engine) waitClickPacing(ctx context.Context, runID, tier string, cfg config.Config, app native.AppInfo, frameGen uint64, screenW, screenH int, x, y float64, label string, targetEl *native.AXElement) error {
	if cfg.Mode != config.ModeDrive || cfg.ClickPacingMs <= 0 {
		return nil
	}
	durMs := cfg.ClickPacingMs
	if durMs > 3000 {
		durMs = 3000
	}
	pacingID := fmt.Sprintf("pace_%d", time.Now().UnixNano())
	cancelCh := make(chan struct{})
	e.mu.Lock()
	e.cancelPacing = cancelCh
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		if e.cancelPacing == cancelCh {
			e.cancelPacing = nil
		}
		e.mu.Unlock()
	}()

	hl := overlay.Highlight{X: x - 24, Y: y - 24, W: 48, H: 48, Label: label, Kind: "pacing"}
	if targetEl != nil && targetEl.Bounds.W > 0 {
		hl = overlay.Highlight{
			X: targetEl.Bounds.X, Y: targetEl.Bounds.Y, W: targetEl.Bounds.W, H: targetEl.Bounds.H,
			Label: firstNonEmpty(targetEl.Title, label), Kind: "pacing",
		}
	}
	e.emitOverlay(overlay.State{
		Active:     true,
		Mode:       string(cfg.Mode),
		Tier:       tier,
		StatusText: fmt.Sprintf("即将点击 %s（%.1fs 后执行 · Esc 取消）", label, float64(durMs)/1000.0),
		Highlights: []overlay.Highlight{hl},
		CursorX:    x,
		CursorY:    y,
		ShowCursor: true,
		Pacing: &overlay.ClickPacingState{
			ID:         pacingID,
			Label:      label,
			X:          x,
			Y:          y,
			DurationMs: durMs,
		},
	})
	e.emitStep(StepEvent{
		RunID:  runID,
		Tier:   tier,
		Action: "pacing",
		Detail: fmt.Sprintf("点击复核倒计时 %dms: %s", durMs, label),
		Status: "pacing",
	})

	timer := time.NewTimer(time.Duration(durMs) * time.Millisecond)
	defer timer.Stop()

	select {
	case <-timer.C:
		if frameGen > 0 {
			if liveApp, err := e.driver.FrontmostApp(ctx); err == nil {
				if ferr := e.fence.Validate(frameGen, liveApp, screenW, screenH); errors.Is(ferr, safety.ErrStaleDisplayInput) {
					_ = e.driver.ReleaseModifiers(context.Background())
					e.emitStep(StepEvent{RunID: runID, Tier: "safety", Action: "fence", Detail: "倒计时期间前台窗口切换，已取消点击: " + label, Status: "blocked"})
					return ferr
				}
			}
		}
		return nil
	case <-cancelCh:
		_ = e.driver.ReleaseModifiers(context.Background())
		e.emitOverlay(overlay.State{Active: false})
		e.emitStep(StepEvent{RunID: runID, Tier: "safety", Action: "pacing", Detail: "已取消点击复核: " + label, Status: "blocked"})
		return ErrClickPacingCancelled
	case <-ctx.Done():
		_ = e.driver.ReleaseModifiers(context.Background())
		e.emitOverlay(overlay.State{Active: false})
		return ctx.Err()
	}
}

func (e *Engine) showOverlayForCommand(mode config.ExecutionMode, tier string, cmd brain.Command, targetEl *native.AXElement) {
	kind := "target"
	if mode == config.ModeDryRun {
		kind = "dry-run"
	} else if mode == config.ModeGuide || cmd.Type == brain.CmdAnnotate || cmd.Type == brain.CmdCircle || cmd.Type == brain.CmdArrow {
		kind = "guide"
	}

	st := overlay.State{
		Active:     true,
		Mode:       string(mode),
		Tier:       tier,
		StatusText: firstNonEmpty(cmd.Text, cmd.Raw),
	}

	if targetEl != nil && targetEl.Bounds.W > 0 {
		cx, cy := targetEl.Bounds.Center()
		st.Highlights = []overlay.Highlight{{
			X: targetEl.Bounds.X, Y: targetEl.Bounds.Y, W: targetEl.Bounds.W, H: targetEl.Bounds.H,
			Label: firstNonEmpty(targetEl.Title, targetEl.Label, cmd.Raw),
			Kind:  kind,
		}}
		st.CursorX, st.CursorY, st.ShowCursor = cx, cy, true
	} else if cmd.Type == brain.CmdCircle && cmd.Radius > 0 {
		st.Highlights = []overlay.Highlight{{
			X: cmd.X - cmd.Radius, Y: cmd.Y - cmd.Radius, W: cmd.Radius * 2, H: cmd.Radius * 2,
			Label: firstNonEmpty(cmd.Text, cmd.Raw),
			Kind:  kind,
		}}
		st.CursorX, st.CursorY, st.ShowCursor = cmd.X, cmd.Y, true
	} else if cmd.W > 0 && cmd.H > 0 {
		st.Highlights = []overlay.Highlight{{
			X: cmd.X, Y: cmd.Y, W: cmd.W, H: cmd.H,
			Label: firstNonEmpty(cmd.Text, cmd.Raw),
			Kind:  kind,
		}}
		st.CursorX, st.CursorY, st.ShowCursor = cmd.X+cmd.W/2, cmd.Y+cmd.H/2, true
	} else if cmd.X > 0 || cmd.Y > 0 {
		st.Highlights = []overlay.Highlight{{
			X: cmd.X - 24, Y: cmd.Y - 24, W: 48, H: 48,
			Label: cmd.Raw,
			Kind:  kind,
		}}
		st.CursorX, st.CursorY, st.ShowCursor = cmd.X, cmd.Y, true
	}
	e.emitOverlay(st)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
