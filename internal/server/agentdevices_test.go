package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// agentDevSetup returns a manager with agent access on, a stopped template
// "pixel-template" approved as "Pixel-Template" (mixed case, to show matching
// ignores case), and room for eight running devices. Nothing is dashboard
// protected, so the test helpers reach every route.
func agentDevSetup(t *testing.T) (*Manager, Device) {
	t.Helper()
	m, _ := newTestServer(t)
	tpl := createViaAPI(t, m, "pixel-template")
	enableAgents(t, m, true, "Pixel-Template")
	m.mu.Lock()
	m.cfg.MaxRunning = 8
	m.mu.Unlock()
	return m, tpl
}

// agentTokenFor creates an agent token through the route and returns it.
func agentTokenFor(t *testing.T, m *Manager, name string) string {
	t.Helper()
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/agent-tokens", `{"name":"`+name+`"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Token string `json:"token"`
	}
	decode(t, rec, &out)
	if !strings.HasPrefix(out.Token, "da_") {
		t.Fatalf("token %q", out.Token)
	}
	return out.Token
}

// agentCallAs sends one request to an agent route with the agent token.
func agentCallAs(t *testing.T, m *Manager, token, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return callFrom(t, m, remoteHost, method, path, body, bearer(token))
}

// deviceCount returns how many devices the manager holds.
func deviceCount(m *Manager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.devices)
}

// leasedDevice gives an existing device a lease for owner and a state.
func leasedDevice(t *testing.T, m *Manager, name, owner string, state DeviceState) Device {
	t.Helper()
	d := createViaAPI(t, m, name)
	setLease(t, m, d.ID, &Lease{Owner: owner, OwnerID: ownerIDFor(m, owner), Expires: m.now().Add(time.Hour), Template: "pixel-template"})
	if _, err := m.update(d.ID, func(x *Device) { x.State = state }); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAgentDeviceCreateClonesApprovedTemplate(t *testing.T) {
	m, tpl := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")

	before := time.Now()
	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
		`{"template":"pixel-template","label":"ci","wait":false}`)
	wantStatus(t, rec, http.StatusAccepted)
	var v agentDeviceJSON
	decode(t, rec, &v)

	if !strings.HasPrefix(v.Name, "agent-ci-") || len(v.Name) != len("agent-ci-")+rand8Len {
		t.Errorf("name %q, want agent-ci-<8 characters>", v.Name)
	}
	if v.Phase != "booting" || v.State != "starting" {
		t.Errorf("phase %q state %q, want booting and starting", v.Phase, v.State)
	}
	if v.Template != "pixel-template" || v.Image != tpl.Image {
		t.Errorf("template %q image %q, want pixel-template and %q", v.Template, v.Image, tpl.Image)
	}
	if v.Serial == "" || v.Serial == tpl.Serial {
		t.Errorf("serial %q, template serial %q: want a new serial", v.Serial, tpl.Serial)
	}
	if v.SecondsLeft < 3590 || v.SecondsLeft > 3600 {
		t.Errorf("secondsLeft %d, want about 3600 (default 60 minutes)", v.SecondsLeft)
	}

	got, ok := deviceByID(m, v.ID)
	if !ok {
		t.Fatal("the new device is not in the manager")
	}
	if len(got.Tags) != 1 || got.Tags[0] != "agent" {
		t.Errorf("tags %v, want [agent]", got.Tags)
	}
	if got.Lease == nil || got.Lease.Owner != "bot" || got.Lease.OwnerID != ownerIDFor(m, "bot") || got.Lease.Template != "pixel-template" {
		t.Fatalf("lease %+v, want owner bot and template pixel-template", got.Lease)
	}
	if d := got.Lease.Expires.Sub(before); d < 59*time.Minute || d > 61*time.Minute {
		t.Errorf("lease ends %v after the request, want about 60 minutes", d)
	}
	if _, found := findActivity(activityEntries(t, m), actAgentCreate, v.Name, activitySuccess); !found {
		t.Error("no agent-create success entry")
	}

	cur, ok := deviceByID(m, tpl.ID)
	if !ok || cur.State != DeviceStopped || cur.Lease != nil || len(cur.Tags) != 0 {
		t.Errorf("template changed: %+v", cur)
	}
}

