package main

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

// cloneAnswer is the 202 the server gives for a batch of clones.
func cloneAnswer(names ...string) opsRoute {
	return func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeTestJSON(w, http.StatusAccepted, map[string]any{"batch": "b1", "names": names, "count": len(names)})
	}
}

func TestCloneSendsTheBatchAndPrintsNames(t *testing.T) {
	s := newOpsServer(t, map[string]opsRoute{
		"POST /api/device/batch": cloneAnswer("pixel-2", "pixel-3"),
	})
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "clone", "pixel", "--name", "pixel-$AUTONUM", "--count", "2")
	expectCode(t, code, 0, errOut)
	want := map[string]any{"mode": "clone", "source": "pixel", "nameTemplate": "pixel-$AUTONUM", "count": float64(2), "randomSerial": true}
	if got := jsonBodyOf(t, s, "POST /api/device/batch"); !reflect.DeepEqual(got, want) {
		t.Errorf("body sent = %v, want %v", got, want)
	}
	if out != "Cloning 2 device(s) from pixel: pixel-2, pixel-3. Check progress with: droidyard list\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestCloneDefaultsToOneCopyWithBlankTemplate(t *testing.T) {
	s := newOpsServer(t, map[string]opsRoute{
		"POST /api/device/batch": cloneAnswer("pixel-1"),
	})
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "clone", "pixel")
	expectCode(t, code, 0, errOut)
	want := map[string]any{"mode": "clone", "source": "pixel", "nameTemplate": "", "count": float64(1), "randomSerial": true}
	if got := jsonBodyOf(t, s, "POST /api/device/batch"); !reflect.DeepEqual(got, want) {
		t.Errorf("body sent = %v, want %v", got, want)
	}
}

func TestCloneKeepSerialSendsRandomSerialFalse(t *testing.T) {
	s := newOpsServer(t, map[string]opsRoute{
		"POST /api/device/batch": cloneAnswer("pixel-1"),
	})
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "clone", "pixel", "--keep-serial")
	expectCode(t, code, 0, errOut)
	want := map[string]any{"mode": "clone", "source": "pixel", "nameTemplate": "", "count": float64(1), "randomSerial": false}
	if got := jsonBodyOf(t, s, "POST /api/device/batch"); !reflect.DeepEqual(got, want) {
		t.Errorf("body sent = %v, want %v", got, want)
	}
}

func TestCloneRefusesCountOutsideRangeBeforeAnyRequest(t *testing.T) {
	s := newOpsServer(t, map[string]opsRoute{})
	for _, count := range []string{"0", "21"} {
		code, _, errOut := runCLI(t, "", "--addr", s.URL, "clone", "pixel", "--count", count)
		expectCode(t, code, 2, errOut)
		if !strings.Contains(errOut, "--count must be from 1 to 20") {
			t.Errorf("stderr for count %s = %q", count, errOut)
		}
	}
	if n := s.total(); n != 0 {
		t.Errorf("out-of-range clone sent %d requests, want 0", n)
	}
}

func TestCloneNeedsExactlyOneSource(t *testing.T) {
	s := newOpsServer(t, map[string]opsRoute{})
	for _, args := range [][]string{{"clone"}, {"clone", "pixel", "extra"}} {
		code, _, errOut := runCLI(t, "", append([]string{"--addr", s.URL}, args...)...)
		expectCode(t, code, 2, errOut)
	}
	if n := s.total(); n != 0 {
		t.Errorf("clone without one source sent %d requests, want 0", n)
	}
}

func TestCloneServerErrorIsPrinted(t *testing.T) {
	msg := `device "pixel" is running; stop it before cloning`
	s := newOpsServer(t, map[string]opsRoute{
		"POST /api/device/batch": func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeTestJSON(w, http.StatusConflict, map[string]string{"error": msg})
		},
	})
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "clone", "pixel")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, msg) {
		t.Errorf("stderr = %q, want the server's message", errOut)
	}
	if out != "" {
		t.Errorf("stdout = %q, want nothing", out)
	}
}

func TestCloneAutoEnrollSendsTheProfile(t *testing.T) {
	s := newOpsServer(t, map[string]opsRoute{
		"POST /api/device/batch": cloneAnswer("pixel-1"),
	})
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "clone", "pixel", "--auto-enroll", "Corp")
	expectCode(t, code, 0, errOut)
	want := map[string]any{"mode": "clone", "source": "pixel", "nameTemplate": "", "count": float64(1), "randomSerial": true, "autoEnroll": "Corp"}
	if got := jsonBodyOf(t, s, "POST /api/device/batch"); !reflect.DeepEqual(got, want) {
		t.Errorf("body sent = %v, want %v", got, want)
	}
}
