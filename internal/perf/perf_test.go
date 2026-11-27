package perf

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// topKey is the command the sampler runs for CPU use.
const topKey = "top -l 2 -n 0 -s 1"

// fakeHost answers commands from a map keyed by "name arg1 arg2". A key in
// fail returns an error instead.
type fakeHost struct {
	mu    sync.Mutex
	out   map[string]string
	fail  map[string]bool
	calls int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		out: map[string]string{
			"sysctl -n hw.memsize":      "25769803776\n",
			"sysctl -n hw.model":        "Mac16,8\n",
			"scutil --get ComputerName": "Example Mac\n",
			topKey:                      topCaptured,
			"vm_stat":                   vmStatCaptured,
			"sysctl -n kern.memorystatus_vm_pressure_level": "1\n",
		},
		fail: map[string]bool{},
	}
}

func (f *fakeHost) run(name string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.fail[key] {
		return nil, errors.New("fake failure for " + key)
	}
	out, ok := f.out[key]
	if !ok {
		return nil, fmt.Errorf("no canned output for %q", key)
	}
	return []byte(out), nil
}

func (f *fakeHost) set(key, out string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out[key] = out
	delete(f.fail, key)
}

func (f *fakeHost) setFail(key string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[key] = on
}

func (f *fakeHost) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func TestSamplerRefreshReadsEveryField(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	s.Refresh()
	got := s.Latest()
	want := Stats{
		CPUPercent: 20, // second top sample: 100 - 79.63 idle = 20.37, rounded
		RAMUsedGB:  21,
		RAMTotalGB: 24,
		Pressure:   PressureNormal,
		HostName:   "Example Mac",
		HostModel:  "Mac16,8",
	}
	if got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

func TestSamplerLatestRunsNoCommand(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	for range 100 {
		_ = s.Latest()
	}
	if n := h.callCount(); n != 0 {
		t.Errorf("Latest ran %d commands, want 0", n)
	}
}

func TestSamplerStartTakesFirstSampleSynchronously(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	if got := s.Latest(); got.HostModel != "Mac16,8" || got.RAMTotalGB != 24 {
		t.Errorf("after Start: %+v, want the first sample already stored", got)
	}
}

// TestSamplerStartDoesNotWaitForSlowFirstSample checks that a first sample
// slower than firstSampleWait does not hold up Start. The sample finishes in
// the background once released.
func TestSamplerStartDoesNotWaitForSlowFirstSample(t *testing.T) {
	saved := firstSampleWait
	firstSampleWait = 20 * time.Millisecond
	defer func() { firstSampleWait = saved }()

	h := newFakeHost()
	release := make(chan struct{})
	slow := func(name string, args ...string) ([]byte, error) {
		<-release
		return h.run(name, args...)
	}
	s := NewSampler(slow)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	start := time.Now()
	s.Start(ctx)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Start took %v while the first sample was blocked", d)
	}
	if got := s.Latest(); got.HostModel != "" {
		t.Errorf("before release: %+v, want no data yet", got)
	}

	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for s.Latest().HostModel == "" && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := s.Latest(); got.HostModel != "Mac16,8" || got.CPUPercent != 20 {
		t.Errorf("after release: %+v, want the sample to land", got)
	}
}

func TestSamplerKeepsLastGoodValueWhenACommandFails(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	s.Refresh()
	before := s.Latest()

	h.setFail("vm_stat", true)
	h.set(topKey, topIdleZero)
	s.Refresh()
	after := s.Latest()

	if after.RAMUsedGB != before.RAMUsedGB {
		t.Errorf("RAMUsedGB changed on a failed vm_stat: %v -> %v", before.RAMUsedGB, after.RAMUsedGB)
	}
	if after.CPUPercent != 100 {
		t.Errorf("CPU did not update while vm_stat failed: got %v, want 100", after.CPUPercent)
	}
}

func TestSamplerKeepsLastCPUWhenTopHasOneLine(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	s.Refresh()
	before := s.Latest().CPUPercent
	// One line is the since-boot average, so it is not taken as a live reading.
	h.set(topKey, "CPU usage: 1.00% user, 1.00% sys, 0.00% idle\n")
	s.Refresh()
	if got := s.Latest().CPUPercent; got != before {
		t.Errorf("CPU after a one-line top: got %v, want the last good %v", got, before)
	}
}

func TestSamplerRejectsBadPressureAndKeepsIt(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	s.Refresh()
	h.set("sysctl -n kern.memorystatus_vm_pressure_level", "9\n")
	s.Refresh()
	if got := s.Latest().Pressure; got != PressureNormal {
		t.Errorf("pressure after an unknown level: got %q, want the last good %q", got, PressureNormal)
	}
}

func TestSamplerHostNameFallsBackToOSName(t *testing.T) {
	h := newFakeHost()
	h.setFail("scutil --get ComputerName", true)
	s := NewSampler(h.run)
	s.Refresh()
	want, err := os.Hostname()
	if err != nil {
		t.Skip("no OS host name to compare with")
	}
	if got := s.Latest().HostName; got != want {
		t.Errorf("HostName: got %q, want the OS name %q", got, want)
	}
}

func TestSamplerRetriesFactsThatFailedOnce(t *testing.T) {
	h := newFakeHost()
	h.setFail("sysctl -n hw.memsize", true)
	h.setFail(topKey, true)
	s := NewSampler(h.run)
	s.Refresh()
	if got := s.Latest(); got.RAMTotalGB != 0 || got.CPUPercent != 0 {
		t.Fatalf("with no RAM size and no top output: %+v, want zeros", got)
	}

	h.setFail("sysctl -n hw.memsize", false)
	h.setFail(topKey, false)
	s.Refresh()
	got := s.Latest()
	if got.RAMTotalGB != 24 || got.CPUPercent != 20 {
		t.Errorf("after the facts came back: %+v, want RAMTotalGB 24 and CPUPercent 20", got)
	}
}

func TestSamplerStopsWhenContextIsCancelled(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	s.interval = 2 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for h.callCount() < 20 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.callCount() < 20 {
		t.Fatal("sampler did not refresh in the background")
	}

	cancel()
	// A refresh that was already running may finish, so give it a moment, then
	// the count must stop moving.
	time.Sleep(50 * time.Millisecond)
	settled := h.callCount()
	time.Sleep(50 * time.Millisecond)
	if n := h.callCount(); n != settled {
		t.Errorf("sampler ran %d more commands after cancel", n-settled)
	}
}

func TestSamplerLatestIsSafeDuringBackgroundRefresh(t *testing.T) {
	h := newFakeHost()
	s := NewSampler(h.run)
	s.interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	// Run with -race: reads of Latest race with the refresh goroutine if the
	// locking is wrong.
	for range 500 {
		_ = s.Latest()
	}
}

func TestExecRunRunsRealCommand(t *testing.T) {
	out, err := ExecRun("sysctl", "-n", "hw.model")
	if err != nil {
		t.Skipf("sysctl not usable here: %v", err)
	}
	if _, err := ParseHostModel(out); err != nil {
		t.Errorf("real hw.model: %v", err)
	}
}

// topIdleZero is a two-line top output with the CPU fully busy in the second sample.
const topIdleZero = "CPU usage: 1.00% user, 1.00% sys, 0.00% idle\nCPU usage: 50.00% user, 50.00% sys, 0.00% idle\n"
