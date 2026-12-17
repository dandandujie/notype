package app

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"notype/internal/agent"
	"notype/internal/brain"
	"notype/internal/config"
	"notype/internal/memory"
	"notype/internal/native"
	"notype/internal/overlay"
	"notype/internal/platform"
	"notype/internal/safety"
	"notype/internal/telemetry"
	"notype/internal/voice"
)

// Typed MyGo events pushed from Go to the React 19 UI and transparent Overlay.
var (
	OverlayEvent = mygo.NewEvent[overlay.State]("notype:overlay")
	StepEvent    = mygo.NewEvent[agent.StepEvent]("notype:step")
	ConfirmEvent = mygo.NewEvent[agent.ConfirmationRequest]("notype:confirm")
	RunDoneEvent = mygo.NewEvent[telemetry.RunRecord]("notype:run_done")
)

// AppState is returned to the UI on mount or refresh.
type AppState struct {
	Platform    string                   `json:"platform"`
	Config      config.Config            `json:"config"`
	Permissions native.PermissionsStatus `json:"permissions"`
	FrontApp    native.AppInfo           `json:"frontApp"`
	Running     bool                     `json:"running"`
	HasJEVKey   bool                     `json:"hasJevKey"`
	HasPlanKey  bool                     `json:"hasPlanKey"`
	RecentRuns  []telemetry.RunRecord    `json:"recentRuns"`
}

// SecretPayload lets the UI save API keys into the OS secure credential store without reading raw keys back.
type SecretPayload struct {
	TypeSafeAPIKey   string `json:"typesafeApiKey"`
	OpenRouterAPIKey string `json:"openrouterApiKey"`
	GeminiAPIKey     string `json:"geminiApiKey"`
	PlannerAPIKey    string `json:"plannerApiKey"`
}

// JEVPingResult reports latency & status of a live TypeSafe JEV health check.
type JEVPingResult struct {
	OK          bool   `json:"ok"`
	Model       string `json:"model"`
	LatencyMs   int64  `json:"latencyMs"`
	InputTokens int    `json:"inputTokens"`
	Message     string `json:"message"`
}

// VoiceResult returns the transcript from local Whisper and optional execution result.
type VoiceResult struct {
	Transcript string               `json:"transcript"`
	Executed   bool                 `json:"executed"`
	Run        *telemetry.RunRecord `json:"run,omitempty"`
}

// Service is bound via mygo.Bind and generates typed TypeScript RPC bindings.
type Service struct {
	cfgMgr     *config.Manager
	driver     native.Driver
	engine     *agent.Engine
	ledger     *telemetry.Ledger
	killSwitch *safety.KillSwitch
}

func NewService(cfgMgr *config.Manager, driver native.Driver, engine *agent.Engine, ledger *telemetry.Ledger) *Service {
	s := &Service{
		cfgMgr: cfgMgr,
		driver: driver,
		engine: engine,
		ledger: ledger,
	}
	s.killSwitch = safety.NewKillSwitch(time.Second, func(reason string) {
		engine.Stop()
	})
	return s
}

func (s *Service) GetState() (AppState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cfg := s.cfgMgr.Get()
	sec := s.cfgMgr.ResolveSecrets()
	perms, _ := s.driver.CheckPermissions(ctx)
	front, _ := s.driver.FrontmostApp(ctx)
	runs, _ := s.ledger.Recent(20)

	return AppState{
		Platform:    platform.DisplayName(cfg.EffectivePlatform()),
		Config:      cfg,
		Permissions: perms,
		FrontApp:    front,
		Running:     s.engine.IsRunning(),
		HasJEVKey:   sec.OpenRouterAPIKey != "" || sec.TypeSafeAPIKey != "" || sec.GeminiAPIKey != "",
		HasPlanKey:  sec.PlannerAPIKey != "" || sec.OpenRouterAPIKey != "",
		RecentRuns:  runs,
	}, nil
}

func (s *Service) RunCommand(prompt string) (telemetry.RunRecord, error) {
	return s.engine.Execute(context.Background(), prompt)
}

func (s *Service) Stop() {
	s.engine.Stop()
}

// RecordEscape feeds double-Esc presses from UI/native listeners into the 1s KillSwitch.
func (s *Service) RecordEscape() bool {
	if s.killSwitch == nil {
		return false
	}
	return s.killSwitch.OnEscape(time.Now())
}

// OnPhysicalInput notifies the engine of physical user mouse/keyboard takeover,
// immediately cancelling queued model actions and releasing held modifier keys.
func (s *Service) OnPhysicalInput(reason string) {
	s.engine.OnPhysicalInput(reason)
}

// CancelClickPacing cancels an active Drive-mode click countdown bar.
func (s *Service) CancelClickPacing() bool {
	return s.engine.CancelClickPacing()
}

