package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"droidyard/internal/adbctl"
	"droidyard/internal/enrollprofiles"
)

// enrollPlayImage is a Google Play system image name, as the image list gives it.
const enrollPlayImage = "system-images;android-36;google_apis_playstore;arm64-v8a"

// enrollOwnerLine is the dpm list-owners line that Android Device Policy prints
// once it manages the work profile.
const enrollOwnerLine = "User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ManagedProfileOwner(parentUserId=0)"

// enrollSuccessLog and enrollFailureLog are the STEP_ENROLLMENT lines that
// logcat prints for the two results.
const (
	enrollSuccessLog = "SetupStep: STEP_ENROLLMENT, status: SUCCESS"
	enrollFailureLog = "SetupStep: STEP_ENROLLMENT, status: FAILURE"
)

// enrollTopQuery is the top-activity command that adbctl.Enroll polls.
const enrollTopQuery = "dumpsys activity activities | grep -m1 topResumedActivity"

// enrollCompanionTop is the top-activity line that shows Jamf Companion. The
// work checklist ends when it is on top.
const enrollCompanionTop = `    topResumedActivity=ActivityRecord{77112244 u10 com.jamf.companion/app.wizyemm.companionapp.ui.MainActivity t9}`

// enrollDeviceFake answers the adb calls of one Enroll run on a device. Calls
// through "shell" use the exit-marker wrapper that adbctl.Exec builds. The
// first dpm list-owners finds no owner, and later ones find ADP. logcat answers
// logResult. OpenURL calls (am start) get a plain answer and are recorded.
//
// With holdFirst set, the first shell call waits until letGo, so a test can act
// while the run is in progress.
type enrollDeviceFake struct {
	mu        sync.Mutex
	logResult string
	owners    int      // dpm list-owners calls so far
	calls     []string // every adb argument list, joined by spaces
	holdFirst bool
	entered   chan struct{} // closed when the first shell call starts waiting
	gate      chan struct{} // closed by letGo
	letGoOnce sync.Once
	failProxy bool // settings put for the proxy fails, as a refused device would
}

func newEnrollDeviceFake(logResult string, holdFirst bool) *enrollDeviceFake {
	return &enrollDeviceFake{
		logResult: logResult,
		holdFirst: holdFirst,
		entered:   make(chan struct{}),
		gate:      make(chan struct{}),
	}
}

// letGo lets a held shell call continue. It is safe to call more than once.
func (f *enrollDeviceFake) letGo() {
	f.letGoOnce.Do(func() { close(f.gate) })
}

// recordedCalls returns every recorded call, one per line.
func (f *enrollDeviceFake) recordedCalls() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, "\n")
}

