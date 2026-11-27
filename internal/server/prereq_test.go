package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"droidyard/internal/sdk"
)

// taskList is the body of POST /api/prereq/install.
type taskList struct {
	Tasks []Task `json:"tasks"`
}

func TestPrereqReportsStateAndFreeSpace(t *testing.T) {
	m := newSDKManager(t, "")
	m.freeBytes = func(string) (int64, error) { return 120 << 30, nil }

	rec := call(t, m, http.MethodGet, "/api/prereq", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var view prereqView
	decode(t, rec, &view)
	if view.SDKRoot != m.sdkRoot || view.FreeGB != 120 {
		t.Errorf("sdkRoot %q freeGB %d; want %q and 120", view.SDKRoot, view.FreeGB, m.sdkRoot)
	}
	if view.Emulator.Installed || view.PlatformTools.Installed {
		t.Errorf("tools reported installed on an empty SDK: %+v", view)
	}

	m.freeBytes = func(string) (int64, error) { return 0, os.ErrPermission }
	wantStatus(t, call(t, m, http.MethodGet, "/api/prereq", "", nil), http.StatusInternalServerError)
}

func TestPrereqInstallHappyPath(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())

	rec := postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK)
	var out taskList
	decode(t, rec, &out)
	if len(out.Tasks) != 2 || out.Tasks[0].Kind != kindInstallEmulator || out.Tasks[1].Kind != kindInstallPlatformTools {
		t.Fatalf("tasks = %+v, want install-emulator then install-platform-tools", out.Tasks)
	}
	waitForTask(t, m, out.Tasks[0].ID, taskDone)
	waitForTask(t, m, out.Tasks[1].ID, taskDone)

	if ok, rev := sdk.IsInstalled(m.sdkRoot, "emulator"); !ok || rev != "36.5.11" {
		t.Errorf("emulator IsInstalled = %v, %q; want true, 36.5.11", ok, rev)
	}
	if ok, rev := sdk.IsInstalled(m.sdkRoot, "platform-tools"); !ok || rev != "37.0.0" {
		t.Errorf("platform-tools IsInstalled = %v, %q; want true, 37.0.0", ok, rev)
	}
	if _, err := os.Stat(filepath.Join(m.sdkRoot, "emulator", "emulator")); err != nil {
		t.Errorf("emulator binary not extracted: %v", err)
	}

	var view prereqView
	decode(t, call(t, m, http.MethodGet, "/api/prereq", "", nil), &view)
	if !view.Emulator.Installed || view.Emulator.Version != "36.5.11" || !view.PlatformTools.Installed {
		t.Errorf("GET /api/prereq after install = %+v", view)
	}
}

