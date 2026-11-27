package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// fakeClock is the scheduler tests' clock. It starts at 10:00 local time.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(hour, min int) *fakeClock {
	return &fakeClock{t: time.Date(2026, 11, 23, hour, min, 0, 0, time.Local)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func (c *fakeClock) Set(hour, min int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = time.Date(2026, 11, 23, hour, min, 0, 0, time.Local)
}

// schedFixture is a test server with a fake clock and the scheduler switched
// on: no daily hours, 5 minute interval, 10 minute window, one at a time.
type schedFixture struct {
	t     *testing.T
	m     *Manager
	clock *fakeClock
	ctl   string
	ids   map[string]string // name to id
}

func newSchedFixture(t *testing.T, names ...string) *schedFixture {
	t.Helper()
	m, ctl := newTestServer(t)
	f := &schedFixture{t: t, m: m, clock: newFakeClock(10, 0), ctl: ctl, ids: map[string]string{}}
	m.now = f.clock.Now
	m.mu.Lock()
	m.cfg.Paused = false
	m.cfg.DailyEnabled = false
	m.cfg.IntervalMinutes = 5
	m.cfg.WindowMinutes = 10
	m.cfg.MaxConcurrent = 1
	m.cfg.SchedulerMode = modeSequential
	m.mu.Unlock()
	for _, n := range names {
		f.ids[n] = createViaAPI(t, m, n).ID
	}
	return f
}

func (f *schedFixture) config(fn func(c *Config)) {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	fn(&f.m.cfg)
}

func (f *schedFixture) state(name string) DeviceState {
	d, ok := deviceByID(f.m, f.ids[name])
	if !ok {
		f.t.Fatalf("device %s is gone", name)
	}
	return d.State
}

func (f *schedFixture) waitState(name string, want DeviceState) Device {
	f.t.Helper()
	return waitFor(f.t, f.m, f.ids[name], 15*time.Second, func(d Device) bool { return d.State == want })
}

// states returns the names of the devices that are starting or running.
func (f *schedFixture) up() []string {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	var out []string
	for _, d := range f.m.devices {
		if d.State == DeviceStarting || d.State == DeviceRunning {
			out = append(out, d.Name)
		}
	}
	return out
}

// started returns the history entries in order as "name:trigger".
func (f *schedFixture) started() []string {
	f.m.mu.Lock()
	defer f.m.mu.Unlock()
	var out []string
	for _, e := range f.m.history {
		out = append(out, e.Name+":"+e.Trigger)
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestSchedulerSequentialRotation(t *testing.T) {
	f := newSchedFixture(t, "a", "b", "c")
	f.m.schedulerTick()
	f.waitState("a", DeviceRunning)
	for _, next := range []string{"b", "c", "a"} {
		f.clock.Advance(11 * time.Minute)
		f.m.schedulerTick() // stops the previous device, starts the next one
		f.waitState(next, DeviceRunning)
		for _, n := range []string{"a", "b", "c"} {
			if n != next {
				f.waitState(n, DeviceStopped)
			}
		}
	}
	eq(t, f.started(), []string{"a:scheduler", "b:scheduler", "c:scheduler", "a:scheduler"})
}

func TestSchedulerSequentialSkipsToNextEligible(t *testing.T) {
	f := newSchedFixture(t, "a", "b", "c")
	f.config(func(c *Config) { c.Excluded = []string{"B"} }) // case does not matter
	f.m.schedulerTick()
	f.waitState("a", DeviceRunning)
	f.clock.Advance(11 * time.Minute)
	f.m.schedulerTick()
	f.waitState("c", DeviceRunning)
	f.waitState("a", DeviceStopped)
	eq(t, f.started(), []string{"a:scheduler", "c:scheduler"})
}

func TestSchedulerRandomUsesSeededDraw(t *testing.T) {
	f := newSchedFixture(t, "a", "b", "c", "d")
	f.config(func(c *Config) { c.SchedulerMode = modeRandom; c.Excluded = []string{"a"} })
	var asked []int
	f.m.schedRand = func(n int) int { asked = append(asked, n); return n - 1 }
	f.m.schedulerTick()
	f.waitState("d", DeviceRunning)
	if len(asked) != 1 || asked[0] != 3 {
		t.Errorf("rand was asked %v, want one draw from 3 candidates", asked)
	}
	eq(t, f.started(), []string{"d:scheduler"})
}

func TestSchedulerStopsAtTheEndOfTheRunWindow(t *testing.T) {
	f := newSchedFixture(t, "a")
	f.m.schedulerTick()
	started := f.waitState("a", DeviceRunning)
	f.clock.Advance(9 * time.Minute)
	f.m.schedulerTick()
	if got := f.state("a"); got != DeviceRunning {
		t.Fatalf("stopped before the window ended: %s", got)
	}
	f.clock.Advance(2 * time.Minute)
	f.m.schedulerTick()
	f.waitState("a", DeviceStopped)
	waitGone(t, started.PID)
	f.m.mu.Lock()
	n := len(f.m.sched.Active)
	f.m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d owned entries left after the stop", n)
	}
}

func TestSchedulerIntervalIsTheGapBetweenStarts(t *testing.T) {
	f := newSchedFixture(t, "a", "b", "c")
	f.config(func(c *Config) { c.MaxConcurrent = 3; c.WindowMinutes = 60 })
	f.m.schedulerTick()
	f.clock.Advance(4 * time.Minute)
	f.m.schedulerTick()
	eq(t, f.up(), []string{"a"})
	f.clock.Advance(1 * time.Minute)
	f.m.schedulerTick()
	eq(t, f.up(), []string{"a", "b"})
	f.clock.Advance(1 * time.Minute)
	f.m.schedulerTick()
	eq(t, f.up(), []string{"a", "b"})
}

func TestSchedulerLimitIsTheSmallerOfMaxConcurrentAndMaxRunning(t *testing.T) {
	f := newSchedFixture(t, "a", "b", "c")
	f.config(func(c *Config) { c.MaxConcurrent = 3; c.MaxRunning = 2; c.WindowMinutes = 120 })
	for i := 0; i < 3; i++ {
		f.m.schedulerTick()
		f.clock.Advance(6 * time.Minute)
	}
	eq(t, f.up(), []string{"a", "b"})
}

func TestSchedulerCountsManualDevicesAgainstTheLimit(t *testing.T) {
	f := newSchedFixture(t, "a", "b")
	runViaAPI(t, f.m, f.ids["a"])
	f.m.schedulerTick()
	eq(t, f.up(), []string{"a"}) // max concurrent 1 is already used by hand
	f.config(func(c *Config) { c.MaxConcurrent = 2 })
	f.m.schedulerTick()
	eq(t, f.up(), []string{"a", "b"})
	eq(t, f.started(), []string{"a:manual", "b:scheduler"})
}

func TestSchedulerNeverPicksErrorOrExcludedDevices(t *testing.T) {
	f := newSchedFixture(t, "a", "b", "c")
	f.config(func(c *Config) { c.Excluded = []string{"a"} })
	f.m.updateLogged(f.ids["b"], func(d *Device) { d.State = DeviceError; d.Error = "boom" })
	f.m.schedulerTick()
	f.waitState("c", DeviceRunning)
	f.clock.Advance(11 * time.Minute)
	f.m.schedulerTick() // only c is eligible and it is stopping or just stopped
	f.waitState("c", DeviceStopped)
	if got := f.state("a"); got != DeviceStopped {
		t.Errorf("excluded device a is %s", got)
	}
	if got := f.state("b"); got != DeviceError {
		t.Errorf("failed device b is %s", got)
	}
	for _, e := range f.started() {
		if e != "c:scheduler" {
			t.Errorf("unexpected start %s", e)
		}
	}
}

func TestSchedulerLeavesManualDevicesAlone(t *testing.T) {
	f := newSchedFixture(t, "a")
	runViaAPI(t, f.m, f.ids["a"])
	f.waitState("a", DeviceRunning)
	f.clock.Advance(3 * time.Hour)
	f.config(func(c *Config) { c.DailyEnabled = true; c.DailyStart = "08:30"; c.DailyStop = "09:00" })
	f.m.schedulerTick() // past the window and outside the hours
	if got := f.state("a"); got != DeviceRunning {
		t.Errorf("manual device was touched: %s", got)
	}
}

func TestSchedulerRespectsAManualStopAndAManualRestart(t *testing.T) {
	f := newSchedFixture(t, "a", "b")
	f.config(func(c *Config) { c.MaxConcurrent = 2 })
	f.m.schedulerTick() // starts a
	f.waitState("a", DeviceRunning)
	postID(t, f.m, "/api/device/stop", f.ids["a"])
	f.waitState("a", DeviceStopped)
	f.m.schedulerTick()
	f.m.mu.Lock()
	for _, e := range f.m.sched.Active {
		if e.Name == "a" {
			t.Errorf("entry for the manually stopped device is still owned")
		}
	}
	f.m.mu.Unlock()

	// A device the scheduler started, restarted by hand, is manual from then on.
	f.clock.Advance(6 * time.Minute)
	f.m.schedulerTick() // starts b (the cursor was at a)
	f.waitState("b", DeviceRunning)
	rec := restartViaAPI(t, f.m, f.ids["b"], false)
	wantStatus(t, rec, http.StatusOK)
	got := waitFor(t, f.m, f.ids["b"], 15*time.Second, func(d Device) bool { return d.State == DeviceRunning })
	f.clock.Advance(30 * time.Minute)
	f.m.schedulerTick()
	if now, _ := deviceByID(f.m, f.ids["b"]); now.State != DeviceRunning || now.PID != got.PID {
		t.Errorf("manually restarted device was stopped: %+v", now)
	}
}

func TestSchedulerPauseAndResume(t *testing.T) {
	f := newSchedFixture(t, "a")
	f.config(func(c *Config) { c.Paused = true })
	f.m.schedulerTick()
	eq(t, f.up(), nil)

	wantStatus(t, call(t, f.m, http.MethodPost, "/api/config", `{"paused":false}`, nil), http.StatusOK)
	f.m.schedulerTick()
	f.waitState("a", DeviceRunning)

	// Paused again: the deadline passes but nothing is stopped until resume.
	wantStatus(t, call(t, f.m, http.MethodPost, "/api/config", `{"paused":true}`, nil), http.StatusOK)
	f.clock.Advance(time.Hour)
	f.m.schedulerTick()
	if got := f.state("a"); got != DeviceRunning {
		t.Fatalf("paused scheduler stopped a device: %s", got)
	}
	wantStatus(t, call(t, f.m, http.MethodPost, "/api/config", `{"paused":false}`, nil), http.StatusOK)
	f.m.schedulerTick()
	f.waitState("a", DeviceStopped)
}

func TestSchedulerDailyWindowStartsAndStops(t *testing.T) {
	f := newSchedFixture(t, "a")
	f.config(func(c *Config) {
		c.DailyEnabled = true
		c.DailyStart = "08:30"
		c.DailyStop = "22:00"
		c.WindowMinutes = 1440
	})
	f.clock.Set(7, 0)
	f.m.schedulerTick()
	eq(t, f.up(), nil)
	f.clock.Set(10, 0)
	f.m.schedulerTick()
	f.waitState("a", DeviceRunning)
	f.clock.Set(22, 0)
	f.m.schedulerTick() // the daily stop is exclusive
	f.waitState("a", DeviceStopped)
	f.clock.Set(23, 0)
	f.m.schedulerTick()
	eq(t, f.up(), nil)
}

func TestSchedulerDailyWindowAcrossMidnight(t *testing.T) {
	f := newSchedFixture(t, "a")
	f.config(func(c *Config) {
		c.DailyEnabled = true
		c.DailyStart = "22:00"
		c.DailyStop = "06:00"
		c.WindowMinutes = 1440
	})
	f.clock.Set(12, 0)
	f.m.schedulerTick()
	eq(t, f.up(), nil)
	f.clock.Set(23, 0)
	f.m.schedulerTick()
	f.waitState("a", DeviceRunning)
	f.clock.Set(3, 0) // next night, still inside
	f.m.schedulerTick()
	if got := f.state("a"); got != DeviceRunning {
		t.Fatalf("stopped inside an overnight window: %s", got)
	}
	f.clock.Set(6, 0)
	f.m.schedulerTick()
	f.waitState("a", DeviceStopped)
}

func TestInDailyWindow(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 23, h, m, 0, 0, time.Local) }
	for _, c := range []struct {
		start, stop string
		h, m        int
		want        bool
	}{
		{"08:30", "22:00", 8, 29, false},
		{"08:30", "22:00", 8, 30, true},
		{"08:30", "22:00", 21, 59, true},
		{"08:30", "22:00", 22, 0, false},
		{"22:00", "06:00", 23, 0, true},
		{"22:00", "06:00", 5, 59, true},
		{"22:00", "06:00", 6, 0, false},
		{"22:00", "06:00", 12, 0, false},
		{"09:00", "09:00", 3, 0, true},
		{"bad", "22:00", 3, 0, true},
	} {
		if got := inDailyWindow(at(c.h, c.m), c.start, c.stop); got != c.want {
			t.Errorf("%s-%s at %02d:%02d: got %v, want %v", c.start, c.stop, c.h, c.m, got, c.want)
		}
	}
}