func (f *enrollDeviceFake) Run(ctx context.Context, serial string, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(args, " "))
	hold := f.holdFirst && len(args) == 2 && args[0] == "shell" && strings.HasPrefix(args[1], "(\n")
	if hold {
		f.holdFirst = false
	}
	failProxy := f.failProxy && len(args) >= 2 && args[0] == "shell" && args[1] == "settings"
	f.mu.Unlock()

	if failProxy {
		return "", errors.New("settings put: device refused the change")
	}
	if len(args) >= 2 && args[0] == "shell" && args[1] == "settings" {
		// The relay's proxy setting. The call is recorded above.
		return "", nil
	}
	if hold {
		close(f.entered)
		select {
		case <-f.gate:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if len(args) >= 2 && args[0] == "shell" && args[1] == "am" {
		return "Starting: Intent { act=android.intent.action.VIEW }", nil
	}
	if len(args) != 2 || args[0] != "shell" {
		return "", fmt.Errorf("unexpected adb args: %s", strings.Join(args, " "))
	}
	cmd, ok := unwrapEnrollShell(args[1])
	if !ok {
		return "", errors.New("unexpected shell argument")
	}

	var out string
	switch cmd {
	case "wm size":
		out = "Physical size: 1080x2400"
	case "wm density":
		out = "Physical density: 420"
	case "dpm list-owners":
		f.mu.Lock()
		f.owners++
		if f.owners > 1 {
			out = enrollOwnerLine
		}
		f.mu.Unlock()
	case "logcat -c":
		out = ""
	case "logcat -d | grep -F STEP_ENROLLMENT":
		out = f.logResult
	case enrollTopQuery:
		// Once enrolled, the work checklist finds Jamf Companion on top at
		// once, so the run ends without any checklist taps.
		f.mu.Lock()
		enrolled := f.owners > 1 && strings.Contains(f.logResult, "status: SUCCESS")
		f.mu.Unlock()
		if enrolled {
			out = enrollCompanionTop
		}
	default:
		return "", fmt.Errorf("unexpected command: %s", cmd)
	}
	return out + "\n__DY_EXIT__0\n", nil
}

// unwrapEnrollShell returns the command inside the wrapper that adbctl.Exec
// builds around every shell command.
func unwrapEnrollShell(arg string) (string, bool) {
	const head, tail = "(\n", "\n)\necho __DY_EXIT__$?"
	if !strings.HasPrefix(arg, head) || !strings.HasSuffix(arg, tail) {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(arg, head), tail), true
}

// enrollDeviceManager returns a protected manager with three devices: a running
// Play device (d-play01), a running device without Play (d-plain1) and a stopped
// Play device (d-off001). Every device uses fake as its adb runner. It returns
// the dashboard token too.
func enrollDeviceManager(t *testing.T, fake *enrollDeviceFake) (*Manager, string) {
	t.Helper()
	t.Setenv(envRelayPort, "")
	m, dash := newProtected(t)
	// The relay is a fake. No socket opens, even for a device with the relay off.
	(&relayHarness{}).install(m)
	m.adbRunner = func(Device) adbctl.Runner { return fake }
	m.devices = []Device{
		{ID: "d-play01", Name: "pixel", Image: enrollPlayImage, State: DeviceRunning, Port: 5554},
		{ID: "d-plain1", Name: "plain", Image: "system-images;android-35;google_apis;arm64-v8a", State: DeviceRunning, Port: 5556},
		{ID: "d-off001", Name: "stopped", Image: enrollPlayImage, State: DeviceStopped},
	}
	return m, dash
}

// postDeviceEnroll sends POST /api/device/enroll with the dashboard token.
func postDeviceEnroll(t *testing.T, m *Manager, dash, body string) *httptest.ResponseRecorder {
	t.Helper()
	return enrollCall(t, m, dash, http.MethodPost, "/api/device/enroll", body)
}

// tasksBody returns GET /api/tasks as text, for token checks.
func tasksBody(t *testing.T, m *Manager, dash string) string {
	t.Helper()
	rec := enrollCall(t, m, dash, http.MethodGet, "/api/tasks", "")
	wantStatus(t, rec, http.StatusOK)
	return rec.Body.String()
}

// decodeTask reads a Task from an answer.
func decodeTask(t *testing.T, rec *httptest.ResponseRecorder) Task {
	t.Helper()
	var tk Task
	decode(t, rec, &tk)
	return tk
}

func TestDeviceEnrollPreconditionErrorsQueueNothing(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	cases := []struct {
		name   string
		body   string
		status int
	}{
		{"unknown device", `{"id":"d-nope","profile":"Corp"}`, http.StatusNotFound},
		{"stopped device", `{"id":"d-off001","profile":"Corp"}`, http.StatusConflict},
		{"not a Play image", `{"id":"d-plain1","profile":"Corp"}`, http.StatusBadRequest},
		{"unknown profile", `{"id":"d-play01","profile":"Nope"}`, http.StatusNotFound},
		{"no id", `{"profile":"Corp"}`, http.StatusBadRequest},
		{"no profile", `{"id":"d-play01"}`, http.StatusBadRequest},
		{"bad JSON", `{"id":`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := postDeviceEnroll(t, m, dash, c.body)
			wantStatus(t, rec, c.status)
			if strings.Contains(rec.Body.String(), fakeEnrollToken) {
				t.Errorf("error answer holds the token: %s", rec.Body.String())
			}
		})
	}

	m.mu.Lock()
	queued := len(m.tasks)
	m.mu.Unlock()
	if queued != 0 {
		t.Errorf("%d tasks queued after refused requests, want none", queued)
	}
	if calls := fake.recordedCalls(); calls != "" {
		t.Errorf("adb was called before a refused request: %s", calls)
	}
}

