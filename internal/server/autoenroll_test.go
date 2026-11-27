package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/adbctl"
	"droidyard/internal/enrollprofiles"
)

// autoPlayImage is a Google Play image id that the fake SDK of newTestServer
// has installed (see installAutoPlayImage).
const autoPlayImage = "system-images;android-35;google_apis_playstore;arm64-v8a"

// installAutoPlayImage writes the files that make autoPlayImage installed.
func installAutoPlayImage(t *testing.T, m *Manager) {
	t.Helper()
	dir := filepath.Join(m.sdkRoot, "system-images", "android-35", "google_apis_playstore", "arm64-v8a")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "source.properties"), "Pkg.Revision=1\n")
}

// autoProfile creates an enrollment profile on m and returns its id.
func autoProfile(t *testing.T, m *Manager, name string) string {
	t.Helper()
	rec := call(t, m, http.MethodPost, "/api/enroll-profiles", fmt.Sprintf(`{"name":%q,"token":%q}`, name, fakeEnrollToken), nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		ID string `json:"id"`
	}
	decode(t, rec, &out)
	if !strings.HasPrefix(out.ID, "p-") {
		t.Fatalf("profile id %q, want a p- id", out.ID)
	}
	return out.ID
}

// autoCreateBody is a create request with an autoEnroll field.
func autoCreateBody(name, image, autoEnroll string) string {
	return fmt.Sprintf(`{"name":%q,"image":%q,"profile":"pixel_6","ramMB":2048,"diskGB":6,"autoEnroll":%q}`,
		name, image, autoEnroll)
}

// autoDevice returns the saved device with that id, failing when it is missing.
func autoDevice(t *testing.T, m *Manager, id string) Device {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	if i < 0 {
		t.Fatalf("no device %s", id)
	}
	return m.devices[i]
}

// autoEnrollTasks returns the enrollment tasks in the queue's list.
func autoEnrollTasks(m *Manager) []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Task
	for _, tk := range m.tasks {
		if tk.Kind == enrollTaskKind {
			out = append(out, tk)
		}
	}
	return out
}

func TestAutoEnrollCreateStoresProfileID(t *testing.T) {
	m, _ := newTestServer(t)
	installAutoPlayImage(t, m)
	id := autoProfile(t, m, "Corp")

	// The profile is named by its Server Name, and the device keeps its id.
	rec := call(t, m, http.MethodPost, "/api/device/create", autoCreateBody("play1", autoPlayImage, "corp"), nil)
	wantStatus(t, rec, http.StatusOK)
	var d Device
	decode(t, rec, &d)
	if got := autoDevice(t, m, d.ID).AutoEnroll; got != id {
		t.Errorf("stored AutoEnroll %q, want the profile id %q", got, id)
	}
}

func TestAutoEnrollCreateWithoutFieldStoresNothing(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "plain1")
	if got := autoDevice(t, m, d.ID).AutoEnroll; got != "" {
		t.Errorf("AutoEnroll %q, want none", got)
	}
}

func TestAutoEnrollCreateRefusesBadRequestsAndCreatesNothing(t *testing.T) {
	m, _ := newTestServer(t)
	installAutoPlayImage(t, m)
	autoProfile(t, m, "Corp")

	cases := []struct {
		name   string
		body   string
		status int
	}{
		{"unknown profile", autoCreateBody("bad1", autoPlayImage, "Nope"), http.StatusNotFound},
		{"not a Play image", autoCreateBody("bad2", testImage, "corp"), http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := call(t, m, http.MethodPost, "/api/device/create", c.body, nil)
			wantStatus(t, rec, c.status)
		})
	}
	m.mu.Lock()
	n := len(m.devices)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d devices after refused creates, want none", n)
	}
}

func TestAutoEnrollBatchCreateStoresIDOnEveryDevice(t *testing.T) {
	m, _ := newTestServer(t)
	installAutoPlayImage(t, m)
	id := autoProfile(t, m, "Corp")

	body := fmt.Sprintf(`{"mode":"create","image":%q,"profile":"pixel_6","ramMB":2048,"diskGB":6,"nameTemplate":"ab-$AUTONUM","count":2,"autoEnroll":%q}`,
		autoPlayImage, id)
	ans := batchStart(t, m, body)
	waitBatch(t, m)
	for name, d := range devicesByName(t, m, ans.Names) {
		if d.AutoEnroll != id {
			t.Errorf("device %s AutoEnroll %q, want %q", name, d.AutoEnroll, id)
		}
	}
}

