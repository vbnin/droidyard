package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"droidyard"
)

// testHost is a loopback Host header, so the guards let test requests through.
const testHost = "127.0.0.1:9001"

func call(t *testing.T, m *Manager, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = testHost
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status: got %d, want %d (body %q)", rec.Code, status, rec.Body.String())
	}
}

func TestInfo(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/api/info", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var info struct {
		Version  string `json:"version"`
		Root     string `json:"root"`
		Listen   string `json:"listen"`
		HostArch string `json:"hostArch"`
	}
	decode(t, rec, &info)
	if info.Version != droidyard.Version {
		t.Errorf("version: got %q, want %q", info.Version, droidyard.Version)
	}
	if info.Root != m.root {
		t.Errorf("root: got %q, want %q", info.Root, m.root)
	}
	if info.Listen != defaultListen {
		t.Errorf("listen: got %q, want %q", info.Listen, defaultListen)
	}
	if info.HostArch != runtime.GOARCH {
		t.Errorf("hostArch: got %q, want %q", info.HostArch, runtime.GOARCH)
	}
}

func TestGetConfigReturnsDefault(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/api/config", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var cfg Config
	decode(t, rec, &cfg)
	if cfg.MaxRunning < minMaxRunning || cfg.MaxRunning > maxMaxRunning {
		t.Errorf("maxRunning %d outside [%d, %d]", cfg.MaxRunning, minMaxRunning, maxMaxRunning)
	}
}

func TestSetConfigPersistsAndPartialUpdateKeepsValue(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/config", `{"maxRunning":3}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var cfg Config
	decode(t, rec, &cfg)
	if cfg.MaxRunning != 3 {
		t.Errorf("response maxRunning: got %d, want 3", cfg.MaxRunning)
	}

	// An empty body changes nothing.
	rec = call(t, m, http.MethodPost, "/api/config", `{}`, nil)
	wantStatus(t, rec, http.StatusOK)
	decode(t, rec, &cfg)
	if cfg.MaxRunning != 3 {
		t.Errorf("after empty update: got %d, want 3", cfg.MaxRunning)
	}

	reloaded, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.cfg.MaxRunning != 3 {
		t.Errorf("saved maxRunning: got %d, want 3", reloaded.cfg.MaxRunning)
	}
}

func TestSetConfigRejectsBadInput(t *testing.T) {
	cases := map[string]string{
		"zero":          `{"maxRunning":0}`,
		"too large":     `{"maxRunning":33}`,
		"negative":      `{"maxRunning":-1}`,
		"not json":      `{"maxRunning":`,
		"wrong type":    `{"maxRunning":"four"}`,
		"empty body":    ``,
		"oversize body": `{"maxRunning":2,"pad":"` + strings.Repeat("x", maxConfigBody) + `"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(t)
			before := m.cfg
			rec := call(t, m, http.MethodPost, "/api/config", body, nil)
			wantStatus(t, rec, http.StatusBadRequest)
			var e map[string]string
			decode(t, rec, &e)
			if e["error"] == "" {
				t.Errorf("no error message in %q", rec.Body.String())
			}
			if !reflect.DeepEqual(m.cfg, before) {
				t.Errorf("config changed on a rejected request: %+v", m.cfg)
			}
		})
	}
}

func TestSetConfigRollsBackWhenSaveFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so the save cannot be forced to fail")
	}
	m := newTestManager(t)
	before := m.cfg
	if err := os.Chmod(m.root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(m.root, 0o700) })

	rec := call(t, m, http.MethodPost, "/api/config", `{"maxRunning":2}`, nil)
	wantStatus(t, rec, http.StatusInternalServerError)
	if !reflect.DeepEqual(m.cfg, before) {
		t.Errorf("config not rolled back: got %+v, want %+v", m.cfg, before)
	}
}

func TestDevicesEmptyIsArrayNotNull(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"devices":[]}` {
		t.Errorf("body: got %s, want {\"devices\":[]}", got)
	}
}

func TestDevicesListsStoredDevices(t *testing.T) {
	m := newTestManager(t)
	m.devices = append(m.devices, Device{
		ID: "d-1a2b3c", Name: "pixel-test", Image: "system-images;android-35;google_apis;arm64-v8a",
		Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Port: 5570, State: DeviceStopped,
		CreatedAt: time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC),
	})
	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Devices []map[string]any `json:"devices"`
	}
	decode(t, rec, &out)
	if len(out.Devices) != 1 {
		t.Fatalf("devices: got %d, want 1", len(out.Devices))
	}
	d := out.Devices[0]
	want := map[string]any{
		"id": "d-1a2b3c", "name": "pixel-test", "ramMB": float64(2048), "diskGB": float64(6),
		"port": float64(5570), "state": "stopped", "error": "", "createdAt": "2026-11-22T18:00:00Z",
	}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("device %s: got %v, want %v", k, d[k], v)
		}
	}
}

