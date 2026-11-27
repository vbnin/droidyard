package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"droidyard/internal/adbctl"
	"droidyard/internal/relay"
)

// fakeRelay is a relayControl that never opens a socket. startErr makes Start
// fail, as a bind failure would.
type fakeRelay struct {
	mu       sync.Mutex
	startErr error
	addr     string
	running  bool
	stats    relay.Stats
}

func (f *fakeRelay) Start(addr string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.addr = addr
	f.running = true
	return nil
}

func (f *fakeRelay) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.running = false
	return nil
}

func (f *fakeRelay) Addr() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addr
}

func (f *fakeRelay) Stats() relay.Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

func (f *fakeRelay) isRunning() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

// relayHarness hands out fakeRelays and keeps every one it made.
type relayHarness struct {
	mu       sync.Mutex
	startErr error
	made     []*fakeRelay
}

// install makes m use the harness for every relay it creates.
func (h *relayHarness) install(m *Manager) {
	m.newRelay = func() relayControl {
		h.mu.Lock()
		defer h.mu.Unlock()
		r := &fakeRelay{startErr: h.startErr}
		h.made = append(h.made, r)
		return r
	}
}

// last returns the newest relay, or nil when none was made.
func (h *relayHarness) last() *fakeRelay {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.made) == 0 {
		return nil
	}
	return h.made[len(h.made)-1]
}

// running counts the relays that are running now.
func (h *relayHarness) running() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.made {
		if r.isRunning() {
			n++
		}
	}
	return n
}

// relayManager returns a Manager with a running device d-run001 (port 5554),
// a stopped device d-off001, a fake adb and a relay harness. The relay port is
// the default, whatever the environment says.
func relayManager(t *testing.T) (*Manager, *fakeADB, *relayHarness) {
	t.Helper()
	t.Setenv(envRelayPort, "")
	m := newTestManager(t)
	fake := &fakeADB{}
	m.adbRunner = func(Device) adbctl.Runner { return fake }
	h := &relayHarness{}
	h.install(m)
	m.devices = []Device{
		{ID: "d-run001", Name: "pixel", State: DeviceRunning, Port: 5554},
		{ID: "d-off001", Name: "stopped", State: DeviceStopped},
	}
	return m, fake, h
}

// postRelay sends one body to the relay route and returns the recorder.
func postRelay(t *testing.T, m *Manager, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/device/relay", strings.NewReader(body))
	rec := httptest.NewRecorder()
	m.handleDeviceRelay(rec, req)
	return rec
}

// deviceFlag reads the IPv4Relay flag and ProxyStale of one device.
func deviceFlag(t *testing.T, m *Manager, id string) (relayOn, stale bool) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	if i < 0 {
		t.Fatalf("no device %s", id)
	}
	return m.devices[i].IPv4Relay, m.devices[i].ProxyStale
}

// setDevice replaces the record of one device by id.
func setDevice(m *Manager, d Device) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := indexOf(m.devices, d.ID); i >= 0 {
		m.devices[i] = d
	}
}

const (
	relaySetArg   = "shell settings put global http_proxy '10.0.2.2:18899'"
	relayClearArg = "shell settings put global http_proxy ':0'"
)

func TestRelayEnableSetsProxyAndStartsRelay(t *testing.T) {
	m, fake, h := relayManager(t)
	rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var got relayAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := (relayAnswer{OK: true, Enabled: true, Port: 18899}); got != want {
		t.Errorf("answer = %+v, want %+v", got, want)
	}
	if !strings.Contains(fake.joined(), relaySetArg) {
		t.Errorf("adb calls = %q, want %q", fake.joined(), relaySetArg)
	}
	r := h.last()
	if r == nil || !r.isRunning() || r.Addr() != "127.0.0.1:18899" {
		t.Errorf("relay = %+v, want one running on 127.0.0.1:18899", r)
	}
	if on, _ := deviceFlag(t, m, "d-run001"); !on {
		t.Error("the device flag is not set")
	}
	entries := m.activity.list()
	if len(entries) == 0 || entries[0].kind != actDeviceRelay || entries[0].status != activitySuccess {
		t.Errorf("activity = %+v, want a successful %s entry", entries, actDeviceRelay)
	}
}