func TestAutoEnrollBatchCloneStoresIDOnEveryCopy(t *testing.T) {
	m, _ := newTestServer(t)
	installAutoPlayImage(t, m)
	id := autoProfile(t, m, "Corp")
	src := createAutoSource(t, m, "tmpl", autoPlayImage)

	body := fmt.Sprintf(`{"mode":"clone","source":%q,"nameTemplate":"cp-$AUTONUM","count":2,"autoEnroll":%q}`, src.Name, id)
	ans := batchStart(t, m, body)
	waitBatch(t, m)
	if len(ans.Names) != 2 {
		t.Fatalf("batch names %v, want 2", ans.Names)
	}
	for name, d := range devicesByName(t, m, ans.Names) {
		if d.AutoEnroll != id {
			t.Errorf("copy %s AutoEnroll %q, want %q", name, d.AutoEnroll, id)
		}
	}
}

// createAutoSource makes a stopped device with the given image, for a clone.
func createAutoSource(t *testing.T, m *Manager, name, image string) Device {
	t.Helper()
	rec := call(t, m, http.MethodPost, "/api/device/create", autoCreateBody(name, image, ""), nil)
	wantStatus(t, rec, http.StatusOK)
	var d Device
	decode(t, rec, &d)
	return d
}

func TestAutoEnrollBatchRefusesBeforeAnswerAndStartsNothing(t *testing.T) {
	m, _ := newTestServer(t)
	installAutoPlayImage(t, m)
	autoProfile(t, m, "Corp")
	plain := createViaAPI(t, m, "plain2")
	play := createAutoSource(t, m, "playsrc", autoPlayImage)

	cases := []struct {
		name   string
		body   string
		status int
	}{
		{"create, unknown profile",
			fmt.Sprintf(`{"mode":"create","image":%q,"profile":"pixel_6","ramMB":2048,"diskGB":6,"nameTemplate":"x-$AUTONUM","count":2,"autoEnroll":"Nope"}`, autoPlayImage),
			http.StatusNotFound},
		{"create, not a Play image",
			fmt.Sprintf(`{"mode":"create","image":%q,"profile":"pixel_6","ramMB":2048,"diskGB":6,"nameTemplate":"x-$AUTONUM","count":2,"autoEnroll":"Corp"}`, testImage),
			http.StatusBadRequest},
		{"clone of a non-Play source",
			fmt.Sprintf(`{"mode":"clone","source":%q,"nameTemplate":"x-$AUTONUM","count":2,"autoEnroll":"Corp"}`, plain.Name),
			http.StatusBadRequest},
		{"clone, unknown profile",
			fmt.Sprintf(`{"mode":"clone","source":%q,"nameTemplate":"x-$AUTONUM","count":2,"autoEnroll":"Nope"}`, play.Name),
			http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := call(t, m, http.MethodPost, "/api/device/batch", c.body, nil)
			wantStatus(t, rec, c.status)
		})
	}
	m.mu.Lock()
	n := len(m.devices)
	m.mu.Unlock()
	if n != 2 {
		t.Errorf("%d devices after refused batches, want only the two sources", n)
	}
	if reserved := reservedCount(m); reserved != 0 {
		t.Errorf("%d names reserved by refused batches, want none", reserved)
	}
}

// bootRunner answers the readiness probes of the boot hook: getprop
// sys.boot_completed and the top activity. Every other call goes to inner, the
// enroll fake. ready sets both answers, so a test controls when the launcher
// comes up. polls counts the boot checks.
type bootRunner struct {
	inner adbctl.Runner
	mu    sync.Mutex
	ready bool
	polls int
}

func (b *bootRunner) setReady(v bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ready = v
}

func (b *bootRunner) pollCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.polls
}

func (b *bootRunner) Run(ctx context.Context, serial string, args ...string) (string, error) {
	switch {
	case len(args) == 3 && args[0] == "shell" && args[1] == "getprop" && args[2] == "sys.boot_completed":
		b.mu.Lock()
		b.polls++
		ready := b.ready
		b.mu.Unlock()
		if ready {
			return "1\n", nil
		}
		return "0\n", nil
	case len(args) == 2 && args[0] == "shell" && strings.HasPrefix(args[1], "dumpsys activity activities"):
		b.mu.Lock()
		ready := b.ready
		b.mu.Unlock()
		if ready {
			return "  topResumedActivity=ActivityRecord{1a2b u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity t3}\n", nil
		}
		return "  topResumedActivity=ActivityRecord{9f u0 com.android.settings/.Settings t4}\n", nil
	}
	return b.inner.Run(ctx, serial, args...)
}

// setAutoEnrollTiming replaces the boot hook's waits until the test ends.
func setAutoEnrollTiming(t *testing.T, w autoEnrollTiming) {
	t.Helper()
	prev := defaultAutoEnrollTiming
	defaultAutoEnrollTiming = w
	t.Cleanup(func() { defaultAutoEnrollTiming = prev })
}

