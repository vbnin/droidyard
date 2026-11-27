package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeConsole records every call the routes make on one console connection.
// err is returned by each call. With hang set, each call blocks until Close,
// as a console that never answers would.
type fakeConsole struct {
	mu        sync.Mutex
	calls     []string
	err       error
	names     []string // SnapshotList answer
	hang      bool
	closeCh   chan struct{}
	closeOnce sync.Once
}

func newFakeConsole() *fakeConsole {
	return &fakeConsole{closeCh: make(chan struct{})}
}

// record appends one call and returns the configured error.
func (f *fakeConsole) record(call string) error {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	err, hang := f.err, f.hang
	f.mu.Unlock()
	if hang {
		<-f.closeCh
		return errors.New("emuconsole: read reply: use of closed network connection")
	}
	return err
}

func (f *fakeConsole) Battery(level int, ac bool, status string) error {
	return f.record(fmt.Sprintf("Battery(%d,%v,%s)", level, ac, status))
}

func (f *fakeConsole) GeoFix(lon, lat float64) error {
	return f.record(fmt.Sprintf("GeoFix(%v,%v)", lon, lat))
}

func (f *fakeConsole) NetworkSpeed(s string) error { return f.record("NetworkSpeed(" + s + ")") }
func (f *fakeConsole) NetworkDelay(s string) error { return f.record("NetworkDelay(" + s + ")") }
func (f *fakeConsole) Call(n string) error         { return f.record("Call(" + n + ")") }
func (f *fakeConsole) HangUp(n string) error       { return f.record("HangUp(" + n + ")") }
func (f *fakeConsole) Rotate() error               { return f.record("Rotate") }

func (f *fakeConsole) SMS(n, text string) error {
	return f.record("SMS(" + n + "," + text + ")")
}

func (f *fakeConsole) SnapshotSave(name string) error {
	return f.record("SnapshotSave(" + name + ")")
}

func (f *fakeConsole) SnapshotLoad(name string) error {
	return f.record("SnapshotLoad(" + name + ")")
}

func (f *fakeConsole) SnapshotDelete(name string) error {
	return f.record("SnapshotDelete(" + name + ")")
}