func TestDeviceEnrollQueuesOneTaskAndFinishes(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	// The profile is named by its Server Name here, and by id in the next test.
	rec := postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"corp"}`)
	wantStatus(t, rec, http.StatusAccepted)
	if strings.Contains(rec.Body.String(), fakeEnrollToken) {
		t.Errorf("accepted answer holds the token: %s", rec.Body.String())
	}
	tk := decodeTask(t, rec)
	if tk.Kind != enrollTaskKind || tk.Label != "Enroll pixel with Corp" {
		t.Fatalf("task %+v, want kind %q and label %q", tk, enrollTaskKind, "Enroll pixel with Corp")
	}

	done := waitForTask(t, m, tk.ID, taskDone)
	if done.Error != "" {
		t.Errorf("task error %q, want none", done.Error)
	}
	// The link is built from the token when the run starts.
	if !strings.Contains(fake.recordedCalls(), enrollprofiles.Link(fakeEnrollToken)) {
		t.Errorf("the run did not open the link built from the saved token; calls:\n%s", fake.recordedCalls())
	}
	if body := tasksBody(t, m, dash); strings.Contains(body, fakeEnrollToken) {
		t.Errorf("task list holds the token: %s", body)
	}
}

func TestDeviceEnrollFailureErrorHasNoToken(t *testing.T) {
	fake := newEnrollDeviceFake(enrollFailureLog, false)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	rec := postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`)
	wantStatus(t, rec, http.StatusAccepted)
	tk := decodeTask(t, rec)

	done := waitForTask(t, m, tk.ID, taskError)
	if !strings.Contains(done.Error, "enrollment failed") {
		t.Errorf("task error %q, want the enrollment failure", done.Error)
	}
	if strings.Contains(done.Error, fakeEnrollToken) {
		t.Errorf("task error holds the token: %q", done.Error)
	}
	if body := tasksBody(t, m, dash); strings.Contains(body, fakeEnrollToken) {
		t.Errorf("task list holds the token: %s", body)
	}
}

func TestDeviceEnrollSecondRequestReturnsTheSameTask(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	first := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered // the run is now waiting on the device

	second := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	if second.ID != first.ID {
		t.Errorf("second request got task %s, want the running task %s", second.ID, first.ID)
	}
	m.mu.Lock()
	queued := len(m.tasks)
	m.mu.Unlock()
	if queued != 1 {
		t.Errorf("%d tasks after two requests, want 1", queued)
	}

	fake.letGo()
	waitForTask(t, m, first.ID, taskDone)
}

func TestDeviceEnrollSurvivesProfileDeleteAfterStart(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	m, dash := enrollDeviceManager(t, fake)
	profileID := createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered // the run has started and holds its copy of the token

	del := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/delete", `{"id":"`+profileID+`"}`)
	wantStatus(t, del, http.StatusOK)

	fake.letGo()
	done := waitForTask(t, m, tk.ID, taskDone)
	if done.Error != "" {
		t.Errorf("task error %q, want none", done.Error)
	}
	if !strings.Contains(fake.recordedCalls(), enrollprofiles.Link(fakeEnrollToken)) {
		t.Errorf("the run after the delete did not use its saved token; calls:\n%s", fake.recordedCalls())
	}

	// A new request no longer finds the deleted profile.
	rec := postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`)
	wantStatus(t, rec, http.StatusNotFound)
}

func TestDeviceEnrollRefusesWhenProfileFileIsUnreadable(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	m.profMu.Lock()
	m.profLoadErr = fmt.Errorf("read enroll-profiles.json: permission denied")
	m.profMu.Unlock()

	rec := postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`)
	wantStatus(t, rec, http.StatusServiceUnavailable)
	if calls := fake.recordedCalls(); calls != "" {
		t.Errorf("adb was called while the profile file is unreadable: %s", calls)
	}
}

