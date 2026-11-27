//go:build darwin

package server

import (
	"encoding/binary"
	"syscall"
)

// hostMemoryBytes returns the physical RAM of this Mac, or 0 if it cannot be read.
func hostMemoryBytes() uint64 {
	// hw.memsize is a 64-bit integer. syscall.Sysctl drops one trailing NUL
	// byte, so the value is copied into an 8-byte buffer before decoding.
	s, err := syscall.Sysctl("hw.memsize")
	if err != nil || len(s) == 0 {
		return 0
	}
	b := make([]byte, 8)
	copy(b, s)
	return binary.LittleEndian.Uint64(b)
}

// hostOSVersion returns the macOS product version such as "15.1", or "" if it
// cannot be read.
func hostOSVersion() string {
	v, err := syscall.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	return v
}