func TestReadmeAndChangelogAreServed(t *testing.T) {
	m := newTestManager(t)
	for path, ct := range map[string]string{
		"/api/readme":    "text/markdown",
		"/api/changelog": "text/markdown",
	} {
		rec := call(t, m, http.MethodGet, path, "", nil)
		wantStatus(t, rec, http.StatusOK)
		if !strings.HasPrefix(rec.Header().Get("Content-Type"), ct) {
			t.Errorf("%s content type: got %q", path, rec.Header().Get("Content-Type"))
		}
		if rec.Body.Len() == 0 {
			t.Errorf("%s is empty", path)
		}
	}
}

func TestIndexServesHTMLOnlyAtRoot(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Errorf("content type: got %q", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "DroidYard") {
		t.Errorf("index body lacks the product name")
	}
	wantStatus(t, call(t, m, http.MethodGet, "/no-such-page", "", nil), http.StatusNotFound)
}

func TestMethodsAreChecked(t *testing.T) {
	m := newTestManager(t)
	wantStatus(t, call(t, m, http.MethodPost, "/api/info", "", nil), http.StatusMethodNotAllowed)
	wantStatus(t, call(t, m, http.MethodGet, "/api/server/stop", "", nil), http.StatusMethodNotAllowed)
	wantStatus(t, call(t, m, http.MethodPut, "/api/config", `{}`, nil), http.StatusMethodNotAllowed)
}

func TestServerStopAnswersAndRequestsShutdown(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/server/stop", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out map[string]bool
	decode(t, rec, &out)
	if !out["stopping"] {
		t.Errorf("body: got %s", rec.Body.String())
	}
	select {
	case <-m.stopCh:
	default:
		t.Error("stop was not requested")
	}
}

func TestConfigDefaultsOnOldStateFile(t *testing.T) {
	root := t.TempDir()
	old := `{"config":{"maxRunning":3},"devices":[]}`
	writeTestFile(t, filepath.Join(root, stateFileName), old)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	want := defaultConfig()
	want.MaxRunning = 3
	if !reflect.DeepEqual(m.cfg, want) {
		t.Errorf("config: got %+v, want %+v", m.cfg, want)
	}
	if m.history == nil || len(m.history) != 0 {
		t.Errorf("history: %+v", m.history)
	}
	rec := call(t, m, http.MethodGet, "/api/config", "", nil)
	var raw map[string]any
	decode(t, rec, &raw)
	if v, ok := raw["excluded"].([]any); !ok || len(v) != 0 {
		t.Errorf("excluded: %#v", raw["excluded"])
	}
	if raw["paused"] != true || raw["dailyEnabled"] != true || raw["historyDays"] != float64(60) ||
		raw["dailyStart"] != "08:30" || raw["schedulerMode"] != "sequential" {
		t.Errorf("defaults missing: %v", raw)
	}
}

func TestConfigStoredValuesAreRepairedOnLoad(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName),
		`{"config":{"maxRunning":2,"historyDays":99999,"schedulerMode":"bogus","dailyStart":"25:99","listen":"nonsense","logPath":"relative"}}`)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	c := m.cfg
	if c.HistoryDays != maxHistoryDays || c.SchedulerMode != modeSequential || c.DailyStart != "08:30" || c.Listen != "" || c.LogPath != "" {
		t.Errorf("not repaired: %+v", c)
	}
}

