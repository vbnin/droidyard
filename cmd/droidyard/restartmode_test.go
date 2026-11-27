package main

import (
	"strings"
	"testing"
)

// modeRoutes is the fake server for the restart and wipe mode tests: one
// stopped device, and endpoints that accept any body.
func modeRoutes() map[string]route {
	return map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{
			{"id": "d-1", "name": "pixel", "state": "stopped"},
		}}),
		"POST /api/device/restart": reply(200, map[string]any{}),
		"POST /api/device/wipe":    reply(200, map[string]any{"id": "d-1", "name": "pixel", "state": "starting"}),
	}
}

func TestRestartDeviceDefaultsToWindow(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	code, out, errOut := api(t, f, "restart", "pixel")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/restart", "window"); got != true {
		t.Errorf("restart without flags sent window %v, want true", got)
	}
	if !strings.Contains(out, "in window mode") {
		t.Errorf("restart output = %q, want window mode", out)
	}
}

func TestRestartHeadlessFlag(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	code, out, errOut := api(t, f, "restart", "pixel", "--headless")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/restart", "window"); got != false {
		t.Errorf("restart --headless sent window %v, want false", got)
	}
	if !strings.Contains(out, "in headless mode") {
		t.Errorf("restart --headless output = %q, want headless mode", out)
	}
}

func TestRestartWindowFlagIsNoOp(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	code, _, errOut := api(t, f, "restart", "pixel", "--window")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/restart", "window"); got != true {
		t.Errorf("restart --window sent window %v, want true", got)
	}
}

func TestRestartWindowAndHeadlessIsUsageError(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	for _, args := range [][]string{
		{"restart", "pixel", "--window", "--headless"},
		{"restart", "pixel", "--headless", "--window"},
	} {
		code, _, errOut := api(t, f, args...)
		if code != 2 {
			t.Errorf("%v exit = %d, want 2 (stderr %q)", args, code, errOut)
		}
		if !strings.Contains(errOut, "cannot be used together") {
			t.Errorf("%v stderr = %q, want the conflict message", args, errOut)
		}
	}
	if got := f.count("POST /api/device/restart"); got != 0 {
		t.Errorf("restart calls after usage errors = %d, want 0", got)
	}
}

// --headless without a device is refused before any request: it would
// otherwise read as a server restart.
func TestRestartHeadlessWithoutDeviceIsUsageError(t *testing.T) {
	code, _, errOut := runCLI(t, "", "restart", "--headless")
	if code != 2 {
		t.Errorf("restart --headless exit = %d, want 2 (stderr %q)", code, errOut)
	}
	if !strings.Contains(errOut, "need a device") {
		t.Errorf("restart --headless stderr = %q, want the device hint", errOut)
	}
}

func TestWipeDefaultsToWindow(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	code, _, errOut := api(t, f, "wipe", "pixel", "--yes")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/wipe", "window"); got != true {
		t.Errorf("wipe sent window %v, want true", got)
	}
	if got := bodyField(t, f, "POST /api/device/wipe", "confirm"); got != true {
		t.Errorf("wipe sent confirm %v, want true", got)
	}
}

func TestWipeWindowFlagIsNoOp(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	code, _, errOut := api(t, f, "wipe", "pixel", "--yes", "--window")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/wipe", "window"); got != true {
		t.Errorf("wipe --window sent window %v, want true", got)
	}
}

func TestWipeHeadlessFlag(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	code, _, errOut := api(t, f, "wipe", "pixel", "--yes", "--headless")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/wipe", "window"); got != false {
		t.Errorf("wipe --headless sent window %v, want false", got)
	}
}

func TestWipeWindowAndHeadlessIsUsageError(t *testing.T) {
	f := newFakeAPI(t, modeRoutes())
	for _, args := range [][]string{
		{"wipe", "pixel", "--yes", "--window", "--headless"},
		{"wipe", "pixel", "--yes", "--headless", "--window"},
	} {
		code, _, errOut := api(t, f, args...)
		if code != 2 {
			t.Errorf("%v exit = %d, want 2 (stderr %q)", args, code, errOut)
		}
		if !strings.Contains(errOut, "cannot be used together") {
			t.Errorf("%v stderr = %q, want the conflict message", args, errOut)
		}
	}
	if got := f.count("POST /api/device/wipe"); got != 0 {
		t.Errorf("wipe calls after usage errors = %d, want 0", got)
	}
}
