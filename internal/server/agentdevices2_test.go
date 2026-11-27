package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/adbctl"
)

// agentRunningDevice gives a leased device to owner in state running, backed by
// the fake adb. It returns the device and the fake.
func agentRunningDevice(t *testing.T, m *Manager, name, owner string) (Device, *fakeADB) {
	t.Helper()
	d := leasedDevice(t, m, name, owner, DeviceRunning)
	fake := &fakeADB{}
	m.adbRunner = func(Device) adbctl.Runner { return fake }
	return d, fake
}

func TestAgentBuildCommand(t *testing.T) {
	cases := []struct {
		name    string
		command string
		cwd     string
		env     map[string]string
		want    string
	}{
		{"plain", "echo hi", "", nil, "( echo hi\n)"},
		{"cwd only", "ls", "/sdcard", nil, "cd '/sdcard' && ( ls\n)"},
		{"env only sorted", "run", "", map[string]string{"ZED": "2", "A_1": "x y"}, "export A_1='x y'; export ZED='2'; ( run\n)"},
		{"env and cwd", "getprop", "/sdcard", map[string]string{"A": "1"}, "export A='1'; cd '/sdcard' && ( getprop\n)"},
		{"single quote in value", "true", "", map[string]string{"K": "it's"}, `export K='it'\''s'; ( true` + "\n)"},
		{"single quote in cwd", "pwd", "/a'b", nil, `cd '/a'\''b' && ( pwd` + "\n)"},
		{"exit passes through the group", "echo x; exit 3", "", nil, "( echo x; exit 3\n)"},
		{"trailing comment cannot eat the closing paren", "echo x # note", "", nil, "( echo x # note\n)"},
		{"empty value", "true", "", map[string]string{"E": ""}, "export E=''; ( true\n)"},
	}
	for _, c := range cases {
		if got := buildAgentCommand(c.command, c.cwd, c.env); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAgentCheckExecInput(t *testing.T) {
	ptr := func(n int) *int { return &n }
	good := agentExecRequest{Command: "ls", Cwd: "/sdcard", Env: map[string]string{"A_1": "x", "_b": ""}}
	if sec, err := checkAgentExec(good); err != nil || sec != agentExecTimeoutDefaultSec {
		t.Errorf("good input: sec %d err %v", sec, err)
	}
	if sec, err := checkAgentExec(agentExecRequest{Command: "ls", TimeoutSec: ptr(1800)}); err != nil || sec != 1800 {
		t.Errorf("timeout 1800: sec %d err %v", sec, err)
	}
	bad := map[string]agentExecRequest{
		"empty command":         {Command: "  \n"},
		"NUL in command":        {Command: "ls\x00"},
		"timeout zero":          {Command: "ls", TimeoutSec: ptr(0)},
		"timeout 1801":          {Command: "ls", TimeoutSec: ptr(1801)},
		"relative cwd":          {Command: "ls", Cwd: "sdcard"},
		"cwd with newline":      {Command: "ls", Cwd: "/sdcard\nrm"},
		"cwd with NUL":          {Command: "ls", Cwd: "/sd\x00card"},
		"env key starts digit":  {Command: "ls", Env: map[string]string{"1A": "x"}},
		"env key with dash":     {Command: "ls", Env: map[string]string{"A-B": "x"}},
		"env key with space":    {Command: "ls", Env: map[string]string{"A B": "x"}},
		"env key empty":         {Command: "ls", Env: map[string]string{"": "x"}},
		"env value with NUL":    {Command: "ls", Env: map[string]string{"A": "x\x00"}},
		"too many env vars":     {Command: "ls", Env: manyEnv(33)},
		"command too long":      {Command: strings.Repeat("a", agentCommandMax+1)},
		"env too large":         {Command: "ls", Env: map[string]string{"A": strings.Repeat("v", agentEnvMaxBytes)}},
		"command plus wrapping": {Command: strings.Repeat("a", agentCommandMax)},
	}
	for name, in := range bad {
		if _, err := checkAgentExec(in); err == nil {
			t.Errorf("%s: accepted, want an error", name)
		}
	}
	if _, err := checkAgentExec(agentExecRequest{Command: strings.Repeat("a", agentCommandMax-16)}); err != nil {
		t.Errorf("a command just under the limit: %v", err)
	}
}

// manyEnv returns n variables named V0, V1, and so on.
func manyEnv(n int) map[string]string {
	env := map[string]string{}
	for i := 0; i < n; i++ {
		env["V"+strconv.Itoa(i)] = "1"
	}
	return env
}

func TestAgentExecOnRunningDevice(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	_, fake := agentRunningDevice(t, m, "exec-run", "bot")
	fake.reply = func([]string) (string, error) { return "hello\n__DY_EXIT__3", nil }

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/exec-run/exec",
		`{"command":"echo hello; exit 3","cwd":"/sdcard","env":{"A":"1"}}`)
	wantStatus(t, rec, http.StatusOK)
	var got execResponse
	decode(t, rec, &got)
	if got.Output != "hello\n" || got.ExitCode != 3 || got.TimedOut || got.Truncated {
		t.Errorf("exec answer: %+v", got)
	}
	calls := fake.recorded()
	if len(calls) != 1 || calls[0].args[0] != "shell" {
		t.Fatalf("adb calls %+v, want one shell call", calls)
	}
	if want := "export A='1'; cd '/sdcard' && ( echo hello; exit 3\n)"; !strings.Contains(calls[0].args[1], want) {
		t.Errorf("shell argument %q lacks %q", calls[0].args[1], want)
	}
}

func TestAgentExecRouteLimits(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	_, fake := agentRunningDevice(t, m, "exec-limits", "bot")
	fake.reply = func([]string) (string, error) { return "ok\n__DY_EXIT__0", nil }

	// A body larger than the small JSON cap is still read (the command can be 64 KiB).
	long := strings.Repeat("a", 60<<10)
	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/exec-limits/exec",
		`{"command":"echo `+long+`"}`)
	wantStatus(t, rec, http.StatusOK)

	for name, body := range map[string]string{
		"timeout 0":        `{"command":"ls","timeoutSec":0}`,
		"timeout 1801":     `{"command":"ls","timeoutSec":1801}`,
		"cwd no slash":     `{"command":"ls","cwd":"sdcard"}`,
		"cwd with newline": `{"command":"ls","cwd":"/a\nb"}`,
		"bad env key":      `{"command":"ls","env":{"1X":"y"}}`,
		"no command":       `{"timeoutSec":5}`,
		"not JSON":         `{"command":`,
	} {
		before := len(fake.recorded())
		rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/exec-limits/exec", body)
		wantStatus(t, rec, http.StatusBadRequest)
		if n := len(fake.recorded()); n != before {
			t.Errorf("%s: adb was called %d times for a refused request", name, n-before)
		}
		var out map[string]string
		decode(t, rec, &out)
		if out["code"] != "bad_request" {
			t.Errorf("%s: code %q, want bad_request", name, out["code"])
		}
	}
}

