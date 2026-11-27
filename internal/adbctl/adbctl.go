// Package adbctl controls one Android device through adb. It does not import
// the emulator package: callers pass in a Runner, which emulator.Env satisfies.
package adbctl

import "context"

// Runner runs adb. A non-empty serial selects the device with -s. It returns
// stdout. On failure the error carries adb's output.
type Runner interface {
	Run(ctx context.Context, serial string, args ...string) (string, error)
}

// Client drives one device.
type Client struct {
	R      Runner
	Serial string
}

// New returns a Client for the device with the given serial.
func New(r Runner, serial string) *Client {
	return &Client{R: r, Serial: serial}
}