func TestCorruptStateStillStopsStartup(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, stateFileName)
	writeTestFile(t, path, `{"config":`)
	if _, err := New(Options{Root: root}); err == nil {
		t.Fatal("corrupt state loaded")
	}
	if b, _ := os.ReadFile(path); string(b) != `{"config":` {
		t.Errorf("corrupt file was changed: %q", b)
	}
}

func TestSetConfigMergesManyFields(t *testing.T) {
	m := newTestManager(t)
	files := t.TempDir()
	logFile := filepath.Join(files, "da.log")
	writeTestFile(t, logFile, "log\n")
	certFile, keyFile := writeTestPair(t, files, time.Now(), selfSignedValidity)
	body := `{"serverLabel":"  Lab Mac ","listen":"127.0.0.1:9100","historyDays":99999,"logPath":"` + logFile + `",
		"tlsEnabled":true,"tlsCertPath":"` + certFile + `","tlsKeyPath":"` + keyFile + `","showAgentFeatures":true,
		"firstRunCompleted":true,"operatorRole":"SE","intervalMinutes":0,"windowMinutes":30,"maxConcurrent":99,
		"schedulerMode":"random","excluded":[" a ","b","a",""],"dailyEnabled":false,"dailyStart":"07:00","dailyStop":"23:15","paused":false}`
	rec := call(t, m, http.MethodPost, "/api/config", body, nil)
	wantStatus(t, rec, http.StatusOK)
	var c Config
	decode(t, rec, &c)
	want := Config{
		MaxRunning: m.cfg.MaxRunning, ServerLabel: "Lab Mac", Listen: "127.0.0.1:9100", HistoryDays: maxHistoryDays,
		LogPath: logFile, TLSEnabled: true, TLSCertPath: certFile, TLSKeyPath: keyFile,
		ShowAgentFeatures: true, FirstRunCompleted: true, OperatorRole: "SE",
		IntervalMinutes: 1, WindowMinutes: 30, MaxConcurrent: maxMaxRunning, SchedulerMode: modeRandom,
		Excluded: []string{"a", "b"}, DailyEnabled: false, DailyStart: "07:00", DailyStop: "23:15", Paused: false,
		AgentMaxLeaseMin: defaultAgentLeaseMin, AgentTemplates: []string{},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}

	// A later partial update keeps everything else and survives a restart.
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"paused":true}`, nil), http.StatusOK)
	want.Paused = true
	reloaded, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reloaded.cfg, want) {
		t.Errorf("reloaded %+v\nwant %+v", reloaded.cfg, want)
	}
}

func TestSetConfigFieldErrors(t *testing.T) {
	cases := map[string]struct{ body, field string }{
		"label too long": {`{"serverLabel":"` + strings.Repeat("x", 101) + `"}`, "serverLabel"},
		"role too long":  {`{"operatorRole":"` + strings.Repeat("x", 101) + `"}`, "operatorRole"},
		"bad listen":     {`{"listen":"nope"}`, "listen"},
		"bad port":       {`{"listen":"127.0.0.1:99999"}`, "listen"},
		"not loopback":   {`{"listen":"0.0.0.0:9001"}`, "listen"},
		"lan address":    {`{"listen":"192.168.1.5:9001"}`, "listen"},
		"relative log":   {`{"logPath":"logs/x.log"}`, "logPath"},
		"relative cert":  {`{"tlsCertPath":"c.pem"}`, "tlsCertPath"},
		"relative key":   {`{"tlsKeyPath":"k.pem"}`, "tlsKeyPath"},
		"bad mode":       {`{"schedulerMode":"chaos"}`, "schedulerMode"},
		"bad start":      {`{"dailyStart":"8:30"}`, "dailyStart"},
		"bad stop":       {`{"dailyStop":"24:00"}`, "dailyStop"},
		"bool as string": {`{"paused":"yes"}`, "paused"},
		"int as string":  {`{"historyDays":"60"}`, "historyDays"},
		"names as int":   {`{"excluded":5}`, "excluded"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(t)
			before := m.cfg
			// A valid field in the same body must not be applied either.
			body := strings.Replace(tc.body, "{", `{"serverLabel":"half",`, 1)
			if tc.field == "serverLabel" {
				body = tc.body
			}
			rec := call(t, m, http.MethodPost, "/api/config", body, nil)
			wantStatus(t, rec, http.StatusBadRequest)
			var e map[string]string
			decode(t, rec, &e)
			if !strings.Contains(e["error"], tc.field) {
				t.Errorf("error %q does not name %q", e["error"], tc.field)
			}
			if !reflect.DeepEqual(m.cfg, before) {
				t.Errorf("config changed: %+v", m.cfg)
			}
		})
	}
}

// saveAVDPathState writes a state.json whose only setting is avdPath.
func saveAVDPathState(t *testing.T, root, avdPath string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"config": map[string]string{"avdPath": avdPath}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, stateFileName), string(data))
}

// postAVDPath sends POST /api/config with the given avdPath, encoded as JSON
// so control characters reach the server exactly as written.
func postAVDPath(t *testing.T, m *Manager, avdPath string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]string{"avdPath": avdPath})
	if err != nil {
		t.Fatal(err)
	}
	return call(t, m, http.MethodPost, "/api/config", string(body), nil)
}

// setTestDevices replaces the device list the way the scheduler and reconcile
// do, under the manager lock.
func setTestDevices(m *Manager, devs []Device) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices = devs
}

func TestAVDPathValidation(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "a-file")
	writeTestFile(t, file, "not a folder")

	bad := []struct {
		name string
		path string
		want string // a fragment of the error message
	}{
		{"relative", "avd/devices", "absolute"},
		{"dot dot", "/a/../b", "clean"},
		{"trailing slash", "/a/", "clean"},
		{"control character", "/tmp/a\u0001b", "control"},
		{"newline", "/tmp/a\nb", "control"},
		{"NUL", "/tmp/a\u0000b", "control"},
		{"too long", "/" + strings.Repeat("a", 400), "at most 400"},
		{"file, not a folder", file, "folder"},
	}
	for _, tc := range bad {
		rec := postAVDPath(t, m, tc.path)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (body %q)", tc.name, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), "avdPath") || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: body %q does not name avdPath and %q", tc.name, rec.Body.String(), tc.want)
		}
		if m.cfg.AVDPath != "" {
			t.Errorf("%s: a refused path was saved: %q", tc.name, m.cfg.AVDPath)
		}
	}

	// 400 bytes is the limit, so a path of exactly that length is accepted.
	exact := "/" + strings.Repeat("abcdefgh/", 44) + "abc"
	if len(exact) != 400 {
		t.Fatalf("test path is %d bytes, want 400", len(exact))
	}
	wantStatus(t, postAVDPath(t, m, exact), http.StatusOK)

	// A folder that does not exist yet is allowed: the first device creates it.
	missing := filepath.Join(root, "not-yet")
	wantStatus(t, postAVDPath(t, m, missing), http.StatusOK)
	if m.cfg.AVDPath != missing {
		t.Errorf("saved avdPath = %q, want %q", m.cfg.AVDPath, missing)
	}

	// An existing directory is allowed.
	existing := t.TempDir()
	wantStatus(t, postAVDPath(t, m, existing), http.StatusOK)

	// An empty value clears the setting back to Root/avd.
	wantStatus(t, postAVDPath(t, m, ""), http.StatusOK)
	if m.cfg.AVDPath != "" {
		t.Errorf("empty avdPath did not clear: %q", m.cfg.AVDPath)
	}
}

func TestAVDPathPostAppliesOnRestartOnly(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	before := m.emu.AVDHome
	target := filepath.Join(t.TempDir(), "avd-later")
	wantStatus(t, postAVDPath(t, m, target), http.StatusOK)
	if m.emu.AVDHome != before {
		t.Errorf("active AVD folder changed to %q before a restart", m.emu.AVDHome)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("saving the path created it (err %v); it must wait for a start", err)
	}

	// The saved value is read at the next start.
	var raw map[string]any
	decode(t, call(t, m, http.MethodGet, "/api/config", "", nil), &raw)
	if raw["avdPath"] != target {
		t.Errorf("GET /api/config avdPath = %#v, want %q", raw["avdPath"], target)
	}
	m2, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m2.emu.AVDHome != target {
		t.Errorf("after restart emu.AVDHome = %q, want %q", m2.emu.AVDHome, target)
	}
}

func TestAVDPathInfoFields(t *testing.T) {
	root := t.TempDir()
	saved := t.TempDir()
	saveAVDPathState(t, root, saved)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		AVDPath      string `json:"avdPath"`
		AVDSavedPath string `json:"avdSavedPath"`
	}
	decode(t, call(t, m, http.MethodGet, "/api/info", "", nil), &info)
	if info.AVDPath != saved || info.AVDSavedPath != saved {
		t.Fatalf("info = %+v, want both %q", info, saved)
	}

	// After a change the in-use folder stays and the saved one moves on.
	next := filepath.Join(t.TempDir(), "next")
	wantStatus(t, postAVDPath(t, m, next), http.StatusOK)
	decode(t, call(t, m, http.MethodGet, "/api/info", "", nil), &info)
	if info.AVDPath != saved {
		t.Errorf("avdPath = %q, want the active %q until restart", info.AVDPath, saved)
	}
	if info.AVDSavedPath != next {
		t.Errorf("avdSavedPath = %q, want %q", info.AVDSavedPath, next)
	}

	// With nothing saved both fields show the default, and the saved one is
	// an empty string, not missing.
	m3, err := New(Options{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	decode(t, call(t, m3, http.MethodGet, "/api/info", "", nil), &raw)
	if raw["avdPath"] != filepath.Join(m3.root, "avd") {
		t.Errorf("avdPath = %#v, want the default folder", raw["avdPath"])
	}
	if v, ok := raw["avdSavedPath"]; !ok || v != "" {
		t.Errorf("avdSavedPath = %#v (present %v), want empty string", v, ok)
	}
}

func TestAVDPathChangeRefusedWhileDevicesExist(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(t.TempDir(), "first")
	wantStatus(t, postAVDPath(t, m, first), http.StatusOK)

	// A device exists, so changing the folder is refused with 409 and the
	// message the user sees.
	setTestDevices(m, []Device{{Name: "pixel-8"}})
	second := filepath.Join(t.TempDir(), "second")
	rec := postAVDPath(t, m, second)
	wantStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), avdFolderInUseMsg) {
		t.Errorf("body %q does not carry %q", rec.Body.String(), avdFolderInUseMsg)
	}
	if m.cfg.AVDPath != first {
		t.Errorf("refused change was saved: avdPath = %q, want %q", m.cfg.AVDPath, first)
	}
	m2, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m2.cfg.AVDPath != first {
		t.Errorf("state file changed after refused change: %q", m2.cfg.AVDPath)
	}

	// Sending the value that is already saved is not a change.
	wantStatus(t, postAVDPath(t, m, first), http.StatusOK)

	// Other settings still save while devices exist.
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"maxRunning":2}`, nil), http.StatusOK)
	if m.cfg.MaxRunning != 2 {
		t.Errorf("maxRunning = %d, want 2", m.cfg.MaxRunning)
	}

	// Clearing the device list lets the change through.
	setTestDevices(m, nil)
	wantStatus(t, postAVDPath(t, m, second), http.StatusOK)
	if m.cfg.AVDPath != second {
		t.Errorf("avdPath = %q, want %q", m.cfg.AVDPath, second)
	}
}

func TestAVDPathFirstSetWhileDevicesExist(t *testing.T) {
	// Going from the default (no saved value) to a folder is a change too.
	m := newTestManager(t)
	setTestDevices(m, []Device{{Name: "pixel-8"}})
	wantStatus(t, postAVDPath(t, m, t.TempDir()), http.StatusConflict)
	if m.cfg.AVDPath != "" {
		t.Errorf("avdPath = %q, want the default (empty)", m.cfg.AVDPath)
	}
}
