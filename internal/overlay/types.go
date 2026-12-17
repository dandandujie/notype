package overlay

// Highlight represents a box or ring drawn over a desktop UI target.
type Highlight struct {
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	Label      string  `json:"label,omitempty"`
	Kind       string  `json:"kind"` // "target", "guide", "dry-run", "risk", "pacing"
	Confidence float64 `json:"confidence,omitempty"`
}

// ClickPacingState drives the Skydive-style countdown cancel bar before real Drive clicks.
type ClickPacingState struct {
	ID         string  `json:"id"`
	Label      string  `json:"label"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	DurationMs int     `json:"durationMs"`
}

// State is emitted over MyGo IPC to the transparent full-screen /overlay window.
type State struct {
	Active     bool              `json:"active"`
	Mode       string            `json:"mode"`
	Tier       string            `json:"tier,omitempty"`
	StatusText string            `json:"statusText,omitempty"`
	Highlights []Highlight       `json:"highlights,omitempty"`
	CursorX    float64           `json:"cursorX,omitempty"`
	CursorY    float64           `json:"cursorY,omitempty"`
	ShowCursor bool              `json:"showCursor"`
	Pacing     *ClickPacingState `json:"pacing,omitempty"`
}
