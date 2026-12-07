package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"droidyard/internal/adbctl"
)

// switchRunner answers the enrollment fake while an enrollment runs, and the
// status probe fake once the test turns probing on. The test turns it on only
// after the run has ended, so the two never answer the same run.
type switchRunner struct {
	enroll  *enrollDeviceFake
	probe   *fakeADB
	mu      sync.Mutex
	probing bool
}

func (s *switchRunner) setProbing(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probing = on
}

func (s *switchRunner) Run(ctx context.Context, serial string, args ...string) (string, error) {
	s.mu.Lock()
	probing := s.probing
	s.mu.Unlock()
	if probing {
		return s.probe.Run(ctx, serial, args...)
	}
	return s.enroll.Run(ctx, serial, args...)
}

// enrollStatusManager is enrollDeviceManager with a switchRunner in place of the
// plain enrollment fake. It also returns the runner and a fake clock, so a test
// can run a second probe cycle by advancing the clock.
func enrollStatusManager(t *testing.T, logResult string, holdFirst bool) (*Manager, string, *switchRunner, *fakeClock) {
	t.Helper()
	fake := newEnrollDeviceFake(logResult, holdFirst)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	sw := &switchRunner{enroll: fake, probe: &fakeADB{reply: managedReply}}
	m.adbRunner = func(Device) adbctl.Runner { return sw }
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Minute
	return m, dash, sw, clock
}

// assertShown fails unless the list shows the device with the given management
// value and detail.
func assertShown(t *testing.T, m *Manager, dash, id, management, detail string) {
	t.Helper()
	s := listedStatusOf(t, m, dash, id)
	if s == nil {
		t.Fatalf("GET /api/devices shows no status for %s, want management %q", id, management)
	}
	if s.Management != management || s.ManagementDetail != detail {
		t.Fatalf("GET /api/devices management %q (%q), want %q (%q)", s.Management, s.ManagementDetail, management, detail)
	}
}

// listedStatusOf is listedStatus for a protected manager: it sends the dashboard token.
func listedStatusOf(t *testing.T, m *Manager, dash, id string) *deviceStatus {
	t.Helper()
	rec := enrollCall(t, m, dash, http.MethodGet, "/api/devices", "")
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Devices []struct {
			ID     string        `json:"id"`
			Status *deviceStatus `json:"status"`
		} `json:"devices"`
	}
	decode(t, rec, &got)
	for _, x := range got.Devices {
		if x.ID == id {
			return x.Status
		}
	}
	t.Fatalf("device %s is not in GET /api/devices", id)
	return nil
}

// waitTaskEnds waits until the task is no longer queued or running, whatever
// the way it ended.
func waitTaskEnds(t *testing.T, m *Manager, id string) Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		var tk Task
		if i := m.taskIndexLocked(id); i >= 0 {
			tk = m.tasks[i]
		}
		m.mu.Unlock()
		if tk.State != taskQueued && tk.State != taskRunning {
			return tk
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s still %q after 10 s", id, tk.State)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// While the enrollment runs, the list shows the device as enrolling. When the
// run succeeds the overlay is gone.
func TestEnrollOverlayShowsEnrollingWhileRunning(t *testing.T) {
	m, dash, sw, _ := enrollStatusManager(t, enrollSuccessLog, true)
	fake := sw.enroll

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered // the run is waiting on the device, so the overlay is set

	assertShown(t, m, dash, "d-play01", managementEnrolling, detailEnrolling)
	// The overlay is not a probe: the cache holds no probe for the device.
	if s, ok := m.getStatus("d-play01"); ok && !s.CheckedAt.IsZero() {
		t.Errorf("enrolling overlay wrote a probe: %+v", s)
	}

	fake.letGo()
	waitForTask(t, m, tk.ID, taskDone)
	if s := listedStatusOf(t, m, dash, "d-play01"); s != nil {
		t.Errorf("status after a successful run = %+v, want none (no probe yet)", s)
	}
}

// A failed run shows Management none, whatever the probe says. The probe result
// stays cached underneath, and another probe cycle does not change what is shown.
func TestEnrollFailureShowsNoneDespiteManagedProbe(t *testing.T) {
	m, dash, sw, clock := enrollStatusManager(t, enrollFailureLog, false)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskError)

	sw.setProbing(true)
	m.statusTick(context.Background())
	real, ok := m.getStatus("d-play01")
	if !ok || real.Management != managementManaged {
		t.Fatalf("cached probe after the failed run = %+v, %v; want the real managed answer", real, ok)
	}
	assertShown(t, m, dash, "d-play01", managementNone, detailFailed)

	// Another probe cycle: the probe is run again and still says managed, and
	// the list still shows the failed run.
	before := probeCount(sw.probe)
	clock.Advance(2 * time.Minute)
	m.statusTick(context.Background())
	if n := probeCount(sw.probe); n <= before {
		t.Fatalf("second cycle did not probe again (%d probes before, %d after)", before, n)
	}
	real, _ = m.getStatus("d-play01")
	if real.Management != managementManaged {
		t.Errorf("cached probe after the second cycle = %+v; want managed", real)
	}
	assertShown(t, m, dash, "d-play01", managementNone, detailFailed)
}