func TestRelayDisableClearsProxyAndStopsRelay(t *testing.T) {
	m, fake, h := relayManager(t)
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable: status %d", rec.Code)
	}
	rec := postRelay(t, m, `{"id":"d-run001","enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: status = %d, body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(fake.joined(), relayClearArg) {
		t.Errorf("adb calls = %q, want %q", fake.joined(), relayClearArg)
	}
	if on, _ := deviceFlag(t, m, "d-run001"); on {
		t.Error("the device flag is still set")
	}
	if h.running() != 0 {
		t.Error("the relay still runs after the last device turned it off")
	}
}

func TestRelayBindFailureIs502AndChangesNothing(t *testing.T) {
	m, fake, h := relayManager(t)
	h.startErr = errors.New("listen tcp4 127.0.0.1:18899: bind: address already in use")
	rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "127.0.0.1:18899") || !strings.Contains(rec.Body.String(), "Nothing changed") {
		t.Errorf("body = %s, want the plain bind message", rec.Body)
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times, want 0", n)
	}
	if on, _ := deviceFlag(t, m, "d-run001"); on {
		t.Error("the device flag was set after a bind failure")
	}
	if h.running() != 0 || m.relayRunning() != nil {
		t.Error("a relay is recorded as running after a bind failure")
	}
}

func TestRelayAdbFailureOnEnableStopsTheRelayItStarted(t *testing.T) {
	m, fake, h := relayManager(t)
	fake.reply = func(args []string) (string, error) {
		return "", errors.New("adb offline")
	}
	rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if h.running() != 0 {
		t.Error("the relay started by a failed enable is still running")
	}
	if on, _ := deviceFlag(t, m, "d-run001"); on {
		t.Error("the device flag was set after adb failed")
	}
}

func TestRelayAdbFailureOnDisableKeepsTheRelayOn(t *testing.T) {
	m, fake, h := relayManager(t)
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable: status %d", rec.Code)
	}
	fake.reply = func(args []string) (string, error) {
		return "", errors.New("adb offline")
	}
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":false}`); rec.Code != http.StatusBadGateway {
		t.Fatalf("disable: status = %d, want 502", rec.Code)
	}
	if on, _ := deviceFlag(t, m, "d-run001"); !on {
		t.Error("the flag was cleared although the proxy is still set")
	}
	if h.running() != 1 {
		t.Error("the relay stopped while a device still uses it")
	}
}

func TestRelayStatusCodesAndBadBodies(t *testing.T) {
	cases := []struct {
		name string
		body string
		code int
	}{
		{"unknown id", `{"id":"nope","enabled":true}`, http.StatusNotFound},
		{"device not running", `{"id":"d-off001","enabled":true}`, http.StatusConflict},
		{"no id", `{"enabled":true}`, http.StatusBadRequest},
		{"no enabled", `{"id":"d-run001"}`, http.StatusBadRequest},
		{"not JSON", `{bad`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, fake, h := relayManager(t)
			rec := postRelay(t, m, tc.body)
			if rec.Code != tc.code {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, tc.code, rec.Body)
			}
			if n := len(fake.recorded()); n != 0 {
				t.Errorf("adb was called %d times, want 0", n)
			}
			if len(h.made) != 0 {
				t.Errorf("%d relay(s) made, want none", len(h.made))
			}
		})
	}
}

func TestRelayStopsOnlyWhenTheLastDeviceTurnsItOff(t *testing.T) {
	m, _, h := relayManager(t)
	m.devices = append(m.devices, Device{ID: "d-run002", Name: "second", State: DeviceRunning, Port: 5556})
	for _, id := range []string{"d-run001", "d-run002"} {
		if rec := postRelay(t, m, `{"id":"`+id+`","enabled":true}`); rec.Code != http.StatusOK {
			t.Fatalf("enable %s: status %d", id, rec.Code)
		}
	}
	if len(h.made) != 1 {
		t.Fatalf("%d relays made for two devices, want 1", len(h.made))
	}
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("disable first: status %d", rec.Code)
	}
	if !h.last().isRunning() {
		t.Error("the relay stopped while the second device still uses it")
	}
	if rec := postRelay(t, m, `{"id":"d-run002","enabled":false}`); rec.Code != http.StatusOK {
		t.Fatalf("disable second: status %d", rec.Code)
	}
	if h.running() != 0 {
		t.Error("the relay runs after the last device turned it off")
	}
}

