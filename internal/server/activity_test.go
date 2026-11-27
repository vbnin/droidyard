package server

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// activityEntries fetches GET /api/activity and returns its entries.
func activityEntries(t *testing.T, m *Manager) []activityView {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/activity", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Entries []activityView `json:"entries"`
	}
	decode(t, rec, &out)
	return out.Entries
}

// findActivity returns the newest entry with this kind, target and status.
func findActivity(entries []activityView, kind, target, status string) (activityView, bool) {
	for _, e := range entries {
		if e.Kind == kind && e.Target == target && e.Status == status {
			return e, true
		}
	}
	return activityView{}, false
}

// waitActivity polls until an entry with this kind, target and status exists.
// The device watchers end their entries in goroutines, so the test waits.
func waitActivity(t *testing.T, m *Manager, kind, target, status string) activityView {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		entries := activityEntries(t, m)
		if e, ok := findActivity(entries, kind, target, status); ok {
			return e
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s entry for %q with status %s; entries: %+v", kind, target, status, entries)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestActivityRingKeepsNewestHundredInOrder(t *testing.T) {
	var a activityLog
	now := time.Unix(1000, 0)
	for i := 1; i <= 105; i++ {
		a.begin(actDeviceRun, fmt.Sprintf("dev%d", i), "", now)
	}
	got := a.list()
	if len(got) != activityKeep {
		t.Fatalf("kept %d entries, want %d", len(got), activityKeep)
	}
	if got[0].id != "a-105" || got[0].target != "dev105" {
		t.Errorf("first entry %+v, want the newest (a-105)", got[0])
	}
	if last := got[len(got)-1]; last.id != "a-6" {
		t.Errorf("last entry %s, want a-6 (the oldest kept)", last.id)
	}
}

func TestActivityFinishUpdatesEntryAndClipsText(t *testing.T) {
	var a activityLog
	start := time.Unix(1000, 0)
	id := a.begin(actDevicePush, "pixel", "manual", start)
	a.finish(id, activityError, "", strings.Repeat("é", 3000), start.Add(2*time.Second))
	e := a.list()[0]
	if e.status != activityError || !e.finishedAt.Equal(start.Add(2*time.Second)) {
		t.Errorf("entry after finish: %+v", e)
	}
	if len(e.errText) > activityTextMax || !utf8.ValidString(e.errText) {
		t.Errorf("error text is %d bytes (valid UTF-8: %v); want at most %d valid bytes",
			len(e.errText), utf8.ValidString(e.errText), activityTextMax)
	}
	// An id that has left the log, or never existed, changes nothing.
	a.finish("a-999", activitySuccess, "", "", start)
	if got := a.list(); len(got) != 1 || got[0].status != activityError {
		t.Errorf("unknown id changed the log: %+v", got)
	}
}

func TestActivityFinishRunEndsOnlyTheLinkedProcess(t *testing.T) {
	var a activityLog
	now := time.Unix(1000, 0)
	id := a.begin(actDeviceRun, "pixel", "manual", now)
	a.link("d-1", 77, id)
	if a.finishRun("d-1", 78, activitySuccess, "", now) {
		t.Fatal("another pid ended the run")
	}
	if !a.finishRun("d-1", 77, activitySuccess, "", now) {
		t.Fatal("the linked pid did not end the run")
	}
	if a.finishRun("d-1", 77, activityError, "late", now) {
		t.Error("a second finish of the same run was accepted")
	}
	if e := a.list()[0]; e.status != activitySuccess || e.errText != "" {
		t.Errorf("entry: %+v, want the first finish kept", e)
	}
}

func TestActivityMergesInstallTasksNewestFirst(t *testing.T) {
	m := newTestManager(t)
	base := time.Now().Add(-time.Hour)
	m.mu.Lock()
	m.tasks = []Task{
		{ID: "t-1", Kind: kindInstallImage, Label: "Install image A", State: taskDone},
		{ID: "t-2", Kind: kindInstallEmulator, Label: "Install emulator", State: taskRunning},
		{ID: "t-3", Kind: kindInstallPlatformTools, Label: "Install platform-tools", State: taskQueued},
		{ID: "t-4", Kind: kindInstallImage, Label: "Install image B", State: taskError, Error: "disk full"},
		{ID: "t-5", Kind: kindInstallEmulator, Label: "Install emulator", State: taskCancelled},
	}
	m.taskTimes = map[string]taskSpan{
		"t-1": {start: base, end: base.Add(time.Minute)},
		"t-2": {start: base.Add(2 * time.Minute)},
		"t-3": {start: base.Add(3 * time.Minute)},
		"t-4": {start: base.Add(4 * time.Minute), end: base.Add(5 * time.Minute)},
		"t-5": {start: base.Add(5 * time.Minute), end: base.Add(5 * time.Minute)},
	}
	m.mu.Unlock()
	m.activity.begin(actDeviceRun, "pixel", TriggerScheduler, base.Add(6*time.Minute))

	got := m.activityViews()
	wantIDs := []string{"a-1", "t-5", "t-4", "t-3", "t-2", "t-1"}
	if len(got) != len(wantIDs) {
		t.Fatalf("got %d entries, want %d: %+v", len(got), len(wantIDs), got)
	}
	for i, id := range wantIDs {
		if got[i].ID != id {
			t.Fatalf("entry %d is %s, want %s", i, got[i].ID, id)
		}
	}
	byID := map[string]activityView{}
	for _, e := range got {
		byID[e.ID] = e
	}
	checks := []struct {
		id, kind, status, errText string
		cancellable               bool
	}{
		{"a-1", actDeviceRun, activityRunning, "", false},
		{"t-5", actSDKInstall, activityCancelled, "", false},
		{"t-4", actImageInstall, activityError, "disk full", false},
		{"t-3", actSDKInstall, activityRunning, "", true}, // queued shows as running
		{"t-2", actSDKInstall, activityRunning, "", true},
		{"t-1", actImageInstall, activitySuccess, "", false},
	}
	for _, c := range checks {
		e := byID[c.id]
		if e.Kind != c.kind || e.Status != c.status || e.Error != c.errText || e.Cancellable != c.cancellable {
			t.Errorf("%s: kind %s status %s error %q cancellable %v; want %s %s %q %v",
				c.id, e.Kind, e.Status, e.Error, e.Cancellable, c.kind, c.status, c.errText, c.cancellable)
		}
	}
	if d := byID["t-1"].DurationMs; d != time.Minute.Milliseconds() {
		t.Errorf("t-1 duration %d ms, want 60000", d)
	}
	if byID["a-1"].Trigger != TriggerScheduler {
		t.Errorf("a-1 trigger %q, want scheduler", byID["a-1"].Trigger)
	}

	// The merged list is capped at activityKeep entries, newest first.
	for i := 0; i < activityKeep; i++ {
		m.activity.begin(actDeviceRun, "pixel", "", base.Add(time.Duration(10+i)*time.Minute))
	}
	if got := m.activityViews(); len(got) != activityKeep {
		t.Errorf("merged list has %d entries, want %d", len(got), activityKeep)
	}
}

func TestActivityEndpointShapeAndNoSecrets(t *testing.T) {
	m := newTestManager(t)
	id := m.beginActivity(actDevicePush, "pixel", TriggerManual)
	// The temp file and the device path are full paths. Only base names may show.
	tmp := filepath.Join(m.root, "uploads", "upload-123.bin")
	m.finishActivity(id, errors.New("push failed: "+tmp+" to /sdcard/Download/secret-notes.txt"), "", tmp, "/sdcard/Download/secret-notes.txt")

	rec := call(t, m, http.MethodGet, "/api/activity", "", nil)
	wantStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	var out struct {
		Entries []map[string]any `json:"entries"`
	}
	decode(t, rec, &out)
	if len(out.Entries) != 1 {
		t.Fatalf("entries: %s", body)
	}
	wantKeys := []string{"id", "kind", "target", "status", "startedAt", "finishedAt", "durationMs", "trigger", "output", "error", "cancellable"}
	if len(out.Entries[0]) != len(wantKeys) {
		t.Errorf("entry has %d fields, want exactly %d: %v", len(out.Entries[0]), len(wantKeys), out.Entries[0])
	}
	for _, k := range wantKeys {
		if _, ok := out.Entries[0][k]; !ok {
			t.Errorf("entry has no %q field", k)
		}
	}
	e := out.Entries[0]
	if e["status"] != activityError || e["kind"] != actDevicePush || e["target"] != "pixel" {
		t.Errorf("entry: %v", e)
	}
	if got, _ := e["error"].(string); got != "push failed: upload-123.bin to secret-notes.txt" {
		t.Errorf("error text %q: want base names only", got)
	}
	if strings.Contains(body, m.root) || strings.Contains(body, "/sdcard") {
		t.Errorf("a full path reached the JSON: %s", body)
	}

	// The route needs the access token like every other route.
	pm, token := newProtected(t)
	wantStatus(t, callFrom(t, pm, remoteHost, http.MethodGet, "/api/activity", "", nil), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, pm, remoteHost, http.MethodGet, "/api/activity", "", bearer(token)), http.StatusOK)
}

