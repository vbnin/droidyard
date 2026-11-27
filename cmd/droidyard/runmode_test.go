package main

import (
	"strings"
	"testing"
)

// runRoutes is the fake server for the run tests: one stopped device and a
// run endpoint that accepts any body.
func runRoutes() map[string]route {
	return map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{
			{"id": "d-1", "name": "pixel", "state": "stopped"},
		}}),
		"POST /api/device/run": reply(200, map[string]any{}),
	}
}

func TestRunDefaultsToWindow(t *testing.T) {
	f := newFakeAPI(t, runRoutes())
	code, out, errOut := api(t, f, "run", "pixel")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/run", "window"); got != true {
		t.Errorf("run sent window %v, want true", got)
	}
	if !strings.Contains(out, "Starting pixel (d-1) in a window.") {
		t.Errorf("run output = %q", out)
	}
}

func TestRunHeadlessFlag(t *testing.T) {
	f := newFakeAPI(t, runRoutes())
	code, out, errOut := api(t, f, "run", "pixel", "--headless")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/run", "window"); got != false {
		t.Errorf("run --headless sent window %v, want false", got)
	}
	if !strings.Contains(out, "Starting pixel (d-1) in headless mode.") {
		t.Errorf("run --headless output = %q", out)
	}
}

func TestRunWindowFlagIsNoOp(t *testing.T) {
	f := newFakeAPI(t, runRoutes())
	code, _, errOut := api(t, f, "run", "pixel", "--window")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/run", "window"); got != true {
		t.Errorf("run --window sent window %v, want true", got)
	}
}

func TestRunWindowAndHeadlessIsUsageError(t *testing.T) {
	f := newFakeAPI(t, runRoutes())
	for _, args := range [][]string{
		{"run", "pixel", "--window", "--headless"},
		{"run", "pixel", "--headless", "--window"},
	} {
		code, _, errOut := api(t, f, args...)
		if code != 2 {
			t.Errorf("%v exit = %d, want 2 (stderr %q)", args, code, errOut)
		}
		if !strings.Contains(errOut, "cannot be used together") {
			t.Errorf("%v stderr = %q, want the conflict message", args, errOut)
		}
	}
	if got := f.count("POST /api/device/run"); got != 0 {
		t.Errorf("run calls after usage errors = %d, want 0", got)
	}
}
