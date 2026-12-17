package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"notype/internal/platform"
)

// ExecutionMode controls how NoType acts on the desktop.
type ExecutionMode string

const (
	ModeDryRun     ExecutionMode = "dry-run"    // Plan & highlight on overlay, inject nothing.
	ModeBackground ExecutionMode = "background" // Act via OS Accessibility without moving cursor.
	ModeDrive      ExecutionMode = "drive"      // Real mouse & keyboard input.
	ModeGuide      ExecutionMode = "guide"      // Circle, point, and explain on overlay; never click.
)

// JEVProvider selects which endpoint serves Tier 1 System One decisions (JEV / Gemini Decision 2).
type JEVProvider string

const (
	JEVProviderOpenRouter JEVProvider = "openrouter" // OpenRouter Decisions API (typesafe/jev-1.14 or google/gemini-decision-2)
	JEVProviderGemini     JEVProvider = "gemini"     // Direct Google AI Studio Decisions API (gemini-decision-2, free tier available)
	JEVProviderTypeSafe   JEVProvider = "typesafe"   // Direct TypeSafe SystemOne API (jev-latest)
	JEVProviderDisabled   JEVProvider = "disabled"   // Skip Tier 1 fast lane; use heuristic + planner
)

// SecretStore abstracts OS keychain/credential storage (mygo.Secrets in app, memory in tests).
type SecretStore interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// Config holds non-secret user preferences persisted as JSON.
type Config struct {
	Platform          string            `json:"platform,omitempty"` // "macos", "windows", "linux" (empty = auto)
	Mode              ExecutionMode     `json:"mode"`
	TalkShortcut      string            `json:"talkShortcut"`
	JEVProvider       JEVProvider       `json:"jevProvider"`
	JEVModel          string            `json:"jevModel"`
	JEVBaseURL        string            `json:"jevBaseUrl"`
	JEVRiskThreshold  float64           `json:"jevRiskThreshold"`
	JEVBoxThreshold   float64           `json:"jevBoxThreshold"`
	PlannerProvider   string            `json:"plannerProvider"` // "openrouter", "openai", "gemini", "qwen", "ollama", "anthropic"
	PlannerModel      string            `json:"plannerModel"`
	PlannerBaseURL    string            `json:"plannerBaseUrl"`
	VoiceWhisperURL   string            `json:"voiceWhisperUrl,omitempty"` // Optional local Whisper loopback endpoint
	Language          string            `json:"language"`                  // ISO 639-1, e.g. "zh", "en", "auto"
	ExcludedBundleIDs []string          `json:"excludedBundleIds"`
	AppNotes          map[string]string `json:"appNotes"`
	PrivateCapture    bool              `json:"privateCapture"` // Black out pixels outside active app bounds before sending frames
	MultiDisplay      bool              `json:"multiDisplay"`   // Stitch active display full-res + secondary display thumbnails (Skydive MultiDisplayComposition)
	ClickPacingMs     int               `json:"clickPacingMs"`  // Countdown cancel window (ms) before real Drive clicks (0 = off, default 800)
	ConfirmRisky      bool              `json:"confirmRisky"`
	MaxStepsPerRun    int               `json:"maxStepsPerRun"`
}

// EffectivePlatform returns the active OS target (config override or runtime.GOOS).
func (c Config) EffectivePlatform() platform.OS {
	if c.Platform != "" {
		return platform.Normalize(c.Platform)
	}
	return platform.Current()
}

// DefaultConfig returns fast, low-cost, safe defaults aligned with Skydive for the current OS.
func DefaultConfig() Config {
	cur := platform.Current()
	return Config{
		Platform:          string(cur),
		Mode:              ModeBackground,
		TalkShortcut:      platform.DefaultTalkShortcut(cur),
		JEVProvider:       JEVProviderOpenRouter,
		JEVModel:          "typesafe/jev-1.14",
		JEVBaseURL:        "https://openrouter.ai/api/v1/decisions",
		JEVRiskThreshold:  0.55,
		JEVBoxThreshold:   0.60,
		PlannerProvider:   "openrouter",
		PlannerModel:      "google/gemini-2.5-flash-lite",
		PlannerBaseURL:    "https://openrouter.ai/api/v1/chat/completions",
		Language:          "zh",
		ExcludedBundleIDs: platform.DefaultExcludedApps(cur),
		AppNotes:          map[string]string{},
		MultiDisplay:      true,
		ClickPacingMs:     800,
		ConfirmRisky:      true,
		MaxStepsPerRun:    12,
	}
}

