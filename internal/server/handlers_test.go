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