func TestAgentExecStoppedIsNotReady(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	leasedDevice(t, m, "exec-off", "bot", DeviceStopped)
	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/exec-off/exec", `{"command":"ls"}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "not_ready" {
		t.Errorf("code %q, want not_ready", out["code"])
	}
}

func TestAgentExecOtherOwnersDeviceIsNotFound(t *testing.T) {
	m, _ := agentDevSetup(t)
	bot := agentTokenFor(t, m, "bot")
	agentTokenFor(t, m, "other")
	_, fake := agentRunningDevice(t, m, "exec-theirs", "other")
	rec := agentCallAs(t, m, bot, http.MethodPost, "/api/agent/devices/exec-theirs/exec", `{"command":"ls"}`)
	wantStatus(t, rec, http.StatusNotFound)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for another owner's device", n)
	}
}

func TestAgentExtendAddsTimeAndCaps(t *testing.T) {
	m, _ := agentDevSetup(t) // max lease 120 minutes
	token := agentTokenFor(t, m, "bot")
	d := createViaAPI(t, m, "extend-me")
	setLease(t, m, d.ID, &Lease{Owner: "bot", OwnerID: ownerIDFor(m, "bot"), Expires: time.Now().Add(10 * time.Minute), Template: "pixel-template"})

	check := func(body string, wantMin, wantMax time.Duration) {
		t.Helper()
		before := time.Now()
		rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/extend-me/extend", body)
		wantStatus(t, rec, http.StatusOK)
		var v agentDeviceJSON
		decode(t, rec, &v)
		left := v.LeaseExpires.Sub(before)
		if left < wantMin || left > wantMax {
			t.Errorf("body %s: lease ends %v from now, want %v to %v", body, left, wantMin, wantMax)
		}
	}
	check(`{"ttlMinutes":30}`, 29*time.Minute, 31*time.Minute)
	check(`{"ttlMinutes":9999}`, 119*time.Minute, 121*time.Minute)
	check(``, 59*time.Minute, 61*time.Minute)
	check(`{"ttlMinutes":0}`, 59*time.Minute, 61*time.Minute)

	got, _ := deviceByID(m, d.ID)
	if got.Lease == nil || got.Lease.Owner != "bot" {
		t.Errorf("lease %+v after extend, want owner bot kept", got.Lease)
	}
}