// Secrets holds resolved API keys (never written to config.json).
type Secrets struct {
	TypeSafeAPIKey   string `json:"typesafeApiKey,omitempty"`
	OpenRouterAPIKey string `json:"openrouterApiKey,omitempty"`
	GeminiAPIKey     string `json:"geminiApiKey,omitempty"`
	PlannerAPIKey    string `json:"plannerApiKey,omitempty"`
}

const (
	KeyTypeSafe   = "typesafe_api_key"
	KeyOpenRouter = "openrouter_api_key"
	KeyGemini     = "gemini_api_key"
	KeyPlanner    = "planner_api_key"
)

// Manager manages config.json and SecretStore safely across goroutines.
type Manager struct {
	mu      sync.RWMutex
	path    string
	cfg     Config
	secrets SecretStore
}

// NewManager loads or initializes config at path.
func NewManager(configDir string, secrets SecretStore) (*Manager, error) {
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return nil, err
	}
	p := filepath.Join(configDir, "config.json")
	cfg := DefaultConfig()
	if data, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			cfg = DefaultConfig()
		}
	}
	if cfg.Platform == "" {
		cfg.Platform = string(platform.Current())
	}
	if cfg.AppNotes == nil {
		cfg.AppNotes = map[string]string{}
	}
	if cfg.MaxStepsPerRun <= 0 {
		cfg.MaxStepsPerRun = 12
	}
	if cfg.JEVRiskThreshold <= 0 {
		cfg.JEVRiskThreshold = 0.55
	}
	if cfg.JEVBoxThreshold <= 0 {
		cfg.JEVBoxThreshold = 0.60
	}
	return &Manager{
		path:    p,
		cfg:     cfg,
		secrets: secrets,
	}, nil
}

func (m *Manager) Get() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := m.cfg
	out.ExcludedBundleIDs = append([]string(nil), m.cfg.ExcludedBundleIDs...)
	out.AppNotes = make(map[string]string, len(m.cfg.AppNotes))
	for k, v := range m.cfg.AppNotes {
		out.AppNotes[k] = v
	}
	return out
}

func (m *Manager) Save(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.Platform == "" {
		cfg.Platform = string(platform.Current())
	}
	if cfg.AppNotes == nil {
		cfg.AppNotes = map[string]string{}
	}
	if cfg.MaxStepsPerRun <= 0 {
		cfg.MaxStepsPerRun = 12
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(m.path, data, 0o600); err != nil {
		return err
	}
	m.cfg = cfg
	return nil
}

func (m *Manager) SetMode(mode ExecutionMode) error {
	cfg := m.Get()
	cfg.Mode = mode
	return m.Save(cfg)
}

func (m *Manager) ResolveSecrets() Secrets {
	get := func(secretKey, envVar string) string {
		if m.secrets != nil {
			if v, err := m.secrets.Get(secretKey); err == nil && v != "" {
				return v
			}
		}
		return os.Getenv(envVar)
	}
	return Secrets{
		TypeSafeAPIKey:   get(KeyTypeSafe, "TYPESAFE_API_KEY"),
		OpenRouterAPIKey: get(KeyOpenRouter, "OPENROUTER_API_KEY"),
		GeminiAPIKey:     get(KeyGemini, "GEMINI_API_KEY"),
		PlannerAPIKey:    get(KeyPlanner, "NOTYPE_PLANNER_API_KEY"),
	}
}

func (m *Manager) SaveSecret(key, value string) error {
	if m.secrets == nil {
		return errors.New("secret store unavailable")
	}
	if value == "" {
		return m.secrets.Delete(key)
	}
	return m.secrets.Set(key, value)
}

// MemorySecretStore is an in-memory SecretStore for tests.
type MemorySecretStore struct {
	mu   sync.RWMutex
	data map[string]string
}

func NewMemorySecretStore() *MemorySecretStore {
	return &MemorySecretStore{data: map[string]string{}}
}

func (s *MemorySecretStore) Get(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.data[key], nil
}

func (s *MemorySecretStore) Set(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[key] = value
	return nil
}

func (s *MemorySecretStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, key)
	return nil
}