func TestRelayFlagSurvivesSaveAndOldFilesLoad(t *testing.T) {
	m, _, _ := relayManager(t)
	setDevice(m, Device{ID: "d-run001", Name: "pixel", State: DeviceStopped, IPv4Relay: true})
	saveForTest(t, m)
	m2, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatal(err)
	}
	if on, _ := deviceFlag(t, m2, "d-run001"); !on {
		t.Error("the flag did not survive a save and reload")
	}

	// A state file from before the relay has no ipv4Relay key: the device loads
	// with the relay off.
	old := t.TempDir()
	writeTestFile(t, filepath.Join(old, stateFileName),
		`{"config":{},"devices":[{"id":"d-old001","name":"old","image":"x","state":"stopped"}]}`)
	m3, err := New(Options{Root: old})
	if err != nil {
		t.Fatal(err)
	}
	if on, stale := deviceFlag(t, m3, "d-old001"); on || stale {
		t.Errorf("old file: IPv4Relay=%v ProxyStale=%v, want both false", on, stale)
	}
}

func TestRelayBootReappliesProxyForFlaggedDevice(t *testing.T) {
	m, fake, h := relayManager(t)
	setDevice(m, Device{ID: "d-off001", Name: "stopped", State: DeviceStarting, PID: 77, Port: 5560, IPv4Relay: true})
	m.markRunning("d-off001", 77)
	if !strings.Contains(fake.joined(), relaySetArg) {
		t.Errorf("adb calls = %q, want the proxy set again: %q", fake.joined(), relaySetArg)
	}
	if h.running() != 1 {
		t.Errorf("%d relays running after boot, want 1", h.running())
	}
	if on, _ := deviceFlag(t, m, "d-off001"); !on {
		t.Error("the flag was lost at boot")
	}
}

func TestRelayBootClearsStaleProxy(t *testing.T) {
	m, fake, h := relayManager(t)
	setDevice(m, Device{ID: "d-off001", Name: "stopped", State: DeviceStarting, PID: 78, Port: 5560, ProxyStale: true})
	m.markRunning("d-off001", 78)
	if !strings.Contains(fake.joined(), relayClearArg) {
		t.Errorf("adb calls = %q, want the stale proxy cleared", fake.joined())
	}
	if _, stale := deviceFlag(t, m, "d-off001"); stale {
		t.Error("ProxyStale is still set after the proxy was cleared")
	}
	if len(h.made) != 0 {
		t.Error("a relay was started for a device that has the relay off")
	}
}

func TestRelayBootWithRelayDownDropsTheFlag(t *testing.T) {
	m, fake, h := relayManager(t)
	h.startErr = errors.New("address in use")
	setDevice(m, Device{ID: "d-off001", Name: "stopped", State: DeviceStarting, PID: 79, Port: 5560, IPv4Relay: true})
	m.markRunning("d-off001", 79)
	if !strings.Contains(fake.joined(), relayClearArg) {
		t.Errorf("adb calls = %q, want the proxy cleared when the relay is down", fake.joined())
	}
	if on, stale := deviceFlag(t, m, "d-off001"); on || stale {
		t.Errorf("IPv4Relay=%v ProxyStale=%v, want the flag dropped and no stale proxy", on, stale)
	}
}

func TestRelayStartupStartsRelayForSavedDevice(t *testing.T) {
	t.Setenv(envRelayPort, "")
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName),
		`{"config":{},"devices":[{"id":"d-saved1","name":"saved","image":"x","state":"stopped","ipv4Relay":true}]}`)
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	m.adbRunner = func(Device) adbctl.Runner { return &fakeADB{} }
	h := &relayHarness{}
	h.install(m)

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()
	waitForAPI(t, "http://"+addr)
	if h.running() != 1 || h.last().Addr() != "127.0.0.1:18899" {
		t.Errorf("relays running = %d, want 1 on 127.0.0.1:18899", h.running())
	}
	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}
	if h.running() != 0 {
		t.Error("the relay is still running after the server stopped")
	}
}