func TestSchedulerStartFailureStillAdvancesTheCursor(t *testing.T) {
	f := newSchedFixture(t, "a", "b")
	f.config(func(c *Config) { c.MaxConcurrent = 2 })
	// Every start fails: the emulator exits at once.
	if err := os.WriteFile(filepath.Join(f.ctl, "exit_now"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.m.schedulerTick()
	f.waitState("a", DeviceError)
	f.clock.Advance(6 * time.Minute)
	f.m.schedulerTick()
	f.waitState("b", DeviceError) // a is in error and never picked, b is next
}

func TestSchedulerEndpoint(t *testing.T) {
	f := newSchedFixture(t, "a", "b")
	get := func() SchedulerView {
		rec := call(t, f.m, http.MethodGet, "/api/scheduler", "", nil)
		wantStatus(t, rec, http.StatusOK)
		var v SchedulerView
		decode(t, rec, &v)
		return v
	}
	f.config(func(c *Config) { c.Paused = true })
	v := get()
	if !v.Paused || v.Running || v.Next != nil || len(v.Active) != 0 || !v.WithinHours {
		t.Errorf("paused view: %+v", v)
	}
	f.config(func(c *Config) { c.Paused = false })
	v = get()
	if v.Paused || !v.Running || v.Next == nil || v.Next.Device != "a" || !v.Next.At.Equal(f.clock.Now()) {
		t.Errorf("resumed view: %+v next %+v", v, v.Next)
	}
	f.m.schedulerTick()
	f.waitState("a", DeviceRunning)
	v = get()
	if len(v.Active) != 1 || v.Active[0].Device != "a" || !v.Active[0].StopAt.Equal(f.clock.Now().Add(10*time.Minute)) {
		t.Errorf("active: %+v", v.Active)
	}
	// One at a time and a is running: the next start waits for a's stop time.
	if v.Next == nil || v.Next.Device != "b" || !v.Next.At.Equal(f.clock.Now().Add(10*time.Minute)) {
		t.Errorf("next while full: %+v", v.Next)
	}
	f.config(func(c *Config) { c.DailyEnabled = true; c.DailyStart = "11:00"; c.DailyStop = "12:00" })
	v = get()
	if v.WithinHours || v.Next != nil {
		t.Errorf("outside hours: %+v", v)
	}
	raw := call(t, f.m, http.MethodGet, "/api/scheduler", "", nil).Body.Bytes()
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"paused", "running", "next", "active", "withinHours"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("response has no %q", k)
		}
	}
}

