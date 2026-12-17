package native

import "context"

// Bounds represents a rectangle in logical screen points (top-left origin).
type Bounds struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

// Center returns the midpoint of the bounding box.
func (b Bounds) Center() (float64, float64) {
	return b.X + b.W/2, b.Y + b.H/2
}

// AppInfo identifies a running macOS application.
type AppInfo struct {
	Name     string `json:"name"`
	BundleID string `json:"bundleId"`
	PID      int    `json:"pid"`
}

// ScreenFrame holds a downscaled, timestamped screen capture.
type ScreenFrame struct {
	Width       int     `json:"width"`       // Logical screen width in points
	Height      int     `json:"height"`      // Logical screen height in points
	ImageWidth  int     `json:"imageWidth"`  // Encoded JPEG width in pixels
	ImageHeight int     `json:"imageHeight"` // Encoded JPEG height in pixels
	Scale       float64 `json:"scale"`       // Backing scale factor (e.g. 2.0 on Retina)
	Hash        string  `json:"hash"`        // Content hash for change-gating
	Changed     bool    `json:"changed"`     // True if hash differs from previous capture
	JPEGBASE64  string  `json:"jpegBase64"`  // Base64-encoded JPEG bytes
	CapturedMs  int64   `json:"capturedMs"`
}

// DisplayFrame pairs a ScreenFrame with its physical display geometry for MultiDisplayComposition.
type DisplayFrame struct {
	DisplayID string      `json:"displayId"`
	Name      string      `json:"name"`
	Primary   bool        `json:"primary"`
	OriginX   int         `json:"originX"`
	OriginY   int         `json:"originY"`
	Frame     ScreenFrame `json:"frame"`
}

// MultiDisplayCapturer is an optional Driver capability for capturing active + secondary displays.
type MultiDisplayCapturer interface {
	CaptureDisplays(ctx context.Context, primaryMaxDim, secondaryMaxDim int) ([]DisplayFrame, error)
}

// AXElement represents an interactive UI control from macOS Accessibility or Apple Vision OCR.
type AXElement struct {
	ID       string   `json:"id"`                 // Stable per-snapshot ID, e.g. "el_12" or "ocr_4"
	Source   string   `json:"source,omitempty"`   // "ax" or "ocr"
	Role     string   `json:"role"`               // AXButton, AXTextField, OCRText, etc.
	Title    string   `json:"title,omitempty"`    // Visible title / OCR text
	Label    string   `json:"label,omitempty"`    // Accessibility description / help
	Value    string   `json:"value,omitempty"`    // Current value (redacted for secure fields)
	Secure   bool     `json:"secure,omitempty"`   // True for password fields
	Enabled  bool     `json:"enabled"`
	Bounds   Bounds   `json:"bounds"`
	Actions  []string `json:"actions,omitempty"`
}

// PermissionsStatus reports macOS TCC permission grants.
type PermissionsStatus struct {
	ScreenRecording bool `json:"screenRecording"`
	Accessibility   bool `json:"accessibility"`
	Microphone      bool `json:"microphone"`
}

// Driver abstracts all macOS desktop observation and actuation primitives.
type Driver interface {
	CheckPermissions(ctx context.Context) (PermissionsStatus, error)
	OpenPermissionPane(pane string) error
	FrontmostApp(ctx context.Context) (AppInfo, error)
	CaptureFrame(ctx context.Context, maxDim int) (ScreenFrame, error)
	InspectAX(ctx context.Context, pid int, maxElements int) ([]AXElement, error)
	InspectOCR(ctx context.Context, maxElements int) ([]AXElement, error)
	PerformAX(ctx context.Context, pid int, elementID string, action string, value string) error
	Click(ctx context.Context, x, y float64, button string, clicks int) error
	TypeText(ctx context.Context, text string) error
	PressKey(ctx context.Context, combo string) error
	Scroll(ctx context.Context, dx, dy int, x, y float64) error
	OpenApp(ctx context.Context, name string) error
	ReleaseModifiers(ctx context.Context) error
	Close() error
}