func TestAgentDeviceCreateWaitsUntilReady(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", `{"template":"pixel-template","label":"wait"}`)
	wantStatus(t, rec, http.StatusCreated)
	var v agentDeviceJSON
	decode(t, rec, &v)
	if v.Phase != "ready" || v.State != "running" {
		t.Fatalf("answer phase %q state %q, want ready and running", v.Phase, v.State)
	}
	got, ok := deviceByID(m, v.ID)
	if !ok || got.Port == 0 {
		t.Fatalf("device %+v: want a port once it runs", got)
	}
	if want := "emulator-" + strconv.Itoa(got.Port); v.AdbSerial != want {
		t.Errorf("adbSerial %q, want %q", v.AdbSerial, want)
	}
}

func TestAgentDeviceCreateTemplateChecks(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	createViaAPI(t, m, "pixel-other")
	running := createViaAPI(t, m, "pixel-running")
	if _, err := m.update(running.ID, func(d *Device) { d.State = DeviceRunning }); err != nil {
		t.Fatal(err)
	}
	enableAgents(t, m, true, "Pixel-Template", "ghost", "Pixel-Running")

	post := func(body string) *httptest.ResponseRecorder {
		return agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", body)
	}

	wantAgentError(t, post(`{"template":"pixel-other","wait":false}`), http.StatusForbidden, "forbidden")
	wantAgentError(t, post(`{"template":"ghost","wait":false}`), http.StatusNotFound, "not_found")

	rec := post(`{"template":"pixel-running","wait":false}`)
	if !strings.Contains(rec.Body.String(), "stop the template first") {
		t.Errorf("body %q does not tell the agent to stop the template", rec.Body.String())
	}
	wantAgentError(t, rec, http.StatusConflict, "conflict")

	wantAgentError(t, post(`{"label":"nothing"}`), http.StatusBadRequest, "bad_request")
	wantAgentError(t, post(`not json`), http.StatusBadRequest, "bad_request")

	// Case-insensitive match against the approved name and the device name.
	wantStatus(t, post(`{"template":"PIXEL-TEMPLATE","wait":false}`), http.StatusAccepted)
}

func TestAgentDeviceCreateCapacity(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	m.mu.Lock()
	m.cfg.MaxRunning = 1
	m.mu.Unlock()
	addAgentDevice(t, m, "busy-one", DeviceRunning)
	before := deviceCount(m)

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", `{"template":"pixel-template","wait":false}`)
	wantAgentError(t, rec, http.StatusConflict, "capacity")
	if after := deviceCount(m); after != before {
		t.Errorf("a refused create changed the device count from %d to %d", before, after)
	}
}

func TestAgentDeviceLeaseLengthIsCapped(t *testing.T) {
	m, _ := agentDevSetup(t) // config max is 120 minutes
	token := agentTokenFor(t, m, "bot")
	cases := []struct {
		label string
		body  string
		want  int // minutes
	}{
		{"t1", `{"template":"pixel-template","label":"t1","wait":false}`, 60},
		{"t2", `{"template":"pixel-template","label":"t2","ttlMinutes":15,"wait":false}`, 15},
		{"t3", `{"template":"pixel-template","label":"t3","ttlMinutes":9999,"wait":false}`, 120},
		{"t4", `{"template":"pixel-template","label":"t4","ttlMinutes":0,"wait":false}`, 60},
		{"t5", `{"template":"pixel-template","label":"t5","ttlMinutes":-5,"wait":false}`, 60},
	}
	for _, c := range cases {
		rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", c.body)
		wantStatus(t, rec, http.StatusAccepted)
		var v agentDeviceJSON
		decode(t, rec, &v)
		want := c.want * 60
		if v.SecondsLeft < want-10 || v.SecondsLeft > want {
			t.Errorf("%s: secondsLeft %d, want about %d", c.label, v.SecondsLeft, want)
		}
	}
}

func TestAgentDeviceLabelIsSanitised(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", `{"template":"pixel-template","label":"a b/c!","wait":false}`)
	wantStatus(t, rec, http.StatusAccepted)
	var v agentDeviceJSON
	decode(t, rec, &v)
	if !strings.HasPrefix(v.Name, "agent-abc-") {
		t.Errorf("name %q, want prefix agent-abc-", v.Name)
	}
}

