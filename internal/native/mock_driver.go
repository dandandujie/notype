package native

import (
	"context"
	"fmt"
	"sync"
)

// MockDriver is a deterministic in-memory Driver for unit and integration tests.
type MockDriver struct {
	mu                sync.Mutex
	Permissions       PermissionsStatus
	App               AppInfo
	Frame             ScreenFrame
	SecondaryDisplays []DisplayFrame
	Elements          []AXElement
	Actions           []string
}

func NewMockDriver() *MockDriver {
	return &MockDriver{
		Permissions: PermissionsStatus{ScreenRecording: true, Accessibility: true, Microphone: true},
		App:         AppInfo{Name: "Safari", BundleID: "com.apple.Safari", PID: 1234},
		Frame: ScreenFrame{
			Width:       1440,
			Height:      900,
			ImageWidth:  1280,
			ImageHeight: 800,
			Scale:       2.0,
			Hash:        "mock-frame-1",
			Changed:     true,
			JPEGBASE64:  "/9j/4AAQSkZJRgABAQAAAQABAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q==",
		},
		Elements: []AXElement{
			{ID: "el_1", Role: "AXButton", Title: "Export", Enabled: true, Bounds: Bounds{X: 1200, Y: 48, W: 80, H: 32}, Actions: []string{"AXPress"}},
			{ID: "el_2", Role: "AXTextField", Title: "Search", Label: "Search field", Enabled: true, Bounds: Bounds{X: 400, Y: 48, W: 360, H: 32}, Actions: []string{"AXPress", "AXConfirm"}},
			{ID: "el_3", Role: "AXButton", Title: "Send Email", Enabled: true, Bounds: Bounds{X: 1100, Y: 780, W: 110, H: 36}, Actions: []string{"AXPress"}},
			{ID: "el_4", Role: "AXSecureTextField", Title: "Password", Secure: true, Enabled: true, Bounds: Bounds{X: 500, Y: 400, W: 240, H: 32}},
		},
	}
}

func (m *MockDriver) CheckPermissions(context.Context) (PermissionsStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Permissions, nil
}

func (m *MockDriver) OpenPermissionPane(pane string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, "open_pane:"+pane)
	return nil
}

func (m *MockDriver) FrontmostApp(context.Context) (AppInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.App, nil
}

func (m *MockDriver) CaptureFrame(context.Context, int) (ScreenFrame, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.Frame, nil
}

func (m *MockDriver) CaptureDisplays(context.Context, int, int) ([]DisplayFrame, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []DisplayFrame{
		{DisplayID: "1", Name: "Primary", Primary: true, OriginX: 0, OriginY: 0, Frame: m.Frame},
	}
	out = append(out, m.SecondaryDisplays...)
	return out, nil
}

func (m *MockDriver) InspectAX(context.Context, int, int) ([]AXElement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]AXElement(nil), m.Elements...), nil
}

func (m *MockDriver) InspectOCR(context.Context, int) ([]AXElement, error) {
	return []AXElement{
		{ID: "ocr_1", Source: "ocr", Role: "OCRText", Title: "Share Link", Enabled: true, Bounds: Bounds{X: 980, Y: 48, W: 90, H: 28}},
	}, nil
}

func (m *MockDriver) PerformAX(_ context.Context, pid int, elementID, action, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, fmt.Sprintf("ax:%d:%s:%s:%s", pid, elementID, action, value))
	return nil
}

func (m *MockDriver) Click(_ context.Context, x, y float64, button string, clicks int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, fmt.Sprintf("click:%.0f,%.0f:%s:%d", x, y, button, clicks))
	return nil
}

func (m *MockDriver) TypeText(_ context.Context, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, "type:"+text)
	return nil
}

func (m *MockDriver) PressKey(_ context.Context, combo string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, "press:"+combo)
	return nil
}

func (m *MockDriver) Scroll(_ context.Context, dx, dy int, x, y float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, fmt.Sprintf("scroll:%d,%d@%.0f,%.0f", dx, dy, x, y))
	return nil
}

func (m *MockDriver) OpenApp(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, "open_app:"+name)
	return nil
}

func (m *MockDriver) ReleaseModifiers(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Actions = append(m.Actions, "release_modifiers")
	return nil
}

func (m *MockDriver) Close() error { return nil }

func (m *MockDriver) RecordedActions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.Actions...)
}
