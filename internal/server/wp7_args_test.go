package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"droidyard/internal/emulator"
)

// argsAnswerBody is the JSON of POST /api/device/args, decoded without the
// embedded Device (whose UnmarshalJSON would be promoted and skip Message).
type argsAnswerBody struct {
	ID      string   `json:"id"`
	Args    []string `json:"args"`
	Message string   `json:"message"`
}

func setArgsViaAPI(t *testing.T, m *Manager, id string, args []string) argsAnswerBody {
	t.Helper()
	body := fmt.Sprintf(`{"id":%q,"args":%s}`, id, jsonStrings(args))
	rec := call(t, m, http.MethodPost, "/api/device/args", body, nil)
	wantStatus(t, rec, http.StatusOK)
	var out argsAnswerBody
	decode(t, rec, &out)
	return out
}

// jsonStrings encodes a list of strings, with [] for nil.
func jsonStrings(in []string) string {
	if len(in) == 0 {
		return "[]"
	}
	parts := make([]string, len(in))
	for i, s := range in {
		parts[i] = fmt.Sprintf("%q", s)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func wipeViaAPI(t *testing.T, m *Manager, id string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, m, http.MethodPost, "/api/device/wipe", fmt.Sprintf(`{"id":%q,"confirm":true}`, id), nil)
}

// wipeHeadlessViaAPI wipes with an explicit "window":false.
func wipeHeadlessViaAPI(t *testing.T, m *Manager, id string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, m, http.MethodPost, "/api/device/wipe", fmt.Sprintf(`{"id":%q,"confirm":true,"window":false}`, id), nil)
}

// postJSON posts a raw body to path with a loopback peer and no token.
func postRaw(t *testing.T, m *Manager, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, m, http.MethodPost, path, body, nil)
}

// jsonMarshal encodes v as a JSON string.
func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestArgsRejectedWhenInvalid(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "args-bad")
	cases := []struct {
		name string
		body string
		want string
	}{
		{"denied flag", `{"id":%q,"args":["-qemu","-m","1024"]}`, "not an allowed flag"},
		{"bad value", `{"id":%q,"args":["-gpu","bogus"]}`, "must be one of"},
		{"flag without value", `{"id":%q,"args":["-gpu"]}`, "needs a value"},
		{"args missing", `{"id":%q}`, "args is required"},
		{"too many tokens", `{"id":%q,"args":[` + strings.Repeat(`"-no-audio",`, emulator.MaxExtraArgs) + `"-no-audio"]}`, "limit is 24"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := call(t, m, http.MethodPost, "/api/device/args", fmt.Sprintf(c.body, d.ID), nil)
			wantStatus(t, rec, http.StatusBadRequest)
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("body %s, want it to contain %q", rec.Body.String(), c.want)
			}
		})
	}
	// Nothing was stored by the refused requests.
	if got, _ := deviceByID(m, d.ID); len(got.Args) != 0 {
		t.Errorf("refused args were stored: %v", got.Args)
	}
	wantStatus(t, postRaw(t, m, "/api/device/args", `{"id":"d-nope00","args":[]}`), http.StatusNotFound)
	wantStatus(t, postRaw(t, m, "/api/device/args", `{"args":[]}`), http.StatusBadRequest)
}