func TestAgentDeviceCreateFailedStartKeepsLeasedDevice(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	// Without the emulator program the start fails after the clone.
	if err := os.Remove(filepath.Join(m.sdkRoot, "emulator", "emulator")); err != nil {
		t.Fatal(err)
	}

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", `{"template":"pixel-template","label":"nostart","wait":false}`)
	wantStatus(t, rec, http.StatusInternalServerError)
	var v agentFailure
	decode(t, rec, &v)
	if v.Code != "internal" || v.Error == "" || !strings.HasPrefix(v.Name, "agent-nostart-") {
		t.Fatalf("failure answer %+v, want code internal, an error and the device name", v)
	}
	got, ok := deviceByID(m, v.ID)
	if !ok {
		t.Fatal("the device was removed after the failed start; its lease should clean it up later")
	}
	if got.Lease == nil || got.Lease.Owner != "bot" {
		t.Errorf("lease %+v, want owner bot", got.Lease)
	}
}

func TestAgentDeviceOwnerSeesOnlyOwnDevices(t *testing.T) {
	m, _ := agentDevSetup(t)
	alice := agentTokenFor(t, m, "alice")
	bob := agentTokenFor(t, m, "bob")

	rec := agentCallAs(t, m, alice, http.MethodPost, "/api/agent/devices", `{"template":"pixel-template","label":"alice","wait":false}`)
	wantStatus(t, rec, http.StatusAccepted)
	var v agentDeviceJSON
	decode(t, rec, &v)
	path := "/api/agent/devices/" + v.Name

	wantAgentError(t, agentCallAs(t, m, bob, http.MethodGet, path, ""), http.StatusNotFound, "not_found")
	wantAgentError(t, agentCallAs(t, m, bob, http.MethodGet, path+"/wait?timeoutSec=1", ""), http.StatusNotFound, "not_found")

	bobList := agentCallAs(t, m, bob, http.MethodGet, "/api/agent/devices", "")
	wantStatus(t, bobList, http.StatusOK)
	if !strings.Contains(bobList.Body.String(), `"devices":[]`) {
		t.Errorf("bob's list %s, want no devices", bobList.Body.String())
	}

	wantStatus(t, agentCallAs(t, m, alice, http.MethodGet, path, ""), http.StatusOK)
	aliceList := agentCallAs(t, m, alice, http.MethodGet, "/api/agent/devices", "")
	wantStatus(t, aliceList, http.StatusOK)
	var out struct {
		Devices []agentDeviceJSON `json:"devices"`
	}
	decode(t, aliceList, &out)
	if len(out.Devices) != 1 || out.Devices[0].Name != v.Name {
		t.Errorf("alice's list %+v, want only %s", out.Devices, v.Name)
	}
}

func TestAgentDeviceWaitReturnsWhenRunning(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := leasedDevice(t, m, "waiter", "bot", DeviceStarting)
	go func() {
		time.Sleep(300 * time.Millisecond)
		_, _ = m.update(d.ID, func(x *Device) { x.State = DeviceRunning })
	}()

	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/waiter/wait?timeoutSec=10", "")
	wantStatus(t, rec, http.StatusOK)
	var v agentDeviceJSON
	decode(t, rec, &v)
	if v.Phase != "ready" {
		t.Errorf("phase %q, want ready", v.Phase)
	}
}

func TestAgentDeviceWaitReturnsWhenFailed(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := leasedDevice(t, m, "broken", "bot", DeviceStarting)
	if _, err := m.update(d.ID, func(x *Device) { x.State = DeviceError; x.Error = "boot failed" }); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/broken/wait?timeoutSec=10", "")
	wantStatus(t, rec, http.StatusOK)
	var v agentDeviceJSON
	decode(t, rec, &v)
	if v.Phase != "failed" || v.Error != "boot failed" {
		t.Errorf("phase %q error %q, want failed and the device error", v.Phase, v.Error)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("the wait did not return at once for a failed device")
	}
}

func TestAgentDeviceWaitTimesOutWith200(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	leasedDevice(t, m, "slow", "bot", DeviceStarting)

	start := time.Now()
	rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/slow/wait?timeoutSec=1", "")
	wantStatus(t, rec, http.StatusOK)
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Errorf("the wait returned after %v, want about 1 s", elapsed)
	}
	var v agentDeviceJSON
	decode(t, rec, &v)
	if v.Phase != "booting" {
		t.Errorf("phase %q, want booting", v.Phase)
	}
}

func TestAgentDeviceWaitRejectsBadTimeout(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	leasedDevice(t, m, "bad-timeout", "bot", DeviceStopped)
	for _, q := range []string{"0", "301", "abc", "1.5", "-3"} {
		rec := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/bad-timeout/wait?timeoutSec="+q, "")
		wantAgentError(t, rec, http.StatusBadRequest, "bad_request")
	}
}

