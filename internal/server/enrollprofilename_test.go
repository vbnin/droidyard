package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/adbctl"
)

// unmanagedReply answers the status probes for a device with no owner: dpm
// prints "no owners", which parseManagement reads as managementNone.
func unmanagedReply(args []string) (string, error) {
	if strings.Contains(strings.Join(args, " "), "dpm list-owners") {
		return withMarker("no owners\n", 0), nil
	}
	return managedReply(args)
}

// enrollNameOf returns the EnrollProfile of device id, and fails when the device
// is not in the list.
func enrollNameOf(t *testing.T, m *Manager, id string) string {
	t.Helper()
	d, ok := deviceByID(m, id)
	if !ok {
		t.Fatalf("device %s is not in the list", id)
	}
	return d.EnrollProfile
}

// setEnrollName sets EnrollProfile of device id through the normal update path.
func setEnrollName(t *testing.T, m *Manager, id, name string) {
	t.Helper()
	if _, err := m.update(id, func(d *Device) { d.EnrollProfile = name }); err != nil {
		t.Fatalf("set EnrollProfile of %s: %v", id, err)
	}
}

// A successful enrollment records the profile's name. The name is in GET
// /api/devices, the token is not, and the name survives a restart (state.json).
func TestEnrollSuccessRecordsProfileName(t *testing.T) {
	m, dash, _, _ := enrollStatusManager(t, enrollSuccessLog, false)
	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskDone)

	if got := enrollNameOf(t, m, "d-play01"); got != "Corp" {
		t.Fatalf("EnrollProfile after a successful run = %q, want Corp", got)
	}

	rec := enrollCall(t, m, dash, http.MethodGet, "/api/devices", "")
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), fakeEnrollToken) {
		t.Errorf("GET /api/devices holds the token: %s", rec.Body.String())
	}
	var listed struct {
		Devices []struct {
			ID            string `json:"id"`
			EnrollProfile string `json:"enrollProfile"`
		} `json:"devices"`
	}
	decode(t, rec, &listed)
	found := false
	for _, x := range listed.Devices {
		if x.ID == "d-play01" {
			found = true
			if x.EnrollProfile != "Corp" {
				t.Errorf("GET /api/devices enrollProfile = %q, want Corp", x.EnrollProfile)
			}
		}
	}
	if !found {
		t.Fatal("d-play01 is not in GET /api/devices")
	}

	m2, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatalf("New on the same root: %v", err)
	}
	if got := enrollNameOf(t, m2, "d-play01"); got != "Corp" {
		t.Errorf("EnrollProfile after a restart = %q, want Corp", got)
	}
}

// A failed enrollment does not change the recorded name: a device with none keeps
// "", and a device with an older name keeps that name.
func TestEnrollFailureKeepsProfileName(t *testing.T) {
	m, dash, _, _ := enrollStatusManager(t, enrollFailureLog, false)
	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskError)
	if got := enrollNameOf(t, m, "d-play01"); got != "" {
		t.Errorf("EnrollProfile after a failed run on a new device = %q, want empty", got)
	}

	m2, dash2, _, _ := enrollStatusManager(t, enrollFailureLog, false)
	setEnrollName(t, m2, "d-play01", "Old")
	tk = decodeTask(t, postDeviceEnroll(t, m2, dash2, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m2, tk.ID, taskError)
	if got := enrollNameOf(t, m2, "d-play01"); got != "Old" {
		t.Errorf("EnrollProfile after a failed run = %q, want Old", got)
	}
}

// A wipe clears the recorded name. The device is wiped in place, so the test
// waits for the wipe's start as the overlay test does.
func TestWipeClearsProfileName(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "wiped-name")
	setEnrollName(t, m, d.ID, "Corp")

	rec := call(t, m, http.MethodPost, "/api/device/wipe", `{"id":"`+d.ID+`","confirm":true}`, nil)
	wantStatus(t, rec, http.StatusOK)
	if got := enrollNameOf(t, m, d.ID); got != "" {
		t.Errorf("EnrollProfile after a wipe = %q, want empty", got)
	}
	waitActivity(t, m, actDeviceWipe, "wiped-name", activitySuccess)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
}