// waitAutoCond polls cond until it holds, failing the test after ten seconds.
func waitAutoCond(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitAutoTasks waits until at least n enroll tasks are queued, and returns them.
func waitAutoTasks(t *testing.T, m *Manager, n int) []Task {
	t.Helper()
	waitAutoCond(t, fmt.Sprintf("%d enroll task(s)", n), func() bool { return len(autoEnrollTasks(m)) >= n })
	return autoEnrollTasks(m)
}

// autoBootSetup is enrollDeviceManager with the profile Corp, and d-play01
// (running, Play image) set to auto-enroll with it. The launcher is up. The
// waits are a few milliseconds. It returns the manager, the enroll fake, the
// boot probes and the profile id.
func autoBootSetup(t *testing.T) (*Manager, *enrollDeviceFake, *bootRunner, string) {
	t.Helper()
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	id := createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	if _, err := m.update("d-play01", func(d *Device) { d.AutoEnroll = id }); err != nil {
		t.Fatal(err)
	}
	boot := &bootRunner{inner: fake, ready: true}
	m.adbRunner = func(Device) adbctl.Runner { return boot }
	setAutoEnrollTiming(t, autoEnrollTiming{poll: time.Millisecond, limit: 5 * time.Second, settle: time.Millisecond})
	return m, fake, boot, id
}

// autoBootManager is autoBootSetup without the boot probes and the id.
func autoBootManager(t *testing.T) (*Manager, *enrollDeviceFake, string) {
	t.Helper()
	m, fake, _, id := autoBootSetup(t)
	return m, fake, id
}

func TestAutoEnrollBootQueuesOneEnrollAndClearsField(t *testing.T) {
	m, fake, _ := autoBootManager(t)
	buf := captureEnrollLog(t)

	m.markRunning("d-play01", 0)

	// The queue gets the task after the field is cleared.
	queued := waitAutoTasks(t, m, 1)
	if len(queued) != 1 {
		t.Fatalf("%d enroll tasks after the boot, want exactly one", len(queued))
	}
	if got := autoDevice(t, m, "d-play01").AutoEnroll; got != "" {
		t.Fatalf("AutoEnroll %q after the boot, want it cleared", got)
	}
	if queued[0].Label != "Enroll pixel with Corp" {
		t.Errorf("task label %q, want %q", queued[0].Label, "Enroll pixel with Corp")
	}
	done := waitForTask(t, m, queued[0].ID, taskDone)
	if done.Error != "" {
		t.Errorf("task error %q, want none", done.Error)
	}
	if !strings.Contains(fake.recordedCalls(), enrollprofiles.Link(fakeEnrollToken)) {
		t.Errorf("the run did not use the saved token; calls:\n%s", fake.recordedCalls())
	}
	waitAutoCond(t, "the outcome line", func() bool { return strings.Contains(buf.String(), "auto-enroll queued") })
	if strings.Contains(buf.String(), fakeEnrollToken) {
		t.Errorf("the log holds the token:\n%s", buf.String())
	}
}

func TestAutoEnrollSecondBootQueuesNothing(t *testing.T) {
	m, _, _ := autoBootManager(t)
	m.markRunning("d-play01", 0)
	first := waitAutoTasks(t, m, 1)
	if len(first) != 1 {
		t.Fatalf("%d enroll tasks after the first boot, want one", len(first))
	}
	waitForTask(t, m, first[0].ID, taskDone)

	m.markRunning("d-play01", 0)
	if n := len(autoEnrollTasks(m)); n != 1 {
		t.Errorf("%d enroll tasks after the second boot, want still one", n)
	}
}

func TestAutoEnrollBootWithDeletedProfileLogsAndSkips(t *testing.T) {
	m, _, _ := autoBootManager(t)
	if _, err := m.update("d-play01", func(d *Device) { d.AutoEnroll = "p-gone" }); err != nil {
		t.Fatal(err)
	}
	buf := captureEnrollLog(t)

	m.applyAutoEnroll("d-play01")

	// The refusal is logged after the field is cleared.
	waitAutoCond(t, "the refusal line", func() bool { return strings.Contains(buf.String(), "auto-enroll not queued") })
	if got := autoDevice(t, m, "d-play01").AutoEnroll; got != "" {
		t.Errorf("AutoEnroll %q, want it cleared even when the profile is gone", got)
	}
	if n := len(autoEnrollTasks(m)); n != 0 {
		t.Errorf("%d enroll tasks queued for a deleted profile, want none", n)
	}
}

func TestAutoEnrollWaitsForLauncherThenQueuesOnce(t *testing.T) {
	m, _, boot, id := autoBootSetup(t)
	boot.setReady(false)

	m.markRunning("d-play01", 0)
	waitAutoCond(t, "three launcher checks", func() bool { return boot.pollCount() >= 3 })
	if n := len(autoEnrollTasks(m)); n != 0 {
		t.Fatalf("%d enroll tasks while the launcher is not up, want none", n)
	}
	if got := autoDevice(t, m, "d-play01").AutoEnroll; got != id {
		t.Fatalf("AutoEnroll %q while waiting, want it kept as %q", got, id)
	}

	boot.setReady(true)
	queued := waitAutoTasks(t, m, 1)
	waitForTask(t, m, queued[0].ID, taskDone)
	if n := len(autoEnrollTasks(m)); n != 1 {
		t.Errorf("%d enroll tasks after the launcher came up, want exactly one", n)
	}
}

func TestAutoEnrollQueuesAfterLimitWhenLauncherNeverComes(t *testing.T) {
	m, _, boot, _ := autoBootSetup(t)
	boot.setReady(false)
	setAutoEnrollTiming(t, autoEnrollTiming{poll: time.Millisecond, limit: 30 * time.Millisecond, settle: time.Millisecond})
	buf := captureEnrollLog(t)

	m.markRunning("d-play01", 0)

	queued := waitAutoTasks(t, m, 1)
	if n := len(autoEnrollTasks(m)); n != 1 {
		t.Errorf("%d enroll tasks after the limit, want exactly one", n)
	}
	waitForTask(t, m, queued[0].ID, taskDone)
	if !strings.Contains(buf.String(), "launcher not up after") {
		t.Errorf("log has no give-up line:\n%s", buf.String())
	}
}

func TestAutoEnrollStoppedDuringWaitKeepsField(t *testing.T) {
	m, _, boot, id := autoBootSetup(t)
	boot.setReady(false)
	setAutoEnrollTiming(t, autoEnrollTiming{poll: time.Millisecond, limit: 100 * time.Millisecond, settle: time.Millisecond})

	m.markRunning("d-play01", 0)
	waitAutoCond(t, "two launcher checks", func() bool { return boot.pollCount() >= 2 })
	if _, err := m.update("d-play01", func(d *Device) { d.State = DeviceStopped }); err != nil {
		t.Fatal(err)
	}
	// Longer than the limit: a waiter that ignored the stop would queue by now.
	time.Sleep(200 * time.Millisecond)

	if n := len(autoEnrollTasks(m)); n != 0 {
		t.Errorf("%d enroll tasks for a device stopped during the wait, want none", n)
	}
	if got := autoDevice(t, m, "d-play01").AutoEnroll; got != id {
		t.Errorf("AutoEnroll %q after a stop, want it kept as %q for the next boot", got, id)
	}
}

func TestAutoEnrollMarkRunningReturnsAtOnce(t *testing.T) {
	m, _, boot, _ := autoBootSetup(t)
	boot.setReady(false)
	setAutoEnrollTiming(t, autoEnrollTiming{poll: 10 * time.Millisecond, limit: time.Hour, settle: time.Second})
	t.Cleanup(func() {
		// Stop the waiter: a stopped device ends the wait at its next check.
		_, _ = m.update("d-play01", func(d *Device) { d.State = DeviceStopped })
	})

	start := time.Now()
	m.markRunning("d-play01", 0)
	if el := time.Since(start); el > time.Second {
		t.Errorf("markRunning took %s; it must not wait for the launcher", el)
	}
	if n := len(autoEnrollTasks(m)); n != 0 {
		t.Errorf("%d enroll tasks right after the boot, want none yet", n)
	}
}

func TestAutoEnrollBootSkipsAStoppedDevice(t *testing.T) {
	m, _, _ := autoBootManager(t)
	if _, err := m.update("d-play01", func(d *Device) { d.State = DeviceStopped }); err != nil {
		t.Fatal(err)
	}
	m.applyAutoEnroll("d-play01")
	if got := autoDevice(t, m, "d-play01").AutoEnroll; got == "" {
		t.Error("AutoEnroll was cleared for a device that is not running; it must wait for a boot")
	}
	if n := len(autoEnrollTasks(m)); n != 0 {
		t.Errorf("%d enroll tasks for a stopped device, want none", n)
	}
}

func TestAutoEnrollOldStateLoadsWithNoField(t *testing.T) {
	old := `{"id":"d-old1","name":"old","image":"` + testImage + `","profile":"pixel_6","state":"stopped","error":"","createdAt":"2026-01-01T00:00:00Z"}`
	var d Device
	if err := json.Unmarshal([]byte(old), &d); err != nil {
		t.Fatalf("old state does not load: %v", err)
	}
	if d.AutoEnroll != "" || d.ID != "d-old1" || d.Name != "old" {
		t.Errorf("loaded %+v, want the old fields and an empty AutoEnroll", d)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "autoEnroll") {
		t.Errorf("saved device with no profile holds autoEnroll: %s", b)
	}
	d.AutoEnroll = "p-1"
	if b, err = json.Marshal(d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"autoEnroll":"p-1"`) {
		t.Errorf("saved device %s, want autoEnroll p-1", b)
	}
}