func TestAgentExtendEndedLeaseIsConflict(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	agentTokenFor(t, m, "other")
	d := createViaAPI(t, m, "too-late")
	ended := &Lease{Owner: "bot", OwnerID: ownerIDFor(m, "bot"), Expires: m.now().Add(-time.Minute), Template: "pixel-template"}
	setLease(t, m, d.ID, ended)

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/too-late/extend", `{"ttlMinutes":30}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "conflict" || out["error"] != "lease already ended" {
		t.Errorf("answer %+v, want conflict with lease already ended", out)
	}
	got, _ := deviceByID(m, d.ID)
	if got.Lease == nil || !got.Lease.Expires.Equal(ended.Expires) {
		t.Errorf("lease changed to %+v", got.Lease)
	}

	other := agentCallAs(t, m, agentTokenFor(t, m, "nosy"), http.MethodPost, "/api/agent/devices/too-late/extend", `{}`)
	wantStatus(t, other, http.StatusNotFound)
}

func TestAgentDestroyStoppedDeviceRemovesDeviceAndAVD(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := leasedDevice(t, m, "gone-soon", "bot", DeviceStopped)
	if !avdOnDiskAt(m, "gone-soon") {
		t.Fatal("the AVD is not on disk before the destroy")
	}

	rec := agentCallAs(t, m, token, http.MethodDelete, "/api/agent/devices/gone-soon", "")
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Deleted bool   `json:"deleted"`
		Name    string `json:"name"`
	}
	decode(t, rec, &out)
	if !out.Deleted || out.Name != "gone-soon" {
		t.Errorf("answer %+v", out)
	}
	if _, ok := deviceByID(m, d.ID); ok {
		t.Error("the device is still there")
	}
	if avdOnDiskAt(m, "gone-soon") {
		t.Error("the AVD files are still on disk")
	}
	if _, ok := findActivity(activityEntries(t, m), actAgentDestroy, "gone-soon", activitySuccess); !ok {
		t.Error("no agent-destroy success entry")
	}
}

func TestAgentDestroyRunningDeviceStopsItFirst(t *testing.T) {
	m, _ := newTestServer(t)
	token := agentTokenFor(t, m, "bot")
	m.mu.Lock()
	m.cfg.AgentEnabled = true
	m.mu.Unlock()
	d := createViaAPI(t, m, "run-destroy")
	setLease(t, m, d.ID, &Lease{Owner: "bot", OwnerID: ownerIDFor(m, "bot"), Expires: m.now().Add(time.Hour), Template: "pixel-template"})
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	rec := agentCallAs(t, m, token, http.MethodDelete, "/api/agent/devices/run-destroy", "")
	wantStatus(t, rec, http.StatusOK)
	if _, ok := deviceByID(m, d.ID); ok {
		t.Error("the running device still exists")
	}
	if avdOnDiskAt(m, "run-destroy") {
		t.Error("the AVD files are still on disk")
	}
}

func TestAgentDestroyOtherOwnersDeviceIsNotFound(t *testing.T) {
	m, _ := agentDevSetup(t)
	bot := agentTokenFor(t, m, "bot")
	agentTokenFor(t, m, "other")
	d := leasedDevice(t, m, "theirs-del", "other", DeviceStopped)
	rec := agentCallAs(t, m, bot, http.MethodDelete, "/api/agent/devices/theirs-del", "")
	wantStatus(t, rec, http.StatusNotFound)
	if _, ok := deviceByID(m, d.ID); !ok {
		t.Error("another owner's device was deleted")
	}
}

func TestAgentScreenshotReturnsPNG(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	_, fake := agentRunningDevice(t, m, "shot", "bot")
	fake.reply = func([]string) (string, error) { return screenPNG, nil }

	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/shot/screenshot", "")
	wantStatus(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type %q, want image/png", ct)
	}
	if rec.Body.String() != screenPNG {
		t.Errorf("body %q, want the PNG bytes", rec.Body.String())
	}
	if got := fake.joined(); got != "exec-out screencap -p" {
		t.Errorf("adb calls %q", got)
	}
}