func TestActivityDeviceCreateDeleteAndStop(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "logged")
	if _, ok := findActivity(activityEntries(t, m), actDeviceCreate, "logged", activitySuccess); !ok {
		t.Fatal("create has no success entry")
	}

	// A duplicate name is refused, and the refusal is logged as an error.
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/create", createBody("logged", 2048, 6), nil), http.StatusBadRequest)
	if _, ok := findActivity(activityEntries(t, m), actDeviceCreate, "logged", activityError); !ok {
		t.Error("refused create has no error entry")
	}

	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	wantStatus(t, postID(t, m, "/api/device/stop", d.ID), http.StatusOK)
	waitActivity(t, m, actDeviceStop, "logged", activitySuccess)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })

	wantStatus(t, postID(t, m, "/api/device/delete", d.ID), http.StatusOK)
	del := waitActivity(t, m, actDeviceDelete, "logged", activitySuccess)
	if del.FinishedAt == "" || del.Cancellable {
		t.Errorf("delete entry: %+v", del)
	}

	wantStatus(t, postID(t, m, "/api/device/delete", "d-nope"), http.StatusNotFound)
	if _, ok := findActivity(activityEntries(t, m), actDeviceDelete, "d-nope", activityError); !ok {
		t.Error("delete of an unknown device has no error entry")
	}
}