// A probe that finds no management clears the name when no enrollment of the
// device is queued or running and the status has no enrollment overlay.
func TestEnrollStatusProbeNoneClearsProfileName(t *testing.T) {
	m, dash, sw, _ := enrollStatusManager(t, enrollSuccessLog, false)
	setEnrollName(t, m, "d-play01", "Corp")
	sw.probe.reply = unmanagedReply
	sw.setProbing(true)

	m.statusTick(context.Background())
	if got := enrollNameOf(t, m, "d-play01"); got != "" {
		t.Errorf("EnrollProfile after a probe with no management = %q, want empty", got)
	}
	assertShown(t, m, dash, "d-play01", managementNone, "")
}

// A probe that finds no management keeps the name while the enrollment runs.
// The run then succeeds and records its own profile.
func TestProbeNoneKeepsProfileNameWhileEnrollRuns(t *testing.T) {
	m, dash, sw, _ := enrollStatusManager(t, enrollSuccessLog, true)
	fake := sw.enroll
	setEnrollName(t, m, "d-play01", "Old")

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered
	// The run keeps the adb client it was built with, so the probe gets its own
	// runner here. The switchRunner stays with the run.
	probe := &fakeADB{reply: unmanagedReply}
	m.adbRunner = func(Device) adbctl.Runner { return probe }
	m.statusTick(context.Background())
	if got := enrollNameOf(t, m, "d-play01"); got != "Old" {
		t.Errorf("EnrollProfile during a run = %q, want Old", got)
	}

	fake.letGo()
	waitForTask(t, m, tk.ID, taskDone)
	if got := enrollNameOf(t, m, "d-play01"); got != "Corp" {
		t.Errorf("EnrollProfile after the run succeeded = %q, want Corp", got)
	}
}

// A probe that finds no management keeps the name while the status shows a failed
// enrollment, because that overlay is what the list shows, not the probe.
func TestProbeNoneKeepsProfileNameAfterFailedEnroll(t *testing.T) {
	m, dash, sw, _ := enrollStatusManager(t, enrollFailureLog, false)
	setEnrollName(t, m, "d-play01", "Corp")
	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskError)

	sw.probe.reply = unmanagedReply
	sw.setProbing(true)
	m.statusTick(context.Background())
	assertShown(t, m, dash, "d-play01", managementNone, detailFailed)
	if got := enrollNameOf(t, m, "d-play01"); got != "Corp" {
		t.Errorf("EnrollProfile after a failed run and a probe = %q, want Corp", got)
	}
}

// A clone does not inherit the source's name, and the source keeps its own.
// The batch path (cloneDeviceAuto) builds the copy the same way.
func TestCloneDoesNotCopyProfileName(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "enrolled-tpl")
	setEnrollName(t, m, src.ID, "Corp")

	got, err := m.cloneDeviceSerial(src.ID, "enrolled-copy", true)
	if err != nil {
		t.Fatalf("cloneDeviceSerial: %v", err)
	}
	if got.EnrollProfile != "" {
		t.Errorf("clone EnrollProfile = %q, want empty", got.EnrollProfile)
	}
	if name := enrollNameOf(t, m, src.ID); name != "Corp" {
		t.Errorf("source EnrollProfile = %q, want Corp", name)
	}
}

// gateRunner routes the calls of one test. Until setEnrolling, every call goes to
// probe, and the first dpm list-owners call is held until release is closed
// (inProbe is closed when it is reached). After setEnrolling, every call goes to
// enroll.
type gateRunner struct {
	enroll  *enrollDeviceFake
	probe   *fakeADB
	inProbe chan struct{}
	release chan struct{}

	mu        sync.Mutex
	enrolling bool
	held      bool
}