func (f *fakeConsole) SnapshotList() ([]string, error) {
	if err := f.record("SnapshotList"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.names, nil
}

// Close records "close" and unblocks a hanging call. It may be called twice.
func (f *fakeConsole) Close() error {
	f.mu.Lock()
	f.calls = append(f.calls, "close")
	f.mu.Unlock()
	f.closeOnce.Do(func() { close(f.closeCh) })
	return nil
}

// got returns a copy of the calls so far.
func (f *fakeConsole) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// fakeDial stands in for Manager.consoleDial. It records the port of each dial
// and hands out conn, or err when it is set.
type fakeDial struct {
	mu    sync.Mutex
	ports []int
	err   error
	conn  *fakeConsole
}

func (fd *fakeDial) count() int {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	return len(fd.ports)
}

// consoleManager returns a Manager with a running device (d-run001, port 5554),
// a stopped one (d-off001) and a fake console behind them.
func consoleManager(t *testing.T) (*Manager, *fakeConsole, *fakeDial) {
	t.Helper()
	m := newTestManager(t)
	fc := newFakeConsole()
	fd := &fakeDial{conn: fc}
	m.consoleDial = func(ctx context.Context, d Device) (consoleConn, error) {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		fd.ports = append(fd.ports, d.Port)
		if fd.err != nil {
			return nil, fd.err
		}
		return fd.conn, nil
	}
	m.devices = []Device{
		{ID: "d-run001", Name: "pixel", State: DeviceRunning, Port: 5554},
		{ID: "d-off001", Name: "stopped", State: DeviceStopped, Port: 5556},
	}
	return m, fc, fd
}

// wantCalls fails the test unless the console saw exactly want.
func wantCalls(t *testing.T, fc *fakeConsole, want ...string) {
	t.Helper()
	if got := fc.got(); !reflect.DeepEqual(got, want) {
		t.Errorf("console calls = %q, want %q", got, want)
	}
}

// wantNoDial fails the test when the routes dialed the console.
func wantNoDial(t *testing.T, fd *fakeDial) {
	t.Helper()
	if n := fd.count(); n != 0 {
		t.Errorf("console was dialed %d times, want 0", n)
	}
}

func TestDeviceOpsConsoleRoutesAreListed(t *testing.T) {
	m, _, _ := consoleManager(t)
	want := []string{"POST /api/device/console", "GET /api/device/snapshots", "POST /api/device/snapshot"}
	listed := make(map[string]bool)
	for _, rt := range m.routeList() {
		listed[rt.pattern] = true
	}
	for _, p := range want {
		if !listed[p] {
			t.Errorf("%s is not in routeList", p)
		}
	}
}

func TestDeviceOpsConsoleOpsCallTheConsole(t *testing.T) {
	long140 := strings.Repeat("a", 140)
	cases := []struct {
		name, body, want string
	}{
		{"battery", `{"id":"d-run001","op":"battery","level":85,"ac":true,"status":"charging"}`,
			"Battery(85,true,charging)"},
		{"battery unplugged", `{"id":"d-run001","op":"battery","level":0,"ac":false,"status":"unknown"}`,
			"Battery(0,false,unknown)"},
		{"geo", `{"id":"d-run001","op":"geo","lon":2.35,"lat":48.85}`, "GeoFix(2.35,48.85)"},
		{"geo limits", `{"id":"d-run001","op":"geo","lon":-180,"lat":-90}`, "GeoFix(-180,-90)"},
		{"network-speed", `{"id":"d-run001","op":"network-speed","speed":"lte"}`, "NetworkSpeed(lte)"},
		{"network-delay", `{"id":"d-run001","op":"network-delay","delay":"gprs"}`, "NetworkDelay(gprs)"},
		{"call", `{"id":"d-run001","op":"call","number":"+15550100123"}`, "Call(+15550100123)"},
		{"hangup", `{"id":"d-run001","op":"hangup","number":"5551234"}`, "HangUp(5551234)"},
		{"sms", `{"id":"d-run001","op":"sms","number":"5551234","text":"hello world"}`,
			"SMS(5551234,hello world)"},
		{"sms 140 bytes", `{"id":"d-run001","op":"sms","number":"5551234","text":"` + long140 + `"}`,
			"SMS(5551234," + long140 + ")"},
		{"rotate", `{"id":"d-run001","op":"rotate"}`, "Rotate"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, fc, fd := consoleManager(t)
			rec := call(t, m, http.MethodPost, "/api/device/console", c.body, nil)
			wantStatus(t, rec, http.StatusOK)
			var ok map[string]bool
			decode(t, rec, &ok)
			if !ok["ok"] {
				t.Errorf("answer = %s, want {\"ok\":true}", rec.Body.String())
			}
			wantCalls(t, fc, c.want, "close")
			if !reflect.DeepEqual(fd.ports, []int{5554}) {
				t.Errorf("dialed ports %v, want [5554]", fd.ports)
			}
		})
	}
}

func TestDeviceOpsConsoleBadValuesDoNotDial(t *testing.T) {
	bodies := []string{
		`{"id":"d-run001"}`,
		`{"id":"d-run001","op":"reboot"}`,
		`{"id":"d-run001","op":"Battery","level":50,"ac":true,"status":"full"}`,
		`{"id":"d-run001","op":"battery","ac":true,"status":"full"}`,
		`{"id":"d-run001","op":"battery","level":50,"status":"full"}`,
		`{"id":"d-run001","op":"battery","level":101,"ac":true,"status":"full"}`,
		`{"id":"d-run001","op":"battery","level":-1,"ac":true,"status":"full"}`,
		`{"id":"d-run001","op":"battery","level":50,"ac":true,"status":"broken"}`,
		`{"id":"d-run001","op":"geo","lat":10}`,
		`{"id":"d-run001","op":"geo","lon":181,"lat":10}`,
		`{"id":"d-run001","op":"geo","lon":10,"lat":-90.5}`,
		`{"id":"d-run001","op":"geo","lon":"east","lat":10}`,
		`{"id":"d-run001","op":"network-speed","speed":"3g"}`,
		`{"id":"d-run001","op":"network-delay","delay":"5g"}`,
		`{"id":"d-run001","op":"call","number":"12"}`,
		`{"id":"d-run001","op":"call","number":"12a4567"}`,
		`{"id":"d-run001","op":"call","number":"+"}`,
		`{"id":"d-run001","op":"hangup","number":""}`,
		`{"id":"d-run001","op":"sms","number":"5551234","text":""}`,
		`{"id":"d-run001","op":"sms","number":"5551234","text":"line\nbreak"}`,
		`{"id":"d-run001","op":"sms","number":"5551234","text":"café"}`,
		`{"id":"d-run001","op":"sms","number":"x","text":"hi"}`,
		`{"id":"d-run001","op":"sms","number":"5551234","text":"` + strings.Repeat("a", 141) + `"}`,
	}
	for _, body := range bodies {
		m, fc, fd := consoleManager(t)
		rec := call(t, m, http.MethodPost, "/api/device/console", body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", body, rec.Code, rec.Body.String())
		}
		wantNoDial(t, fd)
		wantCalls(t, fc)
	}
}