func TestAgentDeviceDisabledIsRefusedFirst(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	enableAgents(t, m, false, "Pixel-Template")

	wantAgentError(t, agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", "not json"), http.StatusForbidden, "agent_api_disabled")
	wantAgentError(t, agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices", ""), http.StatusForbidden, "agent_api_disabled")
	wantAgentError(t, agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/x/wait", ""), http.StatusForbidden, "agent_api_disabled")
}

func TestAgentDeviceHelpers(t *testing.T) {
	labels := map[string]string{
		"":                 "dev",
		"!!!":              "dev",
		"a b/c!":           "abc",
		"my_dev-1":         "my_dev-1",
		"abcdefghijklmnop": "abcdefghijkl",
		"ünï":              "n",
	}
	for in, want := range labels {
		if got := sanitiseAgentLabel(in); got != want {
			t.Errorf("sanitiseAgentLabel(%q) = %q, want %q", in, got, want)
		}
	}

	if got := agentLeaseMinutes(nil, 120); got != 60 {
		t.Errorf("default lease with max 120 = %d, want 60", got)
	}
	if got := agentLeaseMinutes(nil, 30); got != 30 {
		t.Errorf("default lease with max 30 = %d, want 30", got)
	}
	// A zero or negative ttl is the default (60), not the max; only a value above
	// the max is cut to the max.
	for _, c := range []struct{ ttl, want int }{{15, 15}, {120, 120}, {0, 60}, {-5, 60}, {121, 120}} {
		ttl := c.ttl
		if got := agentLeaseMinutes(&ttl, 120); got != c.want {
			t.Errorf("ttl %d with max 120 = %d, want %d", c.ttl, got, c.want)
		}
	}

	phases := map[DeviceState]string{
		DeviceStarting: "booting",
		DeviceRunning:  "ready",
		DeviceError:    "failed",
		DeviceStopped:  "stopped",
		DeviceStopping: "stopped",
	}
	for state, want := range phases {
		if got := agentPhase(state); got != want {
			t.Errorf("agentPhase(%s) = %q, want %q", state, got, want)
		}
	}

	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	expires := now.Add(90 * time.Second)
	running := Device{
		Name: "r", ID: "d-r", State: DeviceRunning, Port: 5554, Serial: "SER1", Image: "img",
		Lease: &Lease{Owner: "bot", Expires: expires, Template: "tpl"},
	}
	v := agentDeviceView(running, now)
	if v.AdbSerial != "emulator-5554" || v.SecondsLeft != 90 || v.Phase != "ready" || v.Template != "tpl" || !v.LeaseExpires.Equal(expires) {
		t.Errorf("view of a running device = %+v", v)
	}
	starting := running
	starting.State, starting.Port = DeviceStarting, 5556
	if got := agentDeviceView(starting, now).AdbSerial; got != "emulator-5556" {
		t.Errorf("adbSerial of a starting device = %q", got)
	}
	stopped := running
	stopped.State = DeviceStopped
	if got := agentDeviceView(stopped, now).AdbSerial; got != "" {
		t.Errorf("adbSerial of a stopped device = %q, want empty", got)
	}
	noPort := running
	noPort.Port = 0
	if got := agentDeviceView(noPort, now).AdbSerial; got != "" {
		t.Errorf("adbSerial with port 0 = %q, want empty", got)
	}
	expired := running
	expired.Lease = &Lease{Owner: "bot", Expires: now.Add(-time.Minute)}
	if got := agentDeviceView(expired, now).SecondsLeft; got != 0 {
		t.Errorf("secondsLeft of an expired lease = %d, want 0", got)
	}

	for raw, wantOK := range map[string]bool{"": true, "1": true, "300": true, "0": false, "301": false, "x": false} {
		_, ok := agentWaitSeconds(raw)
		if ok != wantOK {
			t.Errorf("agentWaitSeconds(%q) ok = %v, want %v", raw, ok, wantOK)
		}
	}
}

// cloneNamesOnDisk lists the AVD files of the agent clones in the AVD home.
func cloneNamesOnDisk(t *testing.T, m *Manager) []string {
	t.Helper()
	entries, err := os.ReadDir(m.emu.AVDHome)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "agent-") {
			out = append(out, e.Name())
		}
	}
	return out
}

// A failed lease save must not leave the clone behind: nothing would ever
// expire it, because it has no lease. The answer is 500.
func TestAgentDeviceCreateLeaseSaveFailureDeletesClone(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	before := deviceCount(m)

	real := agentSetLease
	agentSetLease = func(*Manager, string, func(*Device)) (Device, error) {
		return Device{}, errors.New("save refused by the test")
	}
	t.Cleanup(func() { agentSetLease = real })

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
		`{"template":"pixel-template","label":"lost","wait":false}`)
	wantStatus(t, rec, http.StatusInternalServerError)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "internal" {
		t.Errorf("code %q, want internal", out["code"])
	}
	if n := deviceCount(m); n != before {
		t.Errorf("%d devices, want %d: the clone was not deleted", n, before)
	}
	if names := cloneNamesOnDisk(t, m); len(names) != 0 {
		t.Errorf("clone files still on disk: %v", names)
	}
}