func TestPrereqInstallSkipsInstalledTools(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())
	writeMarker(t, m.sdkRoot, "platform-tools", "37.0.0")

	rec := postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK)
	var out taskList
	decode(t, rec, &out)
	if len(out.Tasks) != 1 || out.Tasks[0].Kind != kindInstallEmulator {
		t.Fatalf("tasks = %+v, want only install-emulator", out.Tasks)
	}
	waitForTask(t, m, out.Tasks[0].ID, taskDone)

	rec = postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"tasks":[]`) {
		t.Fatalf("body = %s, want an empty task array, not null", rec.Body.String())
	}
}

func TestPrereqInstallDoesNotQueueTheSameToolTwice(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, true).URL())

	var first, second taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &first)
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &second)
	if first.Tasks[0].ID != second.Tasks[0].ID {
		t.Fatalf("second POST queued %s, want the active %s", second.Tasks[0].ID, first.Tasks[0].ID)
	}
	postJSON(t, m, "/api/task/cancel", `{"id":"`+first.Tasks[0].ID+`"}`, http.StatusOK)
	waitForTask(t, m, first.Tasks[0].ID, taskCancelled)
}

func TestCancelRunningInstallLeavesNoTool(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, true).URL())

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &out)
	id := out.Tasks[0].ID
	waitForTask(t, m, id, taskRunning)

	postJSON(t, m, "/api/task/cancel", `{"id":"`+id+`"}`, http.StatusOK)
	tk := waitForTask(t, m, id, taskCancelled)
	if tk.Error != "" {
		t.Errorf("cancelled task has error %q, want none", tk.Error)
	}
	if ok, _ := sdk.IsInstalled(m.sdkRoot, "emulator"); ok {
		t.Error("emulator reported installed after cancel")
	}
	if _, err := os.Stat(filepath.Join(m.sdkRoot, "emulator")); !os.IsNotExist(err) {
		t.Errorf("emulator folder exists after cancel (err %v)", err)
	}
}

func TestQueueRunsInstallsOneAtATime(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, true).URL())

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &out)
	emu, pt := out.Tasks[0].ID, out.Tasks[1].ID
	waitForTask(t, m, emu, taskRunning)

	var list struct {
		Tasks []Task `json:"tasks"`
	}
	decode(t, call(t, m, http.MethodGet, "/api/tasks", "", nil), &list)
	if len(list.Tasks) != 2 || list.Tasks[0].ID != emu || list.Tasks[0].State != taskRunning ||
		list.Tasks[1].ID != pt || list.Tasks[1].State != taskQueued {
		t.Fatalf("GET /api/tasks = %+v, want %s running then %s queued", list.Tasks, emu, pt)
	}

	postJSON(t, m, "/api/task/cancel", `{"id":"`+emu+`"}`, http.StatusOK)
	waitForTask(t, m, emu, taskCancelled)
	waitForTask(t, m, pt, taskDone)
}

func TestCancelQueuedTaskNeverRuns(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, true).URL())

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &out)
	emu, pt := out.Tasks[0].ID, out.Tasks[1].ID
	waitForTask(t, m, emu, taskRunning)

	rec := postJSON(t, m, "/api/task/cancel", `{"id":"`+pt+`"}`, http.StatusOK)
	var cancelled Task
	decode(t, rec, &cancelled)
	if cancelled.State != taskCancelled {
		t.Fatalf("cancelling a queued task returned state %q, want cancelled", cancelled.State)
	}

	postJSON(t, m, "/api/task/cancel", `{"id":"`+emu+`"}`, http.StatusOK)
	waitForTask(t, m, emu, taskCancelled)
	waitIdle(t, m)
	if _, err := os.Stat(filepath.Join(m.sdkRoot, "platform-tools")); !os.IsNotExist(err) {
		t.Errorf("platform-tools was installed although its task was cancelled (err %v)", err)
	}
}

func TestCancelErrors(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())

	postJSON(t, m, "/api/task/cancel", `{"id":"t-404"}`, http.StatusNotFound)
	postJSON(t, m, "/api/task/cancel", `{}`, http.StatusBadRequest)

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &out)
	waitForTask(t, m, out.Tasks[0].ID, taskDone)
	postJSON(t, m, "/api/task/cancel", `{"id":"`+out.Tasks[0].ID+`"}`, http.StatusConflict)
}

func TestPrereqInstallFailureIsShownOnTask(t *testing.T) {
	repo := newFakeRepo(t)
	repo.publishIndex("/repository2-3.xml", fakePkg{
		path: "platform-tools", name: "Android SDK Platform-Tools", rev: "37.0.0", files: platformToolsFiles,
	})
	m := newSDKManager(t, repo.URL())

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{}`, http.StatusOK), &out)
	if len(out.Tasks) != 2 {
		t.Fatalf("tasks = %+v, want both tools queued", out.Tasks)
	}
	tk := waitForTask(t, m, out.Tasks[0].ID, taskError)
	if !strings.Contains(tk.Error, "no emulator package") {
		t.Errorf("error = %q, want it to name the missing emulator package", tk.Error)
	}
	waitForTask(t, m, out.Tasks[1].ID, taskDone)
}

func TestNewAPIMethodsAreChecked(t *testing.T) {
	m := newSDKManager(t, "")
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/prereq/install"},
		{http.MethodPost, "/api/prereq"},
		{http.MethodPost, "/api/images"},
		{http.MethodGet, "/api/images/install"},
		{http.MethodPost, "/api/tasks"},
		{http.MethodGet, "/api/task/cancel"},
	}
	for _, c := range cases {
		rec := call(t, m, c.method, c.path, "", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s %s = %d, want 405", c.method, c.path, rec.Code)
		}
	}
}

// Task JSON must use the contract keys.
func TestTaskJSONUsesContractKeys(t *testing.T) {
	b, err := json.Marshal(Task{ID: "t-1", Kind: kindInstallImage, Label: "x", State: taskQueued})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"id"`, `"kind"`, `"label"`, `"state"`, `"percent"`, `"error"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("Task JSON %s lacks %s", b, key)
		}
	}
}

