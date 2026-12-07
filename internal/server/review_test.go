package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSavedListenPortZeroIsIgnoredAndRejected(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"listen":"127.0.0.1:0"}`, nil), http.StatusBadRequest)

	m.mu.Lock()
	m.cfg.Listen = "127.0.0.1:0" // a hand-edited state file
	err = m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.listen != defaultListen || reloaded.cfg.Listen != "" {
		t.Errorf("listen = %q, saved = %q: port 0 must not be used", reloaded.listen, reloaded.cfg.Listen)
	}
}

// TestBusySavedListenMovesToNextPort: a saved address that a program other than
// DroidYard holds moves to the next free port on the same host, and the new
// address is saved so the CLI finds the server.
func TestBusySavedListenMovesToNextPort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyAddr := busy.Addr().String()
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.cfg.Listen = busyAddr
	err = m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	m, err = New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	// The fallback is the busy address itself, so the old saved-address fallback
	// cannot start the server: only the move to the next port can succeed.
	m.fallbackListen = busyAddr
	errc := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { errc <- m.ListenAndServe(ctx) }()

	moved := waitForListenChange(t, m, busyAddr, errc)
	busyHost, busyPortText, err := net.SplitHostPort(busyAddr)
	if err != nil {
		t.Fatal(err)
	}
	busyPort, _ := strconv.Atoi(busyPortText)
	movedHost, movedPortText, err := net.SplitHostPort(moved)
	if err != nil {
		t.Fatal(err)
	}
	movedPort, _ := strconv.Atoi(movedPortText)
	if movedHost != busyHost || movedPort <= busyPort || movedPort > busyPort+portFallbackSpan {
		t.Errorf("moved to %s from %s: want the same host and a port 1 to %d above", moved, busyAddr, portFallbackSpan)
	}
	waitForAPI(t, "http://"+moved)
	resp, err := http.Get("http://" + moved + "/api/info")
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Listen string `json:"listen"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.Listen != moved {
		t.Errorf("info listen = %q (%v), want %q", info.Listen, err, moved)
	}
	_ = resp.Body.Close()
	if got := savedListenIn(t, root); got != moved {
		t.Errorf("saved listen = %q, want %q: the CLI reads this address", got, moved)
	}
	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Errorf("ListenAndServe: %v", err)
	}

	// An explicit address that is busy is still an error.
	explicit, err := New(Options{Root: root, Listen: busyAddr})
	if err != nil {
		t.Fatal(err)
	}
	explicit.fallbackListen = freeAddr(t)
	if err := explicit.ListenAndServe(context.Background()); err == nil {
		t.Error("an explicit busy address did not fail")
	}
}

// restartFixture runs a server whose reexec records the state it saw.
func restartFixture(t *testing.T) (*Manager, chan error, *atomic.Int32) {
	t.Helper()
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var execs atomic.Int32
	m.reexec = func() error { execs.Add(1); return nil }
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	waitForAPI(t, "http://"+addr)
	return m, errc, &execs
}

func TestRestartWaitsForInFlightDeviceWork(t *testing.T) {
	m, errc, execs := restartFixture(t)
	var released atomic.Bool
	m.allocMu.Lock() // a create, run or delete in flight
	m.requestRestart()
	time.Sleep(300 * time.Millisecond)
	if execs.Load() != 0 {
		t.Fatal("restarted while a device operation was in flight")
	}
	released.Store(true)
	m.allocMu.Unlock()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatal(err)
	}
	if execs.Load() != 1 || !released.Load() {
		t.Errorf("execs = %d", execs.Load())
	}
}

func TestRestartWaitsForSchedulerTick(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var execs atomic.Int32
	m.reexec = func() error { execs.Add(1); return nil }
	inTick := make(chan struct{})
	release := make(chan struct{})
	var once atomic.Bool
	m.now = func() time.Time {
		if once.CompareAndSwap(false, true) {
			close(inTick)
			<-release
		}
		return time.Now()
	}
	m.schedEvery = 10 * time.Millisecond
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	select {
	case <-inTick:
	case <-time.After(5 * time.Second):
		t.Fatal("no scheduler tick")
	}
	m.requestRestart()
	time.Sleep(300 * time.Millisecond)
	if execs.Load() != 0 {
		t.Fatal("restarted while a scheduler tick was running")
	}
	close(release)
	if err := waitForReturn(t, errc); err != nil {
		t.Fatal(err)
	}
	if execs.Load() != 1 {
		t.Errorf("execs = %d", execs.Load())
	}
}

func TestRestartAfterStopIsIgnored(t *testing.T) {
	m, errc, execs := restartFixture(t)
	m.requestStop()
	m.requestRestart()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatal(err)
	}
	if execs.Load() != 0 || m.restart.Load() {
		t.Errorf("a restart after a stop was honoured (execs %d)", execs.Load())
	}
}

func TestRestartRefusedWhileTaskRuns(t *testing.T) {
	m := newTestManager(t)
	release := make(chan struct{})
	m.enqueue("install", "Install", "k", func(ctx context.Context, _ func(string, int64, int64)) error {
		<-release
		return nil
	})
	rec := call(t, m, http.MethodPost, "/api/server/restart", "", nil)
	wantStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "install") {
		t.Errorf("body = %s", rec.Body.String())
	}
	select {
	case <-m.stopCh:
		t.Error("a refused restart still closed stopCh")
	default:
	}
	close(release)
}