func (g *gateRunner) setEnrolling() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.enrolling = true
}

func (g *gateRunner) Run(ctx context.Context, serial string, args ...string) (string, error) {
	g.mu.Lock()
	enrolling := g.enrolling
	first := !g.held && strings.Contains(strings.Join(args, " "), "dpm list-owners")
	if first {
		g.held = true
	}
	g.mu.Unlock()
	if enrolling {
		return g.enroll.Run(ctx, serial, args...)
	}
	if first {
		close(g.inProbe)
		<-g.release
	}
	return g.probe.Run(ctx, serial, args...)
}

// A probe that started before an enrollment ended, and stored its "no owners"
// answer after the enrollment had saved its name, must neither clear that name
// nor store a none status: the answer is older than the enrollment.
func TestProbeStartedBeforeEnrollEndKeepsName(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	// Only the Play device is probed, so the held probe is the only one in flight.
	m.devices[1].State = DeviceStopped
	g := &gateRunner{
		enroll:  fake,
		probe:   &fakeADB{reply: unmanagedReply},
		inProbe: make(chan struct{}),
		release: make(chan struct{}),
	}
	m.adbRunner = func(Device) adbctl.Runner { return g }

	done := make(chan struct{})
	go func() {
		m.statusTick(context.Background())
		close(done)
	}()
	<-g.inProbe

	g.setEnrolling()
	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskDone)
	if got := enrollNameOf(t, m, "d-play01"); got != "Corp" {
		t.Fatalf("EnrollProfile after the run succeeded = %q, want Corp", got)
	}

	close(g.release)
	<-done
	if got := enrollNameOf(t, m, "d-play01"); got != "Corp" {
		t.Errorf("EnrollProfile after a probe that started before the enrollment ended = %q, want Corp", got)
	}
	if s, ok := m.getStatus("d-play01"); ok && s.Management == managementNone {
		t.Errorf("the probe from before the enrollment ended was stored: %+v", s)
	}
}

// A probe that starts after an enrollment ended is a current answer. Its "no
// owners" clears the name, as it does for any unmanaged device.
func TestProbeStartedAfterEnrollEndClearsName(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	sw := &switchRunner{enroll: fake, probe: &fakeADB{reply: unmanagedReply}}
	m.adbRunner = func(Device) adbctl.Runner { return sw }

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	waitForTask(t, m, tk.ID, taskDone)
	if got := enrollNameOf(t, m, "d-play01"); got != "Corp" {
		t.Fatalf("EnrollProfile after the run succeeded = %q, want Corp", got)
	}

	sw.setProbing(true)
	m.statusTick(context.Background())
	if got := enrollNameOf(t, m, "d-play01"); got != "" {
		t.Errorf("EnrollProfile after a probe that started later = %q, want empty", got)
	}
	assertShown(t, m, dash, "d-play01", managementNone, "")
}

// A wipe during a running enrollment ends the overlay and the name. When the run
// then succeeds, it must not write its name back.
func TestWipeDuringEnrollLeavesNameEmpty(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered
	assertShown(t, m, dash, "d-play01", managementEnrolling, detailEnrolling)

	// The state change of wipeDevice, without its restart: the restart stops the
	// device, which cancels the run, and this test needs the run to succeed.
	if _, err := m.forgetEnrollmentOnWipe("d-play01"); err != nil {
		t.Fatalf("wipe state change: %v", err)
	}
	fake.letGo()
	waitForTask(t, m, tk.ID, taskDone)
	if got := enrollNameOf(t, m, "d-play01"); got != "" {
		t.Errorf("EnrollProfile after a wipe during the run and its success = %q, want empty", got)
	}
	if _, ok := m.getStatus("d-play01"); ok {
		t.Error("a status is cached after the wipe and the run's end")
	}
}