func TestActivityRunEntryFollowsTheBoot(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "boots")
	runViaAPI(t, m, d.ID)
	e := waitActivity(t, m, actDeviceRun, "boots", activitySuccess)
	if e.Trigger != TriggerManual || e.FinishedAt == "" || e.DurationMs <= 0 {
		t.Errorf("run entry: %+v", e)
	}
}

func TestActivityRunBootFailureIsAnError(t *testing.T) {
	m, ctl := newTestServer(t)
	m.bootTimeout = 500 * time.Millisecond
	writeTestFile(t, filepath.Join(ctl, "boot_after"), "1000000\n")
	d := createViaAPI(t, m, "stuck")
	runViaAPI(t, m, d.ID)
	e := waitActivity(t, m, actDeviceRun, "stuck", activityError)
	if !strings.Contains(e.Error, "did not finish booting") {
		t.Errorf("run error %q", e.Error)
	}
}

func TestActivityWipeAndRestartKinds(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "fresh")
	rec := call(t, m, http.MethodPost, "/api/device/wipe", fmt.Sprintf(`{"id":%q,"confirm":true}`, d.ID), nil)
	wantStatus(t, rec, http.StatusOK)
	waitActivity(t, m, actDeviceWipe, "fresh", activitySuccess)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	wantStatus(t, restartViaAPI(t, m, d.ID, false), http.StatusOK)
	waitActivity(t, m, actDeviceRestart, "fresh", activitySuccess)
}

// installBody is a multipart body for the device install route.
func installBody(t *testing.T, id string) (string, string) {
	t.Helper()
	return multipartForm(t,
		formPart{name: "id", value: id},
		formPart{name: "file", value: "APK", fileName: "app.apk"},
	)
}

func TestActivityInstallAndPushEntries(t *testing.T) {
	m, fake := opsManager(t)
	// The fake echoes every adb argument on a push failure, so the paths the
	// adb call names reach the error text and must be scrubbed.
	fake.reply = func(args []string) (string, error) {
		if args[0] == "push" {
			return "", fmt.Errorf("push failed: %s", strings.Join(args, " "))
		}
		return "Success\n", nil
	}

	body, ct := installBody(t, "d-run001")
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct}), http.StatusOK)
	ok := waitActivity(t, m, actDeviceInstallAPK, "pixel", activitySuccess)
	if !strings.Contains(ok.Output, "Success") {
		t.Errorf("install output %q", ok.Output)
	}

	// A failing install: the temp path is in the error only as its base name.
	fake.reply = func(args []string) (string, error) {
		return "", fmt.Errorf("INSTALL_FAILED at %s", args[len(args)-1])
	}
	body, ct = installBody(t, "d-run001")
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct}), http.StatusBadGateway)
	bad := waitActivity(t, m, actDeviceInstallAPK, "pixel", activityError)
	if strings.Contains(bad.Error, m.root) || !strings.Contains(bad.Error, "upload-") {
		t.Errorf("install error %q: want the base name of the temp file, not its folder", bad.Error)
	}

	body, ct = multipartForm(t,
		formPart{name: "id", value: "d-run001"},
		formPart{name: "file", value: "DATA", fileName: "notes.txt"},
		formPart{name: "devicePath", value: "/sdcard/Download/notes.txt"},
	)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/push", body, map[string]string{"Content-Type": ct}), http.StatusBadGateway)
	p := waitActivity(t, m, actDevicePush, "pixel", activityError)
	if strings.Contains(p.Error, "/sdcard") || strings.Contains(p.Error, m.root) {
		t.Errorf("push error carries a full path: %q", p.Error)
	}
	if !strings.Contains(p.Error, "notes.txt") {
		t.Errorf("push error %q: want the base names", p.Error)
	}
}

func TestActivityUninstallEntry(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "", errors.New("Failure [DELETE_FAILED]")
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/uninstall",
		`{"id":"d-run001","package":"com.example.app"}`, nil), http.StatusBadGateway)
	e := waitActivity(t, m, actDeviceUninstall, "pixel", activityError)
	if !strings.Contains(e.Error, "DELETE_FAILED") {
		t.Errorf("uninstall error %q", e.Error)
	}
}
