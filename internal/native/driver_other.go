//go:build !darwin && !windows && !linux

package native

// NewDefaultDriver falls back to MockDriver on unsupported targets.
func NewDefaultDriver() Driver {
	return NewMockDriver()
}