func TestDeviceEnrollRedactsTokenInErrorText(t *testing.T) {
	// An error that echoes the token, such as one from a command's output, is
	// cut down to a placeholder before it becomes the task error.
	msg := "adb said: " + fakeEnrollToken + " is not accepted"
	got := redactEnrollToken(msg, fakeEnrollToken)
	if strings.Contains(got, fakeEnrollToken) {
		t.Errorf("redacted text still holds the token: %q", got)
	}
	if want := "adb said: <token> is not accepted"; got != want {
		t.Errorf("redacted text %q, want %q", got, want)
	}
}

// TestDeviceEnrollRouteNeedsDashboardToken checks that the route refuses a
// request without the dashboard token the same way the profile list does.
func TestDeviceEnrollRouteNeedsDashboardToken(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, _ := enrollDeviceManager(t, fake)
	want := callFrom(t, m, remoteHost, http.MethodGet, "/api/enroll-profiles", "", nil).Code
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/device/enroll", `{"id":"d-play01","profile":"Corp"}`, nil)
	if rec.Code != want {
		t.Errorf("status %d without a token, want %d like the profile list (body %q)", rec.Code, want, rec.Body.String())
	}
	if calls := fake.recordedCalls(); calls != "" {
		t.Errorf("adb was called without a token: %s", calls)
	}
}

// holdQueue queues a task that does nothing until the returned release func is
// called. The queue runs one task at a time, so tasks queued after it wait.
func holdQueue(t *testing.T, m *Manager) func() {
	t.Helper()
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	m.enqueue("test", "hold the queue", "test:hold", func(ctx context.Context, _ func(string, int64, int64)) error {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		return nil
	})
	return release
}

// TestDeviceEnrollRunChecksTheDeviceAtStart: the device is read again when the
// run starts, not when it was queued. A device that stopped, or lost its Play
// image, while the run waited gets a clear error and no adb call.
func TestDeviceEnrollRunChecksTheDeviceAtStart(t *testing.T) {
	cases := []struct {
		name    string
		change  func(d *Device)
		wantErr string
	}{
		{"stopped while queued", func(d *Device) { d.State, d.PID = DeviceStopped, 0 }, "can no longer be enrolled"},
		{"no longer a Play image", func(d *Device) { d.Image = "system-images;android-35;google_apis;arm64-v8a" }, "does not use a Google Play image"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := newEnrollDeviceFake(enrollSuccessLog, false)
			m, dash := enrollDeviceManager(t, fake)
			createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

			release := holdQueue(t, m)
			tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
			m.mu.Lock()
			c.change(&m.devices[0])
			m.mu.Unlock()
			release()

			done := waitForTask(t, m, tk.ID, taskError)
			if !strings.Contains(done.Error, c.wantErr) {
				t.Errorf("task error %q, want it to contain %q", done.Error, c.wantErr)
			}
			if strings.Contains(done.Error, fakeEnrollToken) {
				t.Errorf("task error holds the token: %q", done.Error)
			}
			if calls := fake.recordedCalls(); calls != "" {
				t.Errorf("adb was called for a device that was no longer ready: %s", calls)
			}
		})
	}
}

