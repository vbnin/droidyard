package server

import (
	"net/http"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func getHistory(t *testing.T, m *Manager) (events []RunEvent, days int) {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/history", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Events        []RunEvent `json:"events"`
		RetentionDays int        `json:"retentionDays"`
	}
	decode(t, rec, &out)
	return out.Events, out.RetentionDays
}

func TestHistoryEmptyIsArray(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/api/history", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Body.String(); got != "{\"events\":[],\"retentionDays\":60}\n" {
		t.Errorf("body: got %q", got)
	}
}

func TestHistoryRecordsRunAndStop(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "hist-run")
	runViaAPI(t, m, d.ID)

	events, days := getHistory(t, m)
	if days != defaultHistoryDays {
		t.Errorf("retentionDays: got %d", days)
	}
	if len(events) != 1 || events[0].Name != "hist-run" || events[0].Trigger != TriggerManual ||
		events[0].StoppedAt != nil || events[0].StopUnknown {
		t.Fatalf("after run: %+v", events)
	}

	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	wantStatus(t, postID(t, m, "/api/device/stop", d.ID), http.StatusOK)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })

	events, _ = getHistory(t, m)
	if len(events) != 1 || events[0].StoppedAt == nil || events[0].StopUnknown {
		t.Fatalf("after stop: %+v", events)
	}
	if events[0].StoppedAt.Before(events[0].StartedAt) {
		t.Errorf("stopped before started: %+v", events[0])
	}

	// A second run is a new entry, newest first.
	runViaAPI(t, m, d.ID)
	events, _ = getHistory(t, m)
	if len(events) != 2 || events[0].StoppedAt != nil || events[1].StoppedAt == nil {
		t.Errorf("second run: %+v", events)
	}
}

func TestHistoryClosedWhenEmulatorExits(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "hist-exit")
	started := runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	events, _ := getHistory(t, m)
	if len(events) != 1 || events[0].StoppedAt == nil || events[0].StopUnknown {
		t.Errorf("after exit: %+v", events)
	}
}

func TestHistoryPersistsAndPrunesAtWrite(t *testing.T) {
	m := newTestManager(t)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	at := func(days int) *time.Time { t := now.AddDate(0, 0, -days); return &t }
	m.mu.Lock()
	m.cfg.HistoryDays = 30
	m.history = []RunEvent{
		{Name: "old", StartedAt: *at(41), StoppedAt: at(40), Trigger: TriggerManual},
		{Name: "recent", StartedAt: *at(11), StoppedAt: at(10), Trigger: TriggerScheduler},
		{Name: "open-old", StartedAt: *at(50), Trigger: TriggerAgent},
	}
	m.mu.Unlock()
	saveForTest(t, m)

	reloaded, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.history) != 2 || reloaded.history[0].Name != "recent" || reloaded.history[1].Name != "open-old" {
		t.Fatalf("after prune and reload: %+v", reloaded.history)
	}
	if reloaded.history[0].Trigger != TriggerScheduler || reloaded.history[1].StoppedAt != nil {
		t.Errorf("fields lost: %+v", reloaded.history)
	}
}

func TestHistoryStaleRunsClosedAtStartup(t *testing.T) {
	m1, _ := newTestServer(t)
	d := createViaAPI(t, m1, "stale-run")
	dead := deadPID(t)
	started := time.Now().Add(-time.Hour).UTC()
	m1.mu.Lock()
	i := indexOf(m1.devices, d.ID)
	m1.devices[i].State = DeviceRunning
	m1.devices[i].Port = 5556
	m1.devices[i].PID = dead
	m1.history = []RunEvent{
		{Name: "stale-run", StartedAt: started, Trigger: TriggerManual},
		{Name: "no-such-device", StartedAt: started, Trigger: TriggerManual},
	}
	m1.mu.Unlock()
	saveForTest(t, m1)
	m1.mu.Lock()
	m1.devices[i].PID = 0 // keep m1's cleanup away from a pid that is not ours
	m1.mu.Unlock()

	m2, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	m2.reconcile()
	events, _ := getHistory(t, m2)
	if len(events) != 2 {
		t.Fatalf("events: %+v", events)
	}
	for _, ev := range events {
		if ev.StoppedAt == nil || !ev.StopUnknown || !ev.StoppedAt.Equal(ev.StartedAt) {
			t.Errorf("stale run not closed as unknown: %+v", ev)
		}
	}
	// The closing was saved.
	m3, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	if len(m3.history) != 2 || !m3.history[0].StopUnknown {
		t.Errorf("not persisted: %+v", m3.history)
	}
}

func TestHistoryStaleClosedWithNoLiveDevices(t *testing.T) {
	m1 := newTestManager(t)
	m1.mu.Lock()
	m1.history = []RunEvent{{Name: "gone", StartedAt: time.Now().UTC(), Trigger: TriggerManual}}
	m1.mu.Unlock()
	saveForTest(t, m1)
	m2, err := New(Options{Root: m1.root})
	if err != nil {
		t.Fatal(err)
	}
	m2.reconcile()
	if h := m2.history; len(h) != 1 || !h[0].StopUnknown || h[0].StoppedAt == nil {
		t.Errorf("history: %+v", h)
	}
}

func TestHistoryAdoptedEmulatorKeepsOpenRun(t *testing.T) {
	m1, ctl := newTestServer(t)
	d := createViaAPI(t, m1, "adopt-hist")
	qemu := startFakeQemu(t, "adopt-hist", 5554)
	writeRunRecord(t, m1.emu, "adopt-hist", qemu)
	writeTestFile(t, filepath.Join(ctl, "pid-5554"), strconv.Itoa(qemu)+"\n")
	started := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	m1.mu.Lock()
	i := indexOf(m1.devices, d.ID)
	m1.devices[i].State = DeviceRunning
	m1.devices[i].Port = 5554
	m1.devices[i].PID = qemu
	m1.history = []RunEvent{{Name: "adopt-hist", StartedAt: started, Trigger: TriggerScheduler}}
	m1.mu.Unlock()
	saveForTest(t, m1)

	m2, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	m2.adoptPoll = 50 * time.Millisecond
	m2.reconcile()
	waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	events, _ := getHistory(t, m2)
	if len(events) != 1 || events[0].StoppedAt != nil || events[0].StopUnknown ||
		events[0].Trigger != TriggerScheduler || !events[0].StartedAt.Equal(started) {
		t.Fatalf("adopted run changed: %+v", events)
	}

	// Killing the adopted process ends the run normally.
	if err := syscall.Kill(-qemu, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	events, _ = getHistory(t, m2)
	if len(events) != 1 || events[0].StoppedAt == nil || events[0].StopUnknown {
		t.Errorf("after adopted exit: %+v", events)
	}
}