func TestAgentScreenshotStoppedIsNotReady(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	leasedDevice(t, m, "shot-off", "bot", DeviceStopped)
	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/shot-off/screenshot", "")
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "not_ready" {
		t.Errorf("code %q, want not_ready", out["code"])
	}
}

func TestAgentLogcatLinesAreValidated(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	_, fake := agentRunningDevice(t, m, "log", "bot")
	fake.reply = func([]string) (string, error) { return "line one\nline two\n__DY_EXIT__0", nil }

	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/log/logcat", "")
	wantStatus(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type %q, want text/plain", ct)
	}
	if rec.Body.String() != "line one\nline two\n" {
		t.Errorf("body %q", rec.Body.String())
	}
	if got := fake.joined(); !strings.Contains(got, "logcat -d -t 200") {
		t.Errorf("adb calls %q, want logcat -d -t 200", got)
	}

	rec = agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/log/logcat?lines=2000", "")
	wantStatus(t, rec, http.StatusOK)
	if got := fake.joined(); !strings.Contains(got, "logcat -d -t 2000") {
		t.Errorf("adb calls %q, want logcat -d -t 2000", got)
	}

	for _, q := range []string{"0", "2001", "abc", "-3"} {
		rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/log/logcat?lines="+q, "")
		wantStatus(t, rec, http.StatusBadRequest)
	}
}

func TestAgentLogcatStoppedIsNotReady(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	leasedDevice(t, m, "log-off", "bot", DeviceStopped)
	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/log-off/logcat", "")
	wantStatus(t, rec, http.StatusConflict)
}

// agentRouteList returns the agent routes of routeList as method and path pairs.
func agentRouteList(m *Manager) [][2]string {
	var out [][2]string
	for _, r := range m.routeList() {
		method, path, ok := strings.Cut(r.pattern, " ")
		if !ok || !strings.HasPrefix(path, agentPathPrefix) {
			continue
		}
		out = append(out, [2]string{method, path})
	}
	return out
}

func TestAgentGuideMentionsEveryRoute(t *testing.T) {
	m, _ := newTestServer(t)
	routes := agentRouteList(m)
	if len(routes) < 10 {
		t.Fatalf("only %d agent routes listed", len(routes))
	}
	guide := agentGuide
	for _, r := range routes {
		if !strings.Contains(guide, r[1]) {
			t.Errorf("the guide does not mention %s %s", r[0], r[1])
		}
	}
	if strings.Contains(guide, "coming in the next release") {
		t.Error("the guide still says a route is coming")
	}
}

func TestAgentOpenAPIListsEveryRoute(t *testing.T) {
	m, _ := newTestServer(t)
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(agentOpenAPI(), &doc); err != nil {
		t.Fatalf("openapi does not parse: %v", err)
	}
	for _, r := range agentRouteList(m) {
		method := strings.ToLower(r[0])
		if _, ok := doc.Paths[r[1]][method]; !ok {
			t.Errorf("openapi lacks %s %s", r[0], r[1])
		}
	}
}

// A token may have maxAgentInFlight exec, screenshot, logcat or wait requests
// running at once. The next one gets 429 at once, and a new one works after
// one of the four ends.
func TestAgentInFlightLimitPerToken(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	_, fake := agentRunningDevice(t, m, "busy", "bot")
	entered := make(chan struct{}, 32)
	release := make(chan struct{})
	var once sync.Once
	closeRelease := func() { once.Do(func() { close(release) }) }
	t.Cleanup(closeRelease)
	fake.reply = func([]string) (string, error) {
		entered <- struct{}{}
		<-release
		return "ok\n__DY_EXIT__0", nil
	}

	const path = "/api/agent/devices/busy/exec"
	var wg sync.WaitGroup
	for i := 0; i < maxAgentInFlight; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			agentCallAs(t, m, token, http.MethodPost, path, `{"command":"sleep 1"}`)
		}()
	}
	for i := 0; i < maxAgentInFlight; i++ {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatalf("only %d of %d requests reached adb", i, maxAgentInFlight)
		}
	}

	rec := agentCallAs(t, m, token, http.MethodPost, path, `{"command":"echo late"}`)
	wantAgentError(t, rec, http.StatusTooManyRequests, "capacity")
	if rec.Header().Get("Retry-After") != "1" {
		t.Errorf("Retry-After %q, want 1", rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(rec.Body.String(), "too many requests in flight for this token") {
		t.Errorf("body %q", rec.Body.String())
	}

	closeRelease()
	wg.Wait()
	wantStatus(t, agentCallAs(t, m, token, http.MethodPost, path, `{"command":"echo again"}`), http.StatusOK)
}

// The exec log names the device, the token and the command length. It never
// holds the command text.
func TestAgentExecLogHasNoCommandText(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	_, fake := agentRunningDevice(t, m, "log-exec", "bot")
	fake.reply = func([]string) (string, error) { return "ok\n__DY_EXIT__0", nil }

	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })

	const command = "echo TOP-SECRET-TOKEN-XYZ"
	wantStatus(t, agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/log-exec/exec",
		`{"command":"`+command+`"}`), http.StatusOK)
	line := buf.String()
	if strings.Contains(line, "TOP-SECRET") || strings.Contains(line, "echo") {
		t.Errorf("log holds the command text: %q", line)
	}
	for _, want := range []string{"log-exec", "bot", "command of " + strconv.Itoa(len(command)) + " bytes"} {
		if !strings.Contains(line, want) {
			t.Errorf("log %q lacks %q", line, want)
		}
	}
}

