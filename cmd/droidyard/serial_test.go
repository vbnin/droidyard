package main

import (
	"strings"
	"testing"
)

// serialList is the device list a serial test answers with: one device with a
// saved serial, in the given state.
func serialList(state string) opsRoute {
	return answer(map[string]any{"devices": []map[string]any{
		{"id": testID, "name": "pixel", "state": state, "serial": "DYABCDEF1234"},
	}})
}

func TestSerialShowsTheSavedSerialWhileStopped(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/devices": serialList("stopped"),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "serial", "pixel")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Serial for pixel: DYABCDEF1234") || strings.Contains(out, "Reported") {
		t.Errorf("stdout = %q", out)
	}
	if n := len(s.sent("GET /api/device/info")); n != 0 {
		t.Errorf("a stopped device was asked for its info %d times", n)
	}
}

func TestSerialShowsTheReportedSerialWhileRunning(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/devices": serialList("running"),
		"GET /api/device/info": answer(map[string]any{
			"serial": "DYABCDEF1234", "reportedSerial": "EMULATOR37X3X10X0",
		}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "serial", "pixel")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Serial for pixel: DYABCDEF1234") ||
		!strings.Contains(out, "Reported by the running device: EMULATOR37X3X10X0") {
		t.Errorf("stdout = %q", out)
	}
	reqs := s.sent("GET /api/device/info")
	if len(reqs) != 1 || reqs[0].Query != "id="+testID {
		t.Errorf("info requests = %+v, want one for %s", reqs, testID)
	}
}

func TestSerialSetSendsTheIDAndTheValue(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/serial": answer(map[string]any{
			"id": testID, "name": "pixel", "serial": "DYNEW1234567",
			"message": "saved; applies at next start",
		}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "serial", "pixel", "DYNEW1234567")
	expectCode(t, code, 0, errOut)
	body := jsonBodyOf(t, s, "POST /api/device/serial")
	if body["id"] != testID || body["serial"] != "DYNEW1234567" {
		t.Errorf("body sent = %v", body)
	}
	if !strings.Contains(out, "DYNEW1234567") || !strings.Contains(out, "applies at next start") {
		t.Errorf("stdout = %q", out)
	}

	code, _, errOut = runCLI(t, "", "--addr", s.URL, "serial", "pixel", "random")
	expectCode(t, code, 0, errOut)
	if got := jsonBodyOf(t, s, "POST /api/device/serial")["serial"]; got != "random" {
		t.Errorf("random sent as %v, want the word random", got)
	}
}

func TestSerialRefusesBadUsageBeforeAnyRequest(t *testing.T) {
	s := newOpsServer(t, opsRoutes(nil))
	before := s.total()
	for _, args := range [][]string{
		{"serial"},
		{"serial", "pixel", ""},
		{"serial", "pixel", "ABCDEF", "extra"},
	} {
		code, _, errOut := runCLI(t, "", append([]string{"--addr", s.URL}, args...)...)
		expectCode(t, code, 2, errOut)
	}
	if s.total() != before {
		t.Errorf("refused serial commands sent requests")
	}
}