// After a successful run the list shows the real probe. The probe that was
// cached before the run is marked stale, so the next tick replaces it.
func TestEnrollSuccessShowsRealProbe(t *testing.T) {
	m, dash, sw, clock := enrollStatusManager(t, enrollSuccessLog, false)
	m.setStatus("d-play01", deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: clock.Now()})

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskDone)

	// The old probe is kept, marked stale, and shown as such.
	if s, ok := m.getStatus("d-play01"); !ok || !s.Stale || s.Management != managementNone {
		t.Fatalf("cached probe after the run = %+v, %v; want the old none, stale", s, ok)
	}
	if s := listedStatusOf(t, m, dash, "d-play01"); s == nil || s.Management != managementNone || s.ManagementDetail != "" {
		t.Fatalf("list after the run = %+v; want the cached probe, no overlay", s)
	}

	sw.setProbing(true)
	m.statusTick(context.Background())
	s := listedStatusOf(t, m, dash, "d-play01")
	if s == nil || s.Stale || s.Management != managementManaged {
		t.Fatalf("list after the next tick = %+v; want the real probe (managed, not stale)", s)
	}
}

// A stop during the run clears the overlay. The run is cancelled by the stop,
// and its end must not put the failed overlay back.
func TestStopClearsEnrollOverlay(t *testing.T) {
	m, dash, sw, _ := enrollStatusManager(t, enrollSuccessLog, true)
	fake := sw.enroll

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered
	assertShown(t, m, dash, "d-play01", managementEnrolling, detailEnrolling)

	rec := enrollCall(t, m, dash, http.MethodPost, "/api/device/stop", `{"id":"d-play01"}`)
	wantStatus(t, rec, http.StatusOK)
	if s := listedStatusOf(t, m, dash, "d-play01"); s != nil {
		t.Errorf("status right after the stop = %+v, want none", s)
	}

	waitTaskEnds(t, m, tk.ID)
	if s := listedStatusOf(t, m, dash, "d-play01"); s != nil {
		t.Errorf("status after the cancelled run = %+v, want none (no failed overlay)", s)
	}
}

// A wipe removes the overlay with the rest of the cached status.
func TestWipeClearsEnrollOverlay(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "wiped-enroll")
	m.beginEnrollOverlay(d.ID)
	if s := listedStatus(t, m, d.ID); s == nil || s.Management != managementEnrolling {
		t.Fatalf("status before the wipe = %+v; want enrolling", s)
	}
	rec := call(t, m, http.MethodPost, "/api/device/wipe", `{"id":"`+d.ID+`","confirm":true}`, nil)
	wantStatus(t, rec, http.StatusOK)
	if _, ok := m.getStatus(d.ID); ok {
		t.Error("wipe kept the enrollment overlay")
	}
	waitActivity(t, m, actDeviceWipe, "wiped-enroll", activitySuccess)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
}

// A run that ends after a stop, or after a newer run began, cannot change the
// overlay of that newer run.
func TestEnrollOverlayIgnoresEndOfOlderRun(t *testing.T) {
	m := newTestManager(t)
	const id = "d-seq001"

	old := m.beginEnrollOverlay(id)
	m.markStatusStale(id) // a stop drops the overlay
	cur := m.beginEnrollOverlay(id)

	m.endEnrollOverlay(id, old, errors.New("cancelled"))
	if s, ok := m.shownStatus(id); !ok || s.Management != managementEnrolling {
		t.Fatalf("after the end of the older run = %+v, %v; want still enrolling", s, ok)
	}

	m.endEnrollOverlay(id, cur, nil)
	if _, ok := m.shownStatus(id); ok {
		t.Error("after the success of the current run a status is still shown")
	}
}

// Ending the overlay and changing it both publish a state event, so the
// dashboard learns about it at once.
func TestEnrollOverlayPublishesChanges(t *testing.T) {
	m := newTestManager(t)
	events := m.hub.subscribe()
	defer m.hub.unsubscribe(events)
	const id = "d-pub001"

	seq := m.beginEnrollOverlay(id)
	waitStateEvent(t, events)
	m.endEnrollOverlay(id, seq, errors.New("failed"))
	waitStateEvent(t, events)
	if s, ok := m.shownStatus(id); !ok || s.Management != managementNone || s.ManagementDetail != detailFailed {
		t.Errorf("after the failed run = %+v, %v; want none with the failed detail", s, ok)
	}
}

// A probe that runs while an overlay is set keeps the overlay. The stale mark
// that statusTick sets for a stopped device does not drop it either.
func TestProbeKeepsEnrollOverlay(t *testing.T) {
	m := newTestManager(t)
	const id = "d-keep01"

	seq := m.beginEnrollOverlay(id)
	m.setStatus(id, deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: time.Now()})
	m.staleProbe(id)
	if s, ok := m.shownStatus(id); !ok || s.Management != managementEnrolling {
		t.Fatalf("after a probe and a stale mark = %+v, %v; want enrolling", s, ok)
	}
	if s, _ := m.getStatus(id); s.Management != managementNone {
		t.Errorf("cached probe = %+v; want the probe value kept", s)
	}
	m.endEnrollOverlay(id, seq, nil)
}