func TestAgentDeviceExtendRefusedWhenLeaseIsEnding(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := createViaAPI(t, m, "ending-flag")
	// The end is still in the future: only Ending makes the extend refuse.
	ending := &Lease{Owner: "bot", OwnerID: ownerIDFor(m, "bot"), Expires: m.now().Add(10 * time.Minute), Template: "pixel-template", Ending: true}
	setLease(t, m, d.ID, ending)

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/ending-flag/extend", `{"ttlMinutes":30}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "conflict" || out["error"] != "lease already ended" {
		t.Errorf("answer %+v, want conflict with lease already ended", out)
	}
	got, _ := deviceByID(m, d.ID)
	if got.Lease == nil || !got.Lease.Expires.Equal(ending.Expires) || !got.Lease.Ending {
		t.Errorf("lease changed to %+v", got.Lease)
	}
}

// An extend that gets in before the checker decides keeps the device, and the
// checker then skips it: nothing is marked and no agent-expire entry is written.
func TestAgentDeviceExtendBeforeCheckKeepsDevice(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := createViaAPI(t, m, "early-extend")
	setLease(t, m, d.ID, &Lease{Owner: "bot", OwnerID: ownerIDFor(m, "bot"), Expires: m.now().Add(5 * time.Minute), Template: "pixel-template"})

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/early-extend/extend", `{"ttlMinutes":30}`)
	wantStatus(t, rec, http.StatusOK)

	m.expireLease(d.ID)

	got, ok := deviceByID(m, d.ID)
	if !ok || !avdOnDiskAt(m, "early-extend") {
		t.Fatal("an extended device was deleted")
	}
	if got.Lease == nil || got.Lease.Ending {
		t.Errorf("lease %+v, want kept and not ending", got.Lease)
	}
	if _, found := findActivity(activityEntries(t, m), actAgentExpire, "early-extend", activitySuccess); found {
		t.Error("agent-expire entry for an extended lease")
	}
}

// The checker marks the lease ending, the extend then gets 409, and the checker
// deletes the device on its tick.
func TestAgentDeviceExtendAfterEndingMarkIsDeleted(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := createViaAPI(t, m, "late-extend")
	setLease(t, m, d.ID, &Lease{Owner: "bot", OwnerID: ownerIDFor(m, "bot"), Expires: m.now().Add(-time.Minute), Template: "pixel-template"})

	marked, ok, err := m.markLeaseEnding(d.ID)
	if err != nil || !ok || marked.Lease == nil || !marked.Lease.Ending {
		t.Fatalf("mark: marked %v err %v lease %+v", ok, err, marked.Lease)
	}

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices/late-extend/extend", `{"ttlMinutes":30}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "conflict" || out["error"] != "lease already ended" {
		t.Errorf("answer %+v, want conflict with lease already ended", out)
	}

	m.leaseTick()

	if _, ok := deviceByID(m, d.ID); ok {
		t.Fatal("the device whose lease was marked ending still exists")
	}
	if avdOnDiskAt(m, "late-extend") {
		t.Error("the AVD files are still on disk")
	}
	if _, found := findActivity(activityEntries(t, m), actAgentExpire, "late-extend", activitySuccess); !found {
		t.Error("no agent-expire success entry")
	}
}