// ListMemoryFiles returns metadata for all virtual files in the encrypted local VFS.
func (s *Service) ListMemoryFiles() ([]memory.FileMeta, error) {
	vfs := s.engine.VFS()
	if vfs == nil {
		return nil, nil
	}
	return vfs.List(), nil
}

// ReadMemoryFile reads a virtual file (memory.md, preferences.md, notes.md, apps/<app>.md).
func (s *Service) ReadMemoryFile(path string) (string, error) {
	vfs := s.engine.VFS()
	if vfs == nil {
		return "", fmt.Errorf("memory VFS unavailable")
	}
	return vfs.Read(path)
}

// WriteMemoryFile saves encrypted content to a virtual file in local VFS.
func (s *Service) WriteMemoryFile(path, content string) error {
	vfs := s.engine.VFS()
	if vfs == nil {
		return fmt.Errorf("memory VFS unavailable")
	}
	_, err := vfs.Write(path, content)
	return err
}

// TranscribeAndRun decodes base64 WAV audio, transcribes via local loopback Whisper,
// and optionally dispatches the transcript directly to the 4-tier Skydive engine.
func (s *Service) TranscribeAndRun(wavBase64 string, autoRun bool) (VoiceResult, error) {
	cfg := s.cfgMgr.Get()
	endpoint := strings.TrimSpace(cfg.VoiceWhisperURL)
	if endpoint != "" && !strings.Contains(endpoint, "://") {
		endpoint = "http://" + endpoint
	}
	wavBytes, err := base64.StdEncoding.DecodeString(wavBase64)
	if err != nil {
		return VoiceResult{}, fmt.Errorf("音频解码失败: %w", err)
	}
	client, err := voice.NewLocalWhisperClient(endpoint, cfg.Language)
	if err != nil {
		return VoiceResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	text, err := client.TranscribeWAV(ctx, wavBytes)
	if err != nil {
		return VoiceResult{}, err
	}
	res := VoiceResult{Transcript: strings.TrimSpace(text)}
	if autoRun && res.Transcript != "" {
		rec, err := s.engine.Execute(context.Background(), res.Transcript)
		res.Executed = true
		res.Run = &rec
		return res, err
	}
	return res, nil
}

func (s *Service) ConfirmAction(id string, approved bool) bool {
	return s.engine.ResolveConfirmation(id, approved)
}

func (s *Service) SetMode(mode string) error {
	return s.cfgMgr.SetMode(config.ExecutionMode(mode))
}

func (s *Service) SaveConfig(cfg config.Config) error {
	return s.cfgMgr.Save(cfg)
}

func (s *Service) SaveSecrets(payload SecretPayload) error {
	if payload.TypeSafeAPIKey != "" {
		if err := s.cfgMgr.SaveSecret(config.KeyTypeSafe, payload.TypeSafeAPIKey); err != nil {
			return err
		}
	}
	if payload.OpenRouterAPIKey != "" {
		if err := s.cfgMgr.SaveSecret(config.KeyOpenRouter, payload.OpenRouterAPIKey); err != nil {
			return err
		}
	}
	if payload.GeminiAPIKey != "" {
		if err := s.cfgMgr.SaveSecret(config.KeyGemini, payload.GeminiAPIKey); err != nil {
			return err
		}
	}
	if payload.PlannerAPIKey != "" {
		if err := s.cfgMgr.SaveSecret(config.KeyPlanner, payload.PlannerAPIKey); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) OpenPermissionPane(pane string) error {
	return s.driver.OpenPermissionPane(pane)
}

func (s *Service) TestJEV() JEVPingResult {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	cfg := s.cfgMgr.Get()
	sec := s.cfgMgr.ResolveSecrets()
	client := brain.NewJEVClient(cfg, sec)
	if !client.Enabled() {
		return JEVPingResult{OK: false, Message: "未配置 Gemini / OpenRouter / TypeSafe API Key"}
	}

	resp, latency, err := client.Query(ctx, map[string]any{"text": "User clicked Save button."}, map[string]brain.JEVQuestion{
		"ping": {
			Type:         "noul",
			Instructions: "Did the user click Save?",
		},
	}, "")
	if err != nil {
		clean := safety.Redact(err.Error(), sec.OpenRouterAPIKey, sec.TypeSafeAPIKey, sec.GeminiAPIKey, sec.PlannerAPIKey)
		return JEVPingResult{OK: false, LatencyMs: latency, Message: clean}
	}
	return JEVPingResult{
		OK:          true,
		Model:       resp.Model,
		LatencyMs:   latency,
		InputTokens: resp.Usage.InputTokens,
		Message:     fmt.Sprintf("连通正常 · %s · %dms", resp.Model, latency),
	}
}