func TestSchedulerRandomEndpointHasNoDeviceYet(t *testing.T) {
	f := newSchedFixture(t, "a", "b")
	f.config(func(c *Config) { c.SchedulerMode = modeRandom })
	f.m.mu.Lock()
	v := f.m.schedulerViewLocked(f.clock.Now())
	f.m.mu.Unlock()
	if v.Next == nil || v.Next.Device != "" {
		t.Errorf("random next: %+v", v.Next)
	}
}

func TestOldStateWithoutSchedulerLoads(t *testing.T) {
	m, _ := newTestServer(t)
	data, err := os.ReadFile(m.statePath)
	if err != nil {
		data = []byte(`{"config":{},"devices":[],"history":[]}`)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	delete(raw, "scheduler")
	out, _ := json.Marshal(raw)
	if err := os.WriteFile(m.statePath, out, 0o600); err != nil {
		t.Fatal(err)
	}
	m2, err := New(Options{Root: m.root, SDKRoot: m.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	if m2.sched.Active == nil || len(m2.sched.Active) != 0 || !m2.sched.LastStart.IsZero() {
		t.Errorf("scheduler state: %+v", m2.sched)
	}
}

func TestSchedulerOwnershipSurvivesARestart(t *testing.T) {
	m1, ctl := newTestServer(t)
	clock := newFakeClock(10, 0)
	m1.now = clock.Now
	d := createViaAPI(t, m1, "keep")
	qemu := startFakeQemu(t, "keep", 5554)
	writeRunRecord(t, m1.emu, "keep", qemu)
	writeTestFile(t, filepath.Join(ctl, "pid-5554"), strconv.Itoa(qemu)+"\n")
	m1.mu.Lock()
	i := indexOf(m1.devices, d.ID)
	m1.devices[i].State = DeviceRunning
	m1.devices[i].Port = 5554
	m1.devices[i].PID = qemu
	m1.cfg.Paused = false
	m1.cfg.DailyEnabled = false
	m1.sched.Active = []SchedStart{{Name: "keep", PID: qemu, StopAt: clock.Now().Add(10 * time.Minute)}}
	m1.sched.LastStart = clock.Now()
	m1.sched.LastPick = "keep"
	m1.mu.Unlock()
	saveForTest(t, m1)

	m2, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	m2.now = clock.Now
	m2.adoptPoll = 50 * time.Millisecond
	m2.reconcile()
	waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	m2.mu.Lock()
	v := m2.schedulerViewLocked(clock.Now())
	m2.mu.Unlock()
	if len(v.Active) != 1 || v.Active[0].Device != "keep" {
		t.Fatalf("owned devices after restart: %+v", v.Active)
	}
	m2.schedulerTick()
	if got, _ := deviceByID(m2, d.ID); got.State != DeviceRunning {
		t.Fatalf("stopped before its deadline: %s", got.State)
	}
	clock.Advance(11 * time.Minute)
	m2.schedulerTick()
	waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
}

func TestSchedulerLoopTicksAndStops(t *testing.T) {
	f := newSchedFixture(t, "a")
	f.m.schedEvery = 10 * time.Millisecond
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { f.m.schedulerLoop(ctx); close(done) }()
	f.waitState("a", DeviceRunning)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop")
	}
}