// TestDeviceEnrollRunUsesThePortTheDeviceHasNow: a device stopped and started
// again on another emulator port gets its run on that port, not the old one.
func TestDeviceEnrollRunUsesThePortTheDeviceHasNow(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	var ports []int
	m.adbRunner = func(d Device) adbctl.Runner {
		ports = append(ports, d.Port)
		return fake
	}
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	release := holdQueue(t, m)
	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	m.mu.Lock()
	m.devices[0].Port = 5600
	m.mu.Unlock()
	release()

	waitForTask(t, m, tk.ID, taskDone)
	if len(ports) == 0 || ports[len(ports)-1] != 5600 {
		t.Errorf("the run used the adb client for ports %v, want the device's current port 5600 last", ports)
	}
}

// TestDeviceEnrollRefusesAHandEditedToken: a profile file edited by hand can
// hold a value that is not a token. The run refuses it before adb is called,
// and the error does not repeat the value.
func TestDeviceEnrollRefusesAHandEditedToken(t *testing.T) {
	for _, bad := range []string{"", "https://enterprise.google.com/android/enroll?et="} {
		t.Run("token "+bad, func(t *testing.T) {
			fake := newEnrollDeviceFake(enrollSuccessLog, false)
			m, dash := enrollDeviceManager(t, fake)
			m.profMu.Lock()
			m.profiles = []enrollprofiles.Profile{{ID: "p-hand0001", Name: "Hand", Token: bad}}
			m.profMu.Unlock()

			tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Hand"}`))
			done := waitForTask(t, m, tk.ID, taskError)
			if !strings.Contains(done.Error, "invalid token") {
				t.Errorf("task error %q, want the invalid token message", done.Error)
			}
			if bad != "" && strings.Contains(done.Error, bad) {
				t.Errorf("task error repeats the stored value: %q", done.Error)
			}
			if calls := fake.recordedCalls(); calls != "" {
				t.Errorf("adb was called with an invalid token: %s", calls)
			}
		})
	}
}

// TestDeviceStopCancelsItsEnrollment: stopping the device ends the run that
// waits on it, so the run does not keep driving a device that is off.
func TestDeviceStopCancelsItsEnrollment(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	defer fake.letGo()
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered // the run is waiting on the device

	if _, err := m.stopDevice("d-play01"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	waitForTask(t, m, tk.ID, taskCancelled)
}

// enrollLogBuf collects the server log during a test. The run logs from its own
// goroutine, so the buffer is locked.
type enrollLogBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *enrollLogBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *enrollLogBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureEnrollLog sends the server log to a buffer until the test ends.
func captureEnrollLog(t *testing.T) *enrollLogBuf {
	t.Helper()
	buf := &enrollLogBuf{}
	prev := log.Writer()
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return buf
}

// TestDeviceEnrollTurnsTheRelayOnBeforeTheLink: a device with the relay off
// gets it on before the link is opened, so the device keeps its route to Google.
// The relay stays on afterwards, and the step is reported.
func TestDeviceEnrollTurnsTheRelayOnBeforeTheLink(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	h := &relayHarness{}
	h.install(m)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	logs := captureEnrollLog(t)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	done := waitForTask(t, m, tk.ID, taskDone)
	if done.Error != "" {
		t.Fatalf("task error %q, want none", done.Error)
	}

	calls := fake.recordedCalls()
	if n := strings.Count(calls, relaySetArg); n != 1 {
		t.Errorf("the proxy was set %d times, want once; calls:\n%s", n, calls)
	}
	setAt := strings.Index(calls, relaySetArg)
	linkAt := strings.Index(calls, enrollprofiles.Link(fakeEnrollToken))
	if linkAt < 0 {
		t.Fatalf("the run did not open the link; calls:\n%s", calls)
	}
	if setAt < 0 || setAt > linkAt {
		t.Errorf("the relay was turned on after the link was opened (proxy at %d, link at %d); calls:\n%s", setAt, linkAt, calls)
	}
	if on, _ := deviceFlag(t, m, "d-play01"); !on {
		t.Errorf("the relay flag is off after the enrollment, want it left on")
	}
	if running := h.running(); running != 1 {
		t.Errorf("%d relays running after the enrollment, want 1", running)
	}
	out := logs.String()
	if !strings.Contains(out, "Turned on the IPv4 relay") {
		t.Errorf("the relay step was not reported; log:\n%s", out)
	}
	if strings.Contains(out, fakeEnrollToken) {
		t.Errorf("the log holds the token: %s", out)
	}
}

// TestDeviceEnrollLeavesAnOnRelayAlone: a device whose relay is already on runs
// the enrollment with no second proxy change, no relay start and no relay step.
func TestDeviceEnrollLeavesAnOnRelayAlone(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, false)
	m, dash := enrollDeviceManager(t, fake)
	h := &relayHarness{}
	h.install(m)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	m.mu.Lock()
	m.devices[0].IPv4Relay = true
	m.mu.Unlock()
	logs := captureEnrollLog(t)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	done := waitForTask(t, m, tk.ID, taskDone)
	if done.Error != "" {
		t.Errorf("task error %q, want none", done.Error)
	}
	if calls := fake.recordedCalls(); strings.Contains(calls, "http_proxy") {
		t.Errorf("the proxy was set for a device with the relay already on; calls:\n%s", calls)
	}
	if h.last() != nil {
		t.Errorf("a relay was made for a device with the relay already on")
	}
	if on, _ := deviceFlag(t, m, "d-play01"); !on {
		t.Errorf("the relay flag went off during the enrollment")
	}
	if out := logs.String(); strings.Contains(out, "IPv4 relay") {
		t.Errorf("a relay step was reported for a device with the relay on; log:\n%s", out)
	}
}

