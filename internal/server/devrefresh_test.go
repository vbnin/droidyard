package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// refreshedStatus posts to /api/devices/refresh and returns the status that the
// answer shows for device id, or nil when it shows none.
func refreshedStatus(t *testing.T, m *Manager, id string) *deviceStatus {
	t.Helper()
	rec := call(t, m, http.MethodPost, "/api/devices/refresh", "", nil)
	wantStatus(t, rec, http.StatusOK)
	return statusInAnswer(t, rec, id)
}

// statusInAnswer reads the status of device id from a device list answer.
func statusInAnswer(t *testing.T, rec *httptest.ResponseRecorder, id string) *deviceStatus {
	t.Helper()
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
	t.Fatalf("device %s is not in the answer", id)
	return nil
}

// A cached status that says none is probed again by a forced refresh, although
// the plain tick leaves it alone while it is within its max age.
func TestRefreshProbesCachedStatusThatTickKeeps(t *testing.T) {
	m, fake := opsManager(t)
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Minute
	fake.reply = managedReply
	m.setStatus("d-run001", deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: clock.Now()})

	m.statusTick(context.Background())
	if n := probeCount(fake); n != 0 {
		t.Fatalf("tick within max age probed %d times, want 0", n)
	}
	if s, _ := m.getStatus("d-run001"); s.Management != managementNone {
		t.Fatalf("tick changed the cached management to %q, want none", s.Management)
	}

	s := refreshedStatus(t, m, "d-run001")
	if s == nil || s.Management != managementManaged || s.Stale {
		t.Fatalf("refresh shows %+v; want managed, not stale", s)
	}
	if n := probeCount(fake); n != 1 {
		t.Fatalf("refresh probed %d times, want 1", n)
	}
	if cached, _ := m.getStatus("d-run001"); cached.Management != managementManaged {
		t.Errorf("cache after refresh = %+v; want managed", cached)
	}
}

// A failed enrollment overlay stays through a background tick, even when the
// tick probes the device and the probe says managed. A forced refresh clears it.
func TestRefreshClearsFailedOverlayThatTickKeeps(t *testing.T) {
	m, fake := opsManager(t)
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Minute
	fake.reply = managedReply

	seq := m.beginEnrollOverlay("d-run001")
	m.endEnrollOverlay("d-run001", seq, errors.New("enrollment did not finish"))
	m.setStatus("d-run001", deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: clock.Now()})

	// Two minutes on, the cached probe is older than the max age, so the tick probes.
	clock.Advance(2 * time.Minute)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 1 {
		t.Fatalf("tick probed %d times, want 1", n)
	}
	if cached, _ := m.getStatus("d-run001"); cached.Management != managementManaged {
		t.Fatalf("cached probe after the tick = %+v; want managed", cached)
	}
	if s := listedStatus(t, m, "d-run001"); s == nil || s.Management != managementNone || s.ManagementDetail != detailFailed {
		t.Fatalf("list after the tick = %+v; want none with the failed detail", s)
	}

	s := refreshedStatus(t, m, "d-run001")
	if s == nil || s.Management != managementManaged {
		t.Fatalf("refresh shows %+v; want managed, the failed overlay cleared", s)
	}
	if o, _ := m.getStatus("d-run001"); o.overlay.state != "" {
		t.Errorf("overlay after refresh = %q; want none", o.overlay.state)
	}
}

// An enrolling overlay is kept by a forced refresh, because an enrollment may be
// running. The probe under it is still stored.
func TestRefreshKeepsEnrollingOverlay(t *testing.T) {
	m, fake := opsManager(t)
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Minute
	fake.reply = managedReply

	m.beginEnrollOverlay("d-run001")
	m.setStatus("d-run001", deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: clock.Now()})

	s := refreshedStatus(t, m, "d-run001")
	if s == nil || s.Management != managementEnrolling || s.ManagementDetail != detailEnrolling {
		t.Fatalf("refresh shows %+v; want enrolling with the enrolling detail", s)
	}
	cached, _ := m.getStatus("d-run001")
	if cached.overlay.state != overlayEnrolling {
		t.Errorf("overlay after refresh = %q; want enrolling kept", cached.overlay.state)
	}
	if cached.Management != managementManaged {
		t.Errorf("cached probe after refresh = %+v; want the managed probe stored under the overlay", cached)
	}
}

// A forced refresh probes running devices only. The stopped device gets no
// adb call and no status.
func TestRefreshSkipsStoppedDevices(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = managedReply

	s := refreshedStatus(t, m, "d-run001")
	if s == nil || s.Management != managementManaged {
		t.Fatalf("refresh shows %+v for the running device; want managed", s)
	}
	calls := fake.recorded()
	if len(calls) == 0 {
		t.Fatal("refresh made no adb call for the running device")
	}
	for _, c := range calls {
		if c.serial != "emulator-5554" {
			t.Errorf("refresh made an adb call on %s; want only emulator-5554", c.serial)
		}
	}
	if _, ok := m.getStatus("d-off001"); ok {
		t.Error("refresh created a status for the stopped device")
	}
}
