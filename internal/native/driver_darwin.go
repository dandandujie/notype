//go:build darwin

package native

// NewDefaultDriver returns the macOS native driver (Swift ScreenCaptureKit + Vision + AX + CGEvent).
func NewDefaultDriver() Driver {
	return NewMacDriver("")
}