func TestArgsSavedAndPersistAcrossReload(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "args-good")
	want := []string{"-gpu", "guest", "-camera-back", "emulated"}
	out := setArgsViaAPI(t, m, d.ID, want)
	if !reflect.DeepEqual(out.Args, want) {
		t.Errorf("answer args %v, want %v", out.Args, want)
	}
	if !strings.Contains(out.Message, "applies at next start") {
		t.Errorf("message %q does not say it applies at next start", out.Message)
	}

	m2, err := New(Options{Root: m.root, SDKRoot: m.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := deviceByID(m2, d.ID)
	if !ok || !reflect.DeepEqual(got.Args, want) {
		t.Errorf("reloaded args %v (present %v), want %v", got.Args, ok, want)
	}
}

func TestEmptyArgsListClears(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "args-clear")
	setArgsViaAPI(t, m, d.ID, []string{"-no-audio"})

	rec := call(t, m, http.MethodPost, "/api/device/args", fmt.Sprintf(`{"id":%q,"args":[]}`, d.ID), nil)
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"args"`) {
		t.Errorf("cleared args still in the JSON: %s", rec.Body.String())
	}
	if got, _ := deviceByID(m, d.ID); got.Args != nil {
		t.Errorf("args after clear: %v", got.Args)
	}
}

func TestArgsChangeWhileRunningKeepsCurrentStart(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "args-live")
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	setArgsViaAPI(t, m, d.ID, []string{"-gpu", "guest"})
	if args := lastEmulatorArgs(t, ctl); strings.Contains(args, "-gpu guest") {
		t.Errorf("the running start got the new args: %q", args)
	}
}

// TestStateWithoutWP7FieldsLoads checks that a state file from before args and
// wipe existed loads with the new fields empty. It also checks that stored args
// which no longer validate are dropped at load, and the device still loads.
func TestStateWithoutWP7FieldsLoads(t *testing.T) {
	root := t.TempDir()
	stored := `{"config":{"maxRunning":2},"devices":[` +
		`{"id":"d-1a2b3c","name":"old","image":"` + testImage + `","profile":"pixel_6","ramMB":2048,"diskGB":6,"port":0,"state":"stopped","error":"","createdAt":"2026-11-22T18:00:00Z"},` +
		`{"id":"d-2b3c4d","name":"good","image":"` + testImage + `","profile":"pixel_6","ramMB":2048,"diskGB":6,"port":0,"state":"stopped","error":"","createdAt":"2026-11-22T18:00:00Z","args":["-gpu","guest"]},` +
		`{"id":"d-3c4d5e","name":"bad","image":"` + testImage + `","profile":"pixel_6","ramMB":2048,"diskGB":6,"port":0,"state":"stopped","error":"","createdAt":"2026-11-22T18:00:00Z","args":["-qemu","-m","1024"],"wipeNext":true}` +
		`]}`
	writeTestFile(t, filepath.Join(root, stateFileName), stored)
	m, err := New(Options{Root: root, SDKRoot: filepath.Join(root, "sdk")})
	if err != nil {
		t.Fatalf("state did not load: %v", err)
	}
	old, _ := deviceByID(m, "d-1a2b3c")
	if old.Args != nil || old.WipeNext {
		t.Errorf("old device: args %v wipeNext %v, want none", old.Args, old.WipeNext)
	}
	good, _ := deviceByID(m, "d-2b3c4d")
	if !reflect.DeepEqual(good.Args, []string{"-gpu", "guest"}) {
		t.Errorf("valid stored args: %v", good.Args)
	}
	bad, ok := deviceByID(m, "d-3c4d5e")
	if !ok || bad.Args != nil {
		t.Errorf("invalid stored args were kept: %v (present %v)", bad.Args, ok)
	}
	if !bad.WipeNext {
		t.Errorf("wipeNext was lost when the args were dropped")
	}
}

func TestOmittedFieldsAreNotWritten(t *testing.T) {
	out, err := jsonMarshal(Device{ID: "d-1", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `"args"`) || strings.Contains(out, `"wipeNext"`) {
		t.Errorf("empty new fields are written: %s", out)
	}
}

func TestLaunchPassesArgsAndWipeThenClearsWipe(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "launch-wipe")
	setArgsViaAPI(t, m, d.ID, []string{"-gpu", "guest"})

	// On a stopped device the wipe endpoint is also the start.
	rec := wipeViaAPI(t, m, d.ID)
	wantStatus(t, rec, http.StatusOK)
	first := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	args := lastEmulatorArgs(t, ctl)
	if !strings.HasSuffix(args, "-gpu guest -wipe-data") {
		t.Errorf("wipe start args %q, want extra args then -wipe-data", args)
	}
	if first.WipeNext {
		t.Errorf("wipeNext still set after a successful start: %+v", first)
	}
	m2, err := New(Options{Root: m.root, SDKRoot: m.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := deviceByID(m2, d.ID); got.WipeNext {
		t.Errorf("wipeNext not persisted as cleared: %+v", got)
	}

	// Stop, then a plain run: the args stay, the wipe does not come back.
	postID(t, m, "/api/device/stop", d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	args = lastEmulatorArgs(t, ctl)
	if !strings.Contains(args, "-gpu guest") || strings.Contains(args, "-wipe-data") {
		t.Errorf("plain run args %q, want -gpu guest and no -wipe-data", args)
	}
}

// A wipe with no window field starts a window, like run does.
func TestWipeStoppedDeviceStartsItWithWipe(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "wipe-stopped")
	rec := wipeViaAPI(t, m, d.ID)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	if answer.State != DeviceStarting || !answer.Window {
		t.Errorf("answer %+v, want starting in window mode", answer)
	}
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if !got.Window {
		t.Errorf("wiped device without window field reports window false: %+v", got)
	}
	args := lastEmulatorArgs(t, ctl)
	if !strings.HasSuffix(args, "-wipe-data") || strings.Contains(args, "-no-window") {
		t.Errorf("args %q, want -wipe-data and no -no-window", args)
	}
}

// An explicit window:false starts a stopped device headless.
func TestWipeStoppedDeviceWithWindowFalseStartsHeadless(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "wipe-stopped-headless")
	rec := wipeHeadlessViaAPI(t, m, d.ID)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	if answer.State != DeviceStarting || answer.Window {
		t.Errorf("answer %+v, want starting headless", answer)
	}
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if got.Window {
		t.Errorf("wipe with window false reports window true: %+v", got)
	}
	args := lastEmulatorArgs(t, ctl)
	if !strings.HasSuffix(args, "-wipe-data") || !strings.Contains(args, "-no-window") {
		t.Errorf("args %q, want -no-window and -wipe-data", args)
	}
}

func TestWipeRunningDeviceRestartsItWithWipe(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "wipe-running")
	runViaAPI(t, m, d.ID)
	old := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	rec := wipeViaAPI(t, m, d.ID)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	if answer.State != DeviceStopping || !answer.WipeNext {
		t.Errorf("wipe answer %+v, want stopping with wipeNext true", answer)
	}

	got := waitFor(t, m, d.ID, 20*time.Second, func(x Device) bool {
		return x.State == DeviceRunning && x.PID != 0 && x.PID != old.PID
	})
	waitGone(t, old.PID)
	if got.WipeNext {
		t.Errorf("wipeNext still set after the restart started: %+v", got)
	}
	if !got.Window {
		t.Errorf("wiped running device restarted without window field is headless: %+v", got)
	}
	if args := lastEmulatorArgs(t, ctl); !strings.HasSuffix(args, "-wipe-data") || strings.Contains(args, "-no-window") {
		t.Errorf("restart args %q, want -wipe-data and no -no-window", args)
	}
}

// An explicit window:false on a running windowed device restarts it headless:
// the window mode of the previous run is not kept.
func TestWipeRunningDeviceWithWindowFalseRestartsHeadless(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "wipe-running-headless")
	runWindowedViaAPI(t, m, d.ID)
	old := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning && x.Window })

	wantStatus(t, wipeHeadlessViaAPI(t, m, d.ID), http.StatusOK)
	got := waitFor(t, m, d.ID, 20*time.Second, func(x Device) bool {
		return x.State == DeviceRunning && x.PID != 0 && x.PID != old.PID
	})
	waitGone(t, old.PID)
	if got.Window {
		t.Errorf("wipe with window false restarted with a window: %+v", got)
	}
	if args := lastEmulatorArgs(t, ctl); !strings.HasSuffix(args, "-wipe-data") || !strings.Contains(args, "-no-window") {
		t.Errorf("restart args %q, want -no-window and -wipe-data", args)
	}
}

func TestWipeWithoutConfirmIsRefused(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "wipe-noconfirm")
	wantStatus(t, postRaw(t, m, "/api/device/wipe", fmt.Sprintf(`{"id":%q}`, d.ID)), http.StatusBadRequest)
	wantStatus(t, postRaw(t, m, "/api/device/wipe", fmt.Sprintf(`{"id":%q,"confirm":false}`, d.ID)), http.StatusBadRequest)
	wantStatus(t, postRaw(t, m, "/api/device/wipe", `{"confirm":true}`), http.StatusBadRequest)
	if got, _ := deviceByID(m, d.ID); got.WipeNext || got.State != DeviceStopped {
		t.Errorf("refused wipe changed the device: %+v", got)
	}
}

// TestFailedStartKeepsWipe makes the emulator program missing, so the start
// fails before anything launches. The wipe must still be pending afterwards.
func TestFailedStartKeepsWipe(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "wipe-fails")
	emu := filepath.Join(m.emu.SDKRoot, "emulator", "emulator")
	if err := os.Remove(emu); err != nil {
		t.Fatal(err)
	}
	rec := wipeViaAPI(t, m, d.ID)
	if rec.Code == http.StatusOK {
		t.Fatalf("wipe with no emulator answered 200: %s", rec.Body.String())
	}
	got, _ := deviceByID(m, d.ID)
	if !got.WipeNext || got.State != DeviceStopped {
		t.Errorf("after failed start: %+v, want wipeNext true and stopped", got)
	}

	// Put the emulator back. The next start erases the data and clears the flag.
	writeExec(t, emu, strings.ReplaceAll(fakeEmulatorScript, "@CTL@", ctl))
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if args := lastEmulatorArgs(t, ctl); !strings.HasSuffix(args, "-wipe-data") {
		t.Errorf("later start args %q, want -wipe-data", args)
	}
	if got, _ := deviceByID(m, d.ID); got.WipeNext {
		t.Errorf("wipeNext not cleared by the successful start: %+v", got)
	}
}

func TestNewRoutesNeedTheAccessToken(t *testing.T) {
	m, _ := newProtected(t)
	for _, pattern := range []string{"POST /api/device/args", "POST /api/device/wipe"} {
		found := false
		for _, rt := range m.routeList() {
			if rt.pattern == pattern {
				found = true
			}
		}
		if !found {
			t.Errorf("%s is not in routeList", pattern)
		}
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/device/args", `{"id":"d-1","args":[]}`, nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/device/wipe", `{"id":"d-1","confirm":true}`, nil), http.StatusUnauthorized)
}
