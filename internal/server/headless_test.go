package server

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// A state file that lacks schedulerHeadless loads it as false, so the scheduler
// starts windows. A file that sets it keeps the saved value.
func TestSchedulerHeadlessDefaultsToFalseOnOldFiles(t *testing.T) {
	m := newTestManager(t)
	if err := os.WriteFile(m.statePath, []byte(`{"config":{"maxRunning":2}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.load(); err != nil {
		t.Fatal(err)
	}
	if m.cfg.SchedulerHeadless {
		t.Errorf("schedulerHeadless: got true for a file that lacks it, want false")
	}

	if err := os.WriteFile(m.statePath, []byte(`{"config":{"schedulerHeadless":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.load(); err != nil {
		t.Fatal(err)
	}
	if !m.cfg.SchedulerHeadless {
		t.Errorf("schedulerHeadless: saved true was not kept")
	}
}

func TestSetConfigSchedulerHeadlessAppliesAndValidates(t *testing.T) {
	m, _ := newTestServer(t)

	rec := call(t, m, http.MethodPost, "/api/config", `{"schedulerHeadless":true}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var cfg Config
	decode(t, rec, &cfg)
	if !cfg.SchedulerHeadless {
		t.Errorf("response schedulerHeadless: got false, want true")
	}
	got := call(t, m, http.MethodGet, "/api/config", "", nil)
	wantStatus(t, got, http.StatusOK)
	if !strings.Contains(got.Body.String(), `"schedulerHeadless":true`) {
		t.Errorf("GET /api/config lacks schedulerHeadless true: %s", got.Body.String())
	}
	saved, err := os.ReadFile(m.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), `"schedulerHeadless": true`) {
		t.Errorf("state file lacks schedulerHeadless true")
	}

	// Only a JSON boolean is accepted. A refused value changes nothing.
	for name, body := range map[string]string{
		"string true": `{"schedulerHeadless":"true"}`,
		"string no":   `{"schedulerHeadless":"no"}`,
		"number":      `{"schedulerHeadless":1}`,
		"array":       `{"schedulerHeadless":[true]}`,
	} {
		bad := call(t, m, http.MethodPost, "/api/config", body, nil)
		wantStatus(t, bad, http.StatusBadRequest)
		if !strings.Contains(bad.Body.String(), "schedulerHeadless") {
			t.Errorf("%s: error does not name the field: %s", name, bad.Body.String())
		}
	}
	m.mu.Lock()
	stillTrue := m.cfg.SchedulerHeadless
	m.mu.Unlock()
	if !stillTrue {
		t.Errorf("a refused value changed schedulerHeadless")
	}

	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"schedulerHeadless":false}`, nil), http.StatusOK)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.SchedulerHeadless {
		t.Errorf("schedulerHeadless false was not applied")
	}
}

// The scheduler starts its device with a window unless schedulerHeadless is set.
func TestSchedulerLaunchFollowsSchedulerHeadless(t *testing.T) {
	f := newSchedFixture(t, "a")
	f.m.schedulerTick()
	started := f.waitState("a", DeviceRunning)
	if !started.Window {
		t.Errorf("scheduler start with schedulerHeadless off: window false: %+v", started)
	}
	if args := lastEmulatorArgs(t, f.ctl); strings.Contains(args, "-no-window") || !strings.Contains(args, "-gpu host") {
		t.Errorf("scheduler window args = %q, want no -no-window and -gpu host", args)
	}

	g := newSchedFixture(t, "b")
	g.config(func(c *Config) { c.SchedulerHeadless = true })
	g.m.schedulerTick()
	headless := g.waitState("b", DeviceRunning)
	if headless.Window {
		t.Errorf("scheduler start with schedulerHeadless on: window true: %+v", headless)
	}
	if args := lastEmulatorArgs(t, g.ctl); !strings.Contains(args, "-no-window") {
		t.Errorf("scheduler headless args = %q, want -no-window", args)
	}
}

// A run with no window field starts a window. An explicit false is headless.
func TestRunWithoutWindowFieldStartsWindow(t *testing.T) {
	m, ctl := newTestServer(t)

	absent := createViaAPI(t, m, "run-absent")
	answer := runViaAPI(t, m, absent.ID)
	if !answer.Window {
		t.Errorf("run with no window field answered window false: %+v", answer)
	}
	w := waitFor(t, m, absent.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if !w.Window {
		t.Errorf("running device started without window field reports window false: %+v", w)
	}
	if args := lastEmulatorArgs(t, ctl); strings.Contains(args, "-no-window") || !strings.Contains(args, "-gpu host") {
		t.Errorf("run with no window field: args = %q, want a window", args)
	}

	explicit := createViaAPI(t, m, "run-false")
	rec := call(t, m, http.MethodPost, "/api/device/run", fmt.Sprintf(`{"id":%q,"window":false}`, explicit.ID), nil)
	wantStatus(t, rec, http.StatusOK)
	var off Device
	decode(t, rec, &off)
	if off.Window {
		t.Errorf("run with window false answered window true: %+v", off)
	}
	waitFor(t, m, explicit.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if args := lastEmulatorArgs(t, ctl); !strings.Contains(args, "-no-window") {
		t.Errorf("run with window false: args = %q, want -no-window", args)
	}

	wantStatus(t, call(t, m, http.MethodPost, "/api/device/run", `{"id":"d-x","window":"yes"}`, nil), http.StatusBadRequest)
}

// A restart with no window field keeps its old meaning: headless.
func TestRestartWithoutWindowFieldStaysHeadless(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "restart-absent")
	runWindowedViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning && x.Window })

	wantStatus(t, postID(t, m, "/api/device/restart", d.ID), http.StatusOK)
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning && !x.Window })
	if got.Window {
		t.Errorf("restart with no window field kept the window: %+v", got)
	}
	if args := lastEmulatorArgs(t, ctl); !strings.Contains(args, "-no-window") {
		t.Errorf("restart with no window field: args = %q, want -no-window", args)
	}
}