func TestRelayStartupFailureClearsFlagsAndMarksStale(t *testing.T) {
	t.Setenv(envRelayPort, "")
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName),
		`{"config":{},"devices":[{"id":"d-saved1","name":"saved","image":"x","state":"stopped","ipv4Relay":true}]}`)
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	m.adbRunner = func(Device) adbctl.Runner { return &fakeADB{} }
	h := &relayHarness{startErr: errors.New("address in use")}
	h.install(m)

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()
	waitForAPI(t, "http://"+addr)
	on, stale := deviceFlag(t, m, "d-saved1")
	if on || !stale {
		t.Errorf("IPv4Relay=%v ProxyStale=%v, want the flag dropped and the proxy marked stale", on, stale)
	}
	if h.running() != 0 {
		t.Error("a relay runs although its start failed")
	}
	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}
}

func TestRelayDeleteOfFlaggedDeviceStopsUnusedRelay(t *testing.T) {
	m, _, h := relayManager(t)
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable: status %d", rec.Code)
	}
	// Deleting needs a stopped device. The flag can outlive the run.
	setDevice(m, Device{ID: "d-run001", Name: "pixel", State: DeviceStopped, IPv4Relay: true})
	if _, err := m.deleteDevice("d-run001"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if h.running() != 0 {
		t.Error("the relay runs after its only device was deleted")
	}
}

func TestRelayCloseStopsRelay(t *testing.T) {
	m, _, h := relayManager(t)
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable: status %d", rec.Code)
	}
	m.closeRelay()
	m.closeRelay() // a second call does nothing
	if h.running() != 0 || m.relayRunning() != nil {
		t.Error("the relay is still running after closeRelay")
	}
}

func TestRelayPortFromEnvValidation(t *testing.T) {
	cases := []struct {
		value   string
		want    int
		wantErr bool
	}{
		{"", 18899, false},
		{"18900", 18900, false},
		{"1024", 1024, false},
		{"65535", 65535, false},
		{"1023", 0, true},
		{"65536", 0, true},
		{"0", 0, true},
		{"abc", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv(envRelayPort, tc.value)
			got, err := relayPortFromEnv()
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), envRelayPort) {
					t.Fatalf("err = %v, want one that names %s", err, envRelayPort)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("port = %d, err = %v, want %d", got, err, tc.want)
			}
		})
	}
}

func TestRelayNewRefusesBadPortEnv(t *testing.T) {
	t.Setenv(envRelayPort, "80")
	_, err := New(Options{Root: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), envRelayPort) {
		t.Fatalf("New: err = %v, want a startup error that names %s", err, envRelayPort)
	}
}

func TestRouteListHasDeviceRelay(t *testing.T) {
	m, _, _ := relayManager(t)
	for _, r := range m.routeList() {
		if r.pattern == "POST /api/device/relay" {
			return
		}
	}
	t.Error("POST /api/device/relay is not in routeList, so the access-token walk does not cover it")
}

func TestRelayInfoReportsFlagAndCounters(t *testing.T) {
	m, _, h := relayManager(t)
	if got := m.relayInfo(false); got != (relayInfoJSON{Port: 18899}) {
		t.Errorf("relay off and not running: %+v, want only the port", got)
	}
	if rec := postRelay(t, m, `{"id":"d-run001","enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("enable: status %d", rec.Code)
	}
	h.last().mu.Lock()
	h.last().stats = relay.Stats{Active: 1, Total: 3, Refused: 2, LastError: "destination not allowed"}
	h.last().mu.Unlock()
	want := relayInfoJSON{Enabled: true, Running: true, Port: 18899, Active: 1, Total: 3, Refused: 2, LastError: "destination not allowed"}
	if got := m.relayInfo(true); got != want {
		t.Errorf("relayInfo = %+v, want %+v", got, want)
	}
}