func TestRestartHonouredWhenShutdownTimesOut(t *testing.T) {
	old := shutdownGrace
	shutdownGrace = 200 * time.Millisecond
	t.Cleanup(func() { shutdownGrace = old })
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var execs atomic.Int32
	m.reexec = func() error { execs.Add(1); return nil }
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	waitForAPI(t, "http://"+addr)

	// A request whose body never finishes keeps the connection active.
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("POST /api/config HTTP/1.1\r\nHost: " + addr + "\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{"))
	time.Sleep(200 * time.Millisecond)

	m.requestRestart()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}
	if execs.Load() != 1 {
		t.Errorf("execs = %d, want 1 even though shutdown timed out", execs.Load())
	}
}

func TestStopDeviceIfPIDLeavesAnotherRunAlone(t *testing.T) {
	m := newTestManager(t)
	m.devices = []Device{{ID: "d-1", Name: "a", State: DeviceRunning, PID: 222, Port: 5554}}
	if _, err := m.stopDeviceIfPID("d-1", 111); !errors.Is(err, errRunChanged) {
		t.Fatalf("err = %v, want errRunChanged", err)
	}
	if d := m.devices[0]; d.State != DeviceRunning || d.PID != 222 {
		t.Errorf("device touched: %+v", d)
	}
}

func TestSchedulerStillWantsChecksPausedAndExcluded(t *testing.T) {
	m := newTestManager(t)
	m.devices = []Device{{ID: "d-1", Name: "Alpha", State: DeviceStopped}}
	m.cfg.Paused = false
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.schedulerStillWantsLocked("d-1") {
		t.Fatal("eligible device not wanted")
	}
	m.cfg.Excluded = []string{"alpha"}
	if m.schedulerStillWantsLocked("d-1") {
		t.Error("excluded device still wanted")
	}
	m.cfg.Excluded = nil
	m.cfg.Paused = true
	if m.schedulerStillWantsLocked("d-1") {
		t.Error("paused scheduler still wants a start")
	}
}

func TestSetConfigSaveFailureRestoresHistory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	m := newTestManager(t)
	old := m.now().Add(-400 * 24 * time.Hour)
	stopped := old.Add(time.Hour)
	m.history = []RunEvent{{Name: "old", StartedAt: old, StoppedAt: &stopped, Trigger: TriggerManual}}
	if err := os.Chmod(m.root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(m.root, 0o700) })
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"maxRunning":2}`, nil), http.StatusInternalServerError)
	if len(m.history) != 1 || m.history[0].Name != "old" {
		t.Errorf("history not restored after a failed save: %+v", m.history)
	}
}

func TestStuckErrorDeviceWithPIDCanBeStopped(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "stuck")
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	m.mu.Lock()
	m.devices[0].State = DeviceError
	m.devices[0].Error = "could not check for a running emulator after restart"
	m.mu.Unlock()

	wantStatus(t, postID(t, m, "/api/device/stop", d.ID), http.StatusOK)
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	if got.PID != 0 || got.Port != 0 {
		t.Errorf("pid %d port %d not cleared", got.PID, got.Port)
	}
	events, _ := getHistory(t, m)
	if len(events) != 1 || events[0].StoppedAt == nil {
		t.Errorf("run not closed: %+v", events)
	}
}

func TestHistoryIsCappedDroppingOldestClosedFirst(t *testing.T) {
	m := newTestManager(t)
	now := m.now()
	open := RunEvent{Name: "still-up", StartedAt: now.Add(-48 * time.Hour), Trigger: TriggerManual}
	m.history = []RunEvent{open}
	for i := 0; i < maxHistoryEvents+10; i++ {
		started := now.Add(-time.Duration(maxHistoryEvents+10-i) * time.Minute)
		stopped := started.Add(time.Second)
		m.history = append(m.history, RunEvent{Name: "d", StartedAt: started, StoppedAt: &stopped, Trigger: TriggerManual})
	}
	m.mu.Lock()
	m.pruneHistoryLocked()
	m.mu.Unlock()
	if len(m.history) != maxHistoryEvents {
		t.Fatalf("len = %d, want %d", len(m.history), maxHistoryEvents)
	}
	if m.history[0].Name != "still-up" || m.history[0].StoppedAt != nil {
		t.Errorf("the open run was dropped or moved: %+v", m.history[0])
	}
	if want := now.Add(-time.Duration(maxHistoryEvents-1) * time.Minute); !m.history[1].StartedAt.Equal(want) {
		t.Errorf("oldest kept = %v, want %v", m.history[1].StartedAt, want)
	}
}

func TestNormalizeConfigCapsExcluded(t *testing.T) {
	var names []string
	for i := 0; i < maxExcluded+50; i++ {
		names = append(names, "n"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)))
	}
	c := normalizeConfig(Config{Excluded: names})
	if len(c.Excluded) != maxExcluded {
		t.Errorf("excluded = %d names, want %d", len(c.Excluded), maxExcluded)
	}
}