func TestDeviceOpsConsoleStateIs404And409(t *testing.T) {
	m, fc, fd := consoleManager(t)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/console",
		`{"id":"d-nope","op":"rotate"}`, nil), http.StatusNotFound)
	rec := call(t, m, http.MethodPost, "/api/device/console", `{"id":"d-off001","op":"rotate"}`, nil)
	wantStatus(t, rec, http.StatusConflict)
	if msg := errorText(t, rec.Body.Bytes()); msg != "device is not running" {
		t.Errorf("409 message %q, want %q", msg, "device is not running")
	}
	rec = call(t, m, http.MethodPost, "/api/device/console", `{"op":"rotate"}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	if msg := errorText(t, rec.Body.Bytes()); msg != "id is required" {
		t.Errorf("400 message %q, want %q", msg, "id is required")
	}
	wantNoDial(t, fd)
	wantCalls(t, fc)
}

func TestDeviceOpsConsoleDialFailureIs502(t *testing.T) {
	m, fc, fd := consoleManager(t)
	fd.err = errors.New("connect 127.0.0.1:5554: connection refused")
	rec := call(t, m, http.MethodPost, "/api/device/console",
		`{"id":"d-run001","op":"battery","level":50,"ac":true,"status":"full"}`, nil)
	wantStatus(t, rec, http.StatusBadGateway)
	if msg := errorText(t, rec.Body.Bytes()); !strings.Contains(msg, "connection refused") {
		t.Errorf("502 message %q does not carry the dial error", msg)
	}
	if n := fd.count(); n != 1 {
		t.Errorf("console was dialed %d times, want 1", n)
	}
	wantCalls(t, fc)
}

// The default dial reads the token from the emulator's HOME. The token file is
// missing here, so the dial fails before any connection is made.
func TestDeviceOpsConsoleDefaultDialReadsTheEmulatorToken(t *testing.T) {
	m, _, _ := consoleManager(t)
	m.consoleDial = nil
	rec := call(t, m, http.MethodPost, "/api/device/console",
		`{"id":"d-run001","op":"rotate"}`, nil)
	wantStatus(t, rec, http.StatusBadGateway)
	want := filepath.Join(m.emu.Home, ".emulator_console_auth_token")
	if msg := errorText(t, rec.Body.Bytes()); !strings.Contains(msg, want) {
		t.Errorf("502 message %q does not name the token file %q", msg, want)
	}
}

func TestDeviceOpsConsoleKOIs502(t *testing.T) {
	m, fc, _ := consoleManager(t)
	fc.err = errors.New("emuconsole: KO: unknown command")
	rec := call(t, m, http.MethodPost, "/api/device/console",
		`{"id":"d-run001","op":"battery","level":50,"ac":true,"status":"full"}`, nil)
	wantStatus(t, rec, http.StatusBadGateway)
	if msg := errorText(t, rec.Body.Bytes()); !strings.Contains(msg, "KO: unknown command") {
		t.Errorf("502 message %q does not carry the KO text", msg)
	}
	wantCalls(t, fc, "Battery(50,true,full)", "close")
}

// A console that never answers is cut off at consoleTimeout: the connection is
// closed and the request answers 502.
func TestDeviceOpsConsoleTimeoutIs502(t *testing.T) {
	old := consoleTimeout
	consoleTimeout = 100 * time.Millisecond
	t.Cleanup(func() { consoleTimeout = old })

	m, fc, _ := consoleManager(t)
	fc.hang = true
	start := time.Now()
	rec := call(t, m, http.MethodPost, "/api/device/console", `{"id":"d-run001","op":"rotate"}`, nil)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("request took %v, want about %v", elapsed, consoleTimeout)
	}
	wantStatus(t, rec, http.StatusBadGateway)
	if msg := errorText(t, rec.Body.Bytes()); !strings.Contains(msg, "did not answer") {
		t.Errorf("502 message %q does not say the console timed out", msg)
	}
	got := fc.got()
	if len(got) == 0 || got[len(got)-1] != "close" {
		t.Errorf("console calls = %q, want the connection closed last", got)
	}
}

func TestDeviceOpsConsoleBodyCapIs413(t *testing.T) {
	m, fc, fd := consoleManager(t)
	body := `{"id":"d-run001","op":"sms","number":"5551234","text":"` + strings.Repeat("a", opJSONBody) + `"}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/console", body, nil), http.StatusRequestEntityTooLarge)
	wantNoDial(t, fd)
	wantCalls(t, fc)
}