// TestDeviceEnrollContinuesWithoutTheRelay: when the relay cannot be turned on,
// the enrollment still runs. The device stays with the relay off, the failure is
// reported as a step, and the token stays out of the text.
func TestDeviceEnrollContinuesWithoutTheRelay(t *testing.T) {
	cases := []struct {
		name      string
		startErr  error
		failProxy bool
	}{
		{"relay cannot bind", errors.New("listen tcp 127.0.0.1:18899: address already in use"), false},
		{"device refuses the proxy", nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := newEnrollDeviceFake(enrollSuccessLog, false)
			fake.failProxy = c.failProxy
			m, dash := enrollDeviceManager(t, fake)
			h := &relayHarness{startErr: c.startErr}
			h.install(m)
			createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
			logs := captureEnrollLog(t)

			tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
			done := waitForTask(t, m, tk.ID, taskDone)
			if done.Error != "" {
				t.Errorf("task error %q, want the enrollment to go on", done.Error)
			}
			if !strings.Contains(fake.recordedCalls(), enrollprofiles.Link(fakeEnrollToken)) {
				t.Errorf("the link was not opened without the relay; calls:\n%s", fake.recordedCalls())
			}
			if on, _ := deviceFlag(t, m, "d-play01"); on {
				t.Errorf("the relay flag is on after a failed turn-on, want off")
			}
			out := logs.String()
			if !strings.Contains(out, "Could not turn on the IPv4 relay (continuing without it)") {
				t.Errorf("the failure was not reported; log:\n%s", out)
			}
			if strings.Contains(out, "Turned on the IPv4 relay") {
				t.Errorf("the success step was reported after a failure; log:\n%s", out)
			}
			if strings.Contains(out, fakeEnrollToken) {
				t.Errorf("the log holds the token: %s", out)
			}
		})
	}
}

// TestDeviceDeleteCancelsItsEnrollment: deleting a device ends an enrollment
// that is still active for it. The device record is set to stopped directly,
// so the enrollment is still running when the delete starts.
func TestDeviceDeleteCancelsItsEnrollment(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	defer fake.letGo()
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered

	m.mu.Lock()
	m.devices[0].State, m.devices[0].PID = DeviceStopped, 0
	m.mu.Unlock()
	if _, err := m.deleteDevice("d-play01"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	waitForTask(t, m, tk.ID, taskCancelled)
}
