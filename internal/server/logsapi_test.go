package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// addDevice adds a device record and returns the path of its log file.
func addDevice(t *testing.T, m *Manager, id, name string) string {
	t.Helper()
	m.mu.Lock()
	m.devices = append(m.devices, Device{ID: id, Name: name, State: DeviceStopped})
	m.mu.Unlock()
	path, err := m.prepareLog(name)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// numbered returns n lines: "line 1" to "line n", each with a newline.
func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func wantText(t *testing.T, rec *httptest.ResponseRecorder, body, want string) {
	t.Helper()
	if got := body; got != want {
		t.Errorf("body:\n got %q\nwant %q", got, want)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type: got %q", ct)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("X-Content-Type-Options: got %q, want nosniff", nosniff)
	}
}

func TestDeviceLogReturnsTail(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	writeTestFile(t, path, numbered(10))

	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=3", "", nil)
	wantStatus(t, rec, http.StatusOK)
	wantText(t, rec, rec.Body.String(), "line 8\nline 9\nline 10\n")
}

func TestDeviceLogDefaultIs200Lines(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	writeTestFile(t, path, numbered(250))

	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111", "", nil)
	wantStatus(t, rec, http.StatusOK)
	lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
	if len(lines) != 200 || lines[0] != "line 51" || lines[199] != "line 250" {
		t.Errorf("default: got %d lines from %q to %q, want 200 from line 51 to line 250",
			len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestDeviceLogClampsLinesToMaximum(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	writeTestFile(t, path, numbered(2500))

	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=5000", "", nil)
	wantStatus(t, rec, http.StatusOK)
	lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
	if len(lines) != maxLogLines || lines[0] != "line 501" {
		t.Errorf("clamp: got %d lines from %q, want %d from line 501", len(lines), lines[0], maxLogLines)
	}
}

func TestDeviceLogHugeLinesValueIsClamped(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	writeTestFile(t, path, numbered(2500))

	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=99999999999999999999999", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if n := strings.Count(rec.Body.String(), "\n"); n != maxLogLines {
		t.Errorf("got %d lines, want %d", n, maxLogLines)
	}
}

func TestLogLinesRejectsBadValues(t *testing.T) {
	m := newTestManager(t)
	addDevice(t, m, "d-aaa111", "pixel")
	for _, v := range []string{"0", "-3", "abc", "1.5", "2%20"} {
		rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines="+url.QueryEscape(v), "", nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("lines=%q: status %d, want 400", v, rec.Code)
		}
	}
}

func TestDeviceLogUnknownIDIs404(t *testing.T) {
	m := newTestManager(t)
	addDevice(t, m, "d-aaa111", "pixel")
	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-nope00", "", nil)
	wantStatus(t, rec, http.StatusNotFound)
	if !strings.Contains(rec.Body.String(), `"error"`) {
		t.Errorf("404 body is not the error shape: %q", rec.Body.String())
	}
}

func TestDeviceLogIsLookedUpByIDNotName(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	writeTestFile(t, path, numbered(3))
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/log?id=pixel", "", nil), http.StatusNotFound)
}

func TestDeviceLogRefusesPathTricksInID(t *testing.T) {
	m := newTestManager(t)
	addDevice(t, m, "d-aaa111", "pixel")
	// A file outside the logs folder that a traversal would reach.
	writeTestFile(t, filepath.Join(m.root, "secret.log"), "secret\n")
	for _, id := range []string{"../secret", "../../etc/passwd", "../logs/pixel", "/etc/passwd", "pixel.log"} {
		rec := call(t, m, http.MethodGet, "/api/device/log?id="+url.QueryEscape(id), "", nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("id %q: status %d, want 404", id, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("id %q leaked file content", id)
		}
	}
}

func TestDeviceLogMissingIDIs400(t *testing.T) {
	m := newTestManager(t)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/log", "", nil), http.StatusBadRequest)
}

func TestDeviceNeverRanHasEmptyLog(t *testing.T) {
	m := newTestManager(t)
	addDevice(t, m, "d-aaa111", "pixel") // no log file yet
	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111", "", nil)
	wantStatus(t, rec, http.StatusOK)
	wantText(t, rec, rec.Body.String(), "")
}

func TestDeviceLogRejectsOtherMethods(t *testing.T) {
	m := newTestManager(t)
	addDevice(t, m, "d-aaa111", "pixel")
	rec := call(t, m, http.MethodPost, "/api/device/log?id=d-aaa111", "", nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status %d, want 405", rec.Code)
	}
}

func TestTailOfFileLargerThanBound(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	// Each line is 13 bytes, so 100000 lines is about 1.3 MB, past the 1 MB bound.
	var b strings.Builder
	for i := range 100000 {
		fmt.Fprintf(&b, "line %07d\n", i)
	}
	writeTestFile(t, path, b.String())

	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=3", "", nil)
	wantStatus(t, rec, http.StatusOK)
	wantText(t, rec, rec.Body.String(), "line 0099997\nline 0099998\nline 0099999\n")

	rec = call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=2000", "", nil)
	lines := strings.Split(strings.TrimSuffix(rec.Body.String(), "\n"), "\n")
	if len(lines) != 2000 || lines[0] != "line 0098000" || lines[1999] != "line 0099999" {
		t.Errorf("2000 lines: got %d, from %q to %q", len(lines), lines[0], lines[len(lines)-1])
	}
}

func TestTailDropsPartialFirstLineAtWindowStart(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	// A line longer than the bound: the window starts inside it, so the
	// fragment must not be returned.
	writeTestFile(t, path, strings.Repeat("x", 2<<20)+"\ntail\n")
	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=2", "", nil)
	wantStatus(t, rec, http.StatusOK)
	wantText(t, rec, rec.Body.String(), "tail\n")
}

func TestTailStripsNULAndForcesUTF8(t *testing.T) {
	m := newTestManager(t)
	path := addDevice(t, m, "d-aaa111", "pixel")
	writeTestFile(t, path, "ok\x00one\nbad\xff\xfeline\n")
	rec := call(t, m, http.MethodGet, "/api/device/log?id=d-aaa111&lines=10", "", nil)
	wantStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	if strings.ContainsRune(body, 0) {
		t.Errorf("body still has a NUL byte: %q", body)
	}
	if !utf8.ValidString(body) {
		t.Errorf("body is not valid UTF-8: %q", body)
	}
	if want := "okone\nbad\uFFFDline\n"; body != want {
		t.Errorf("body: got %q, want %q", body, want)
	}
}

func TestServerLogReturnsTail(t *testing.T) {
	m := newTestManager(t)
	writeTestFile(t, filepath.Join(m.root, serverLogName), numbered(5))
	rec := call(t, m, http.MethodGet, "/api/server/log?lines=2", "", nil)
	wantStatus(t, rec, http.StatusOK)
	wantText(t, rec, rec.Body.String(), "line 4\nline 5\n")
}

func TestServerLogMissingIsEmpty(t *testing.T) {
	m := newTestManager(t) // the server was not started by `droidyard start`
	rec := call(t, m, http.MethodGet, "/api/server/log", "", nil)
	wantStatus(t, rec, http.StatusOK)
	wantText(t, rec, rec.Body.String(), "")
}

func TestServerLogRejectsBadLinesAndOtherMethods(t *testing.T) {
	m := newTestManager(t)
	wantStatus(t, call(t, m, http.MethodGet, "/api/server/log?lines=0", "", nil), http.StatusBadRequest)
	if rec := call(t, m, http.MethodPost, "/api/server/log", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status %d, want 405", rec.Code)
	}
}

func TestLastLines(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"last two of three", "a\nb\nc\n", 2, "b\nc\n"},
		{"no final newline", "a\nb\nc", 2, "b\nc"},
		{"exactly all", "a\nb\nc\n", 3, "a\nb\nc\n"},
		{"more than all", "a\nb\nc\n", 9, "a\nb\nc\n"},
		{"one line", "a\nb\nc\n", 1, "c\n"},
		{"empty", "", 5, ""},
		{"empty line at end", "a\n\n", 1, "\n"},
		{"only newlines", "\n\n", 1, "\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := string(lastLines([]byte(tc.in), tc.n)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTailFileMissingIsNotAnError(t *testing.T) {
	out, err := tailFile(filepath.Join(t.TempDir(), "nope.log"), 10)
	if err != nil || out != nil {
		t.Errorf("got %q, %v; want nothing and no error", out, err)
	}
}