func TestDeviceOpsSnapshotActionsCallTheConsole(t *testing.T) {
	long40 := strings.Repeat("z", 40)
	cases := []struct {
		action, name, want string
	}{
		{"save", "boot_1-a", "SnapshotSave(boot_1-a)"},
		{"load", "clean", "SnapshotLoad(clean)"},
		{"delete", long40, "SnapshotDelete(" + long40 + ")"},
	}
	for _, c := range cases {
		t.Run(c.action, func(t *testing.T) {
			m, fc, fd := consoleManager(t)
			body := fmt.Sprintf(`{"id":"d-run001","action":%q,"name":%q}`, c.action, c.name)
			rec := call(t, m, http.MethodPost, "/api/device/snapshot", body, nil)
			wantStatus(t, rec, http.StatusOK)
			var ok map[string]bool
			decode(t, rec, &ok)
			if !ok["ok"] {
				t.Errorf("answer = %s, want {\"ok\":true}", rec.Body.String())
			}
			wantCalls(t, fc, c.want, "close")
			if !reflect.DeepEqual(fd.ports, []int{5554}) {
				t.Errorf("dialed ports %v, want [5554]", fd.ports)
			}
		})
	}
}

func TestDeviceOpsSnapshotBadValuesDoNotDial(t *testing.T) {
	bodies := []string{
		`{"id":"d-run001","name":"boot"}`,
		`{"id":"d-run001","action":"restore","name":"boot"}`,
		`{"id":"d-run001","action":"save"}`,
		`{"id":"d-run001","action":"save","name":""}`,
		`{"id":"d-run001","action":"save","name":"has space"}`,
		`{"id":"d-run001","action":"save","name":"a/b"}`,
		`{"id":"d-run001","action":"save","name":"` + strings.Repeat("a", 41) + `"}`,
	}
	for _, body := range bodies {
		m, fc, fd := consoleManager(t)
		rec := call(t, m, http.MethodPost, "/api/device/snapshot", body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", body, rec.Code, rec.Body.String())
		}
		wantNoDial(t, fd)
		wantCalls(t, fc)
	}
}

func TestDeviceOpsSnapshotStateAndFailures(t *testing.T) {
	m, fc, fd := consoleManager(t)
	save := `{"id":%q,"action":"save","name":"boot"}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/snapshot", fmt.Sprintf(save, "d-nope"), nil), http.StatusNotFound)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/snapshot", fmt.Sprintf(save, "d-off001"), nil), http.StatusConflict)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/snapshot", `{"action":"save","name":"boot"}`, nil), http.StatusBadRequest)
	wantNoDial(t, fd)

	fc.err = errors.New("emuconsole: KO: snapshot not found")
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/snapshot", fmt.Sprintf(save, "d-run001"), nil), http.StatusBadGateway)
	wantCalls(t, fc, "SnapshotSave(boot)", "close")
}

func TestDeviceOpsSnapshotListPassesNamesThrough(t *testing.T) {
	m, fc, _ := consoleManager(t)
	fc.names = []string{"boot", "clean"}
	rec := call(t, m, http.MethodGet, "/api/device/snapshots?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var v struct {
		Snapshots []string `json:"snapshots"`
	}
	decode(t, rec, &v)
	if want := []string{"boot", "clean"}; !reflect.DeepEqual(v.Snapshots, want) {
		t.Errorf("snapshots = %q, want %q", v.Snapshots, want)
	}
	wantCalls(t, fc, "SnapshotList", "close")
}

func TestDeviceOpsSnapshotListEmptyIsAnArray(t *testing.T) {
	m, _, _ := consoleManager(t)
	rec := call(t, m, http.MethodGet, "/api/device/snapshots?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"snapshots":[]`) {
		t.Errorf("answer = %s, want an empty array", rec.Body.String())
	}
}

func TestDeviceOpsSnapshotListStateAndFailures(t *testing.T) {
	m, fc, fd := consoleManager(t)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/snapshots", "", nil), http.StatusBadRequest)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/snapshots?id=d-nope", "", nil), http.StatusNotFound)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/snapshots?id=d-off001", "", nil), http.StatusConflict)
	wantNoDial(t, fd)

	fd.err = errors.New("connect 127.0.0.1:5554: connection refused")
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/snapshots?id=d-run001", "", nil), http.StatusBadGateway)
	fd.err = nil
	fc.err = errors.New("read reply: EOF")
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/snapshots?id=d-run001", "", nil), http.StatusBadGateway)
	wantCalls(t, fc, "SnapshotList", "close")
}
