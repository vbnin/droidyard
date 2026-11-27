//go:build !darwin

package server

// hostMemoryBytes is only implemented on macOS. Elsewhere it returns 0, and the
// config default falls back to its minimum.
func hostMemoryBytes() uint64 {
	return 0
}

// hostOSVersion is only implemented on macOS. Elsewhere it returns "".
func hostOSVersion() string {
	return ""
}