// Update queues both tools even when both are installed, and replaces the
// installed versions. A file in the SDK root outside the two package folders
// must survive, because the update swaps only those folders.
func TestPrereqUpdateQueuesBothWhenInstalled(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())
	writeMarker(t, m.sdkRoot, "emulator", "36.5.10")
	writeMarker(t, m.sdkRoot, "platform-tools", "36.0.0")
	sentinel := filepath.Join(m.sdkRoot, "keep.txt")
	writeFile(t, sentinel, "not part of either package")

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{"update":true}`, http.StatusOK), &out)
	if len(out.Tasks) != 2 || out.Tasks[0].Kind != kindInstallEmulator || out.Tasks[1].Kind != kindInstallPlatformTools {
		t.Fatalf("tasks = %+v, want install-emulator then install-platform-tools", out.Tasks)
	}
	waitForTask(t, m, out.Tasks[0].ID, taskDone)
	waitForTask(t, m, out.Tasks[1].ID, taskDone)

	if ok, rev := sdk.IsInstalled(m.sdkRoot, "emulator"); !ok || rev != "36.5.11" {
		t.Errorf("emulator IsInstalled = %v, %q; want true, 36.5.11", ok, rev)
	}
	if ok, rev := sdk.IsInstalled(m.sdkRoot, "platform-tools"); !ok || rev != "37.0.0" {
		t.Errorf("platform-tools IsInstalled = %v, %q; want true, 37.0.0", ok, rev)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Errorf("file outside the package folders was removed: %v", err)
	}
}

// Update is refused, and nothing is queued, while any device is not stopped.
func TestPrereqUpdateRefusedWhileDeviceNotStopped(t *testing.T) {
	for _, state := range []DeviceState{DeviceStarting, DeviceRunning, DeviceStopping, DeviceError} {
		t.Run(string(state), func(t *testing.T) {
			m := newSDKManager(t, newPrereqRepo(t, false).URL())
			m.devices = []Device{{ID: "d-busy01", Name: "busy", State: state}}

			rec := postJSON(t, m, "/api/prereq/install", `{"update":true}`, http.StatusConflict)
			if !strings.Contains(rec.Body.String(), "stop the devices before updating the Android SDK") {
				t.Errorf("body = %s, want the stop-the-devices message", rec.Body.String())
			}
			var list taskList
			decode(t, call(t, m, http.MethodGet, "/api/tasks", "", nil), &list)
			if len(list.Tasks) != 0 {
				t.Errorf("tasks = %+v after a refused update, want none", list.Tasks)
			}
		})
	}
}

// A stopped device does not block an update.
func TestPrereqUpdateAllowedWhenDevicesStopped(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, false).URL())
	m.devices = []Device{{ID: "d-idle01", Name: "idle", State: DeviceStopped}}

	var out taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{"update":true}`, http.StatusOK), &out)
	if len(out.Tasks) != 2 {
		t.Fatalf("tasks = %+v, want both tools queued", out.Tasks)
	}
	waitForTask(t, m, out.Tasks[0].ID, taskDone)
	waitForTask(t, m, out.Tasks[1].ID, taskDone)
}

// An empty body, and {"update": false}, keep the install-only-what-is-missing behaviour.
func TestPrereqInstallEmptyBodyUnchanged(t *testing.T) {
	m := newSDKManager(t, newPrereqRepo(t, true).URL())
	writeMarker(t, m.sdkRoot, "platform-tools", "37.0.0")

	var out taskList
	decode(t, call(t, m, http.MethodPost, "/api/prereq/install", "", nil), &out)
	if len(out.Tasks) != 1 || out.Tasks[0].Kind != kindInstallEmulator {
		t.Fatalf("empty body: tasks = %+v, want only install-emulator", out.Tasks)
	}
	postJSON(t, m, "/api/task/cancel", `{"id":"`+out.Tasks[0].ID+`"}`, http.StatusOK)
	waitForTask(t, m, out.Tasks[0].ID, taskCancelled)

	var off taskList
	decode(t, postJSON(t, m, "/api/prereq/install", `{"update":false}`, http.StatusOK), &off)
	if len(off.Tasks) != 1 || off.Tasks[0].Kind != kindInstallEmulator {
		t.Fatalf("update:false: tasks = %+v, want only install-emulator", off.Tasks)
	}
	postJSON(t, m, "/api/task/cancel", `{"id":"`+off.Tasks[0].ID+`"}`, http.StatusOK)
	waitForTask(t, m, off.Tasks[0].ID, taskCancelled)
}

// Malformed JSON is a 400, and queues nothing.
func TestPrereqInstallBadJSONIs400(t *testing.T) {
	for _, body := range []string{`{"update":`, `{"update":"yes"}`, `[]`} {
		t.Run(body, func(t *testing.T) {
			m := newSDKManager(t, newPrereqRepo(t, false).URL())
			postJSON(t, m, "/api/prereq/install", body, http.StatusBadRequest)
			var list taskList
			decode(t, call(t, m, http.MethodGet, "/api/tasks", "", nil), &list)
			if len(list.Tasks) != 0 {
				t.Errorf("tasks = %+v after a bad body, want none", list.Tasks)
			}
		})
	}
}