// When the slots fill between the capacity check and the start, the clone is
// deleted and the answer is 409 capacity (not a device kept without a process).
func TestAgentDeviceCreateSlotsFilledBeforeStartAnswers409(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	before := deviceCount(m)

	real := agentStartDevice
	agentStartDevice = func(mgr *Manager, id string, window bool) (Device, error) {
		// Another start takes the last slot: the limit is now reached.
		mgr.mu.Lock()
		mgr.cfg.MaxRunning = 0
		mgr.mu.Unlock()
		return real(mgr, id, window)
	}
	t.Cleanup(func() { agentStartDevice = real })

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
		`{"template":"pixel-template","label":"full","wait":false}`)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["code"] != "capacity" {
		t.Errorf("code %q, want capacity", out["code"])
	}
	if n := deviceCount(m); n != before {
		t.Errorf("%d devices, want %d: the clone was not deleted", n, before)
	}
	if names := cloneNamesOnDisk(t, m); len(names) != 0 {
		t.Errorf("clone files still on disk: %v", names)
	}
}

// ownerIDFor returns the principal ID of the token called name, which is the
// OwnerID a lease made for that token carries. A name with no token gets an ID
// that no token has.
func ownerIDFor(m *Manager, name string) string {
	m.agentMu.Lock()
	defer m.agentMu.Unlock()
	for _, tok := range m.agentToks {
		if tok.Name == name {
			return agentOwnerID(tok.Hash)
		}
	}
	return "no-token-" + name
}

// A new token that reuses the name of a revoked token is a new owner. It must
// not see the devices of the old one.
func TestAgentRecreatedTokenDoesNotSeeOldDevices(t *testing.T) {
	m, _ := agentDevSetup(t)
	old := agentTokenFor(t, m, "ci")
	rec := agentCallAs(t, m, old, http.MethodPost, "/api/agent/devices",
		`{"template":"pixel-template","label":"old","wait":false}`)
	wantStatus(t, rec, http.StatusAccepted)
	var v agentDeviceJSON
	decode(t, rec, &v)

	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"ci"}`, nil), http.StatusOK)
	fresh := agentTokenFor(t, m, "ci")

	list := agentCallAs(t, m, fresh, http.MethodGet, "/api/agent/devices", "")
	wantStatus(t, list, http.StatusOK)
	var out struct {
		Devices []agentDeviceJSON `json:"devices"`
	}
	decode(t, list, &out)
	if len(out.Devices) != 0 {
		t.Errorf("the new token lists %d devices, want none", len(out.Devices))
	}
	wantAgentError(t, agentCallAs(t, m, fresh, http.MethodGet, "/api/agent/devices/"+v.Name, ""), http.StatusNotFound, "not_found")
	wantAgentError(t, agentCallAs(t, m, fresh, http.MethodDelete, "/api/agent/devices/"+v.Name, ""), http.StatusNotFound, "not_found")
	if _, ok := deviceByID(m, v.ID); !ok {
		t.Error("the old device was removed by the new token's request")
	}
}

// A lease saved before OwnerID existed has no owner ID, so it matches no token,
// not even one with the lease's name.
func TestAgentLeaseWithoutOwnerIDMatchesNothing(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	d := createViaAPI(t, m, "legacy")
	setLease(t, m, d.ID, &Lease{Owner: "bot", Expires: m.now().Add(time.Hour), Template: "pixel-template"})

	wantAgentError(t, agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices/legacy", ""), http.StatusNotFound, "not_found")
	list := agentCallAs(t, m, token, http.MethodGet, "/api/agent/devices", "")
	wantStatus(t, list, http.StatusOK)
	var out struct {
		Devices []agentDeviceJSON `json:"devices"`
	}
	decode(t, list, &out)
	if len(out.Devices) != 0 {
		t.Errorf("list has %d devices, want none", len(out.Devices))
	}
}

// One token may hold maxAgentDevicesPerOwner devices in any state. The next
// create is 409 capacity. Another token has its own quota.
func TestAgentDeviceQuotaPerToken(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	for i := 0; i < maxAgentDevicesPerOwner; i++ {
		leasedDevice(t, m, "held-"+strconv.Itoa(i), "bot", DeviceStopped)
	}
	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", `{"template":"pixel-template","wait":false}`)
	wantAgentError(t, rec, http.StatusConflict, "capacity")
	if !strings.Contains(rec.Body.String(), "this token already has 8 devices; destroy one first") {
		t.Errorf("body %q does not say the quota is full", rec.Body.String())
	}
	other := agentTokenFor(t, m, "other")
	wantStatus(t, agentCallAs(t, m, other, http.MethodPost, "/api/agent/devices",
		`{"template":"pixel-template","wait":false}`), http.StatusAccepted)
}

// Two creates race for the last running slot. Only one may take it: the check
// and the start are one step under agentCreateMu.
func TestAgentConcurrentCreatesOnlyOneTakesTheSlot(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	m.mu.Lock()
	m.cfg.MaxRunning = 1
	m.mu.Unlock()

	const racers = 4
	codes := make(chan int, racers)
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-gate
			rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
				`{"template":"pixel-template","label":"race`+strconv.Itoa(i)+`","wait":false}`)
			codes <- rec.Code
		}(i)
	}
	close(gate)
	wg.Wait()
	close(codes)
	accepted, full := 0, 0
	for code := range codes {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			full++
		default:
			t.Errorf("a racing create answered %d", code)
		}
	}
	if accepted != 1 || full != racers-1 {
		t.Errorf("%d accepted and %d refused, want 1 and %d", accepted, full, racers-1)
	}
}

// A leased device is a clone, never a template. Even with its name in the
// config it is refused by create and not offered by info.
func TestAgentLeasedDeviceIsNeverATemplate(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	leasedDevice(t, m, "leased-clone", "bot", DeviceStopped)
	enableAgents(t, m, true, "leased-clone")

	rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices", `{"template":"leased-clone","wait":false}`)
	wantAgentError(t, rec, http.StatusForbidden, "forbidden")
	if !strings.Contains(rec.Body.String(), "template not approved") {
		t.Errorf("body %q, want 'template not approved'", rec.Body.String())
	}
	var info struct {
		Templates []agentTemplateView `json:"templates"`
	}
	decode(t, agentCallAs(t, m, token, http.MethodGet, "/api/agent/info", ""), &info)
	if len(info.Templates) != 0 {
		t.Errorf("info offers %d templates, want none", len(info.Templates))
	}
}

// The config keeps only names of devices that are not leased.
func TestKeepExistingTemplatesDropsLeasedDevices(t *testing.T) {
	devs := []Device{
		{Name: "pixel-template"},
		{Name: "agent-clone", Lease: &Lease{Owner: "bot", OwnerID: "x", Expires: time.Now().Add(time.Hour)}},
	}
	got := keepExistingTemplates(devs, []string{"Pixel-Template", "agent-clone", "ghost"})
	if len(got) != 1 || got[0] != "Pixel-Template" {
		t.Errorf("kept %v, want [Pixel-Template]", got)
	}
}

// Racing creates against the last free place of one token's quota: only one may
// take it. Running slots are plenty here, so the quota check alone must hold.
func TestAgentConcurrentCreatesRespectTheQuota(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	for i := 0; i < maxAgentDevicesPerOwner-1; i++ {
		leasedDevice(t, m, "quota-"+strconv.Itoa(i), "bot", DeviceStopped)
	}

	const racers = 4
	codes := make(chan int, racers)
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-gate
			rec := agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
				`{"template":"pixel-template","label":"quota`+strconv.Itoa(i)+`","wait":false}`)
			codes <- rec.Code
		}(i)
	}
	close(gate)
	wg.Wait()
	close(codes)
	accepted, refused := 0, 0
	for code := range codes {
		switch code {
		case http.StatusAccepted:
			accepted++
		case http.StatusConflict:
			refused++
		default:
			t.Errorf("a racing create answered %d", code)
		}
	}
	if accepted != 1 || refused != racers-1 {
		t.Errorf("%d accepted and %d refused, want 1 and %d", accepted, refused, racers-1)
	}
}
