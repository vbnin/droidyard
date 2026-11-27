package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/perf"
)

// cannedHost answers the host-stats commands from a map keyed by "name arg...".
// It counts calls, so a test can show that a request ran no command.
type cannedHost struct {
	mu    sync.Mutex
	out   map[string]string
	calls int
}

func (c *cannedHost) run(name string, args ...string) ([]byte, error) {
	key := strings.Join(append([]string{name}, args...), " ")
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	out, ok := c.out[key]
	if !ok {
		return nil, errors.New("no canned output for " + key)
	}
	return []byte(out), nil
}

func (c *cannedHost) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// newCannedHost returns output captured from the test Mac, except the
// ComputerName, which is a made-up name because this file is tracked.
func newCannedHost() *cannedHost {
	return &cannedHost{out: map[string]string{
		"sysctl -n hw.memsize":      "25769803776\n",
		"sysctl -n hw.model":        "Mac16,8\n",
		"scutil --get ComputerName": "Example Mac\n",
		"top -l 2 -n 0 -s 1":        "CPU usage: 12.42% user, 11.78% sys, 75.79% idle \nCPU usage: 14.47% user, 5.88% sys, 79.63% idle \n",
		"vm_stat":                   "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 5471.\nPages inactive: 186321.\nPages speculative: 1993.\n",
		"sysctl -n kern.memorystatus_vm_pressure_level": "1\n",
	}}
}

// withSampler replaces the manager's sampler with one fed by h and takes one sample.
func withSampler(t *testing.T, m *Manager, h *cannedHost) *perf.Sampler {
	t.Helper()
	s := perf.NewSampler(h.run)
	s.Refresh()
	m.sampler = s
	return s
}

func TestPerformanceReturnsLatestSample(t *testing.T) {
	m := newTestManager(t)
	withSampler(t, m, newCannedHost())

	rec := call(t, m, http.MethodGet, "/api/performance", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		CPUPercent float64 `json:"cpuPercent"`
		RAMUsedGB  float64 `json:"ramUsedGB"`
		RAMTotalGB float64 `json:"ramTotalGB"`
		Pressure   string  `json:"pressure"`
		Host       struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"host"`
	}
	decode(t, rec, &got)
	if got.CPUPercent != 20 || got.RAMUsedGB != 21 || got.RAMTotalGB != 24 {
		t.Errorf("numbers: got cpu %v, used %v, total %v", got.CPUPercent, got.RAMUsedGB, got.RAMTotalGB)
	}
	if got.Pressure != "normal" {
		t.Errorf("pressure: got %q, want normal", got.Pressure)
	}
	if got.Host.Name != "Example Mac" || got.Host.Model != "Mac16,8" {
		t.Errorf("host: got %+v", got.Host)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type: got %q", ct)
	}
}

func TestPerformanceRunsNoCommandPerRequest(t *testing.T) {
	m := newTestManager(t)
	h := newCannedHost()
	withSampler(t, m, h)
	before := h.callCount()
	for range 20 {
		wantStatus(t, call(t, m, http.MethodGet, "/api/performance", "", nil), http.StatusOK)
	}
	if n := h.callCount(); n != before {
		t.Errorf("20 requests ran %d commands, want 0", n-before)
	}
}

func TestPerformanceAnswersBeforeFirstSample(t *testing.T) {
	m := newTestManager(t)
	withSampler(t, m, &cannedHost{out: map[string]string{}}) // every command fails
	wantStatus(t, call(t, m, http.MethodGet, "/api/performance", "", nil), http.StatusOK)
}

func TestPerformanceRejectsOtherMethods(t *testing.T) {
	m := newTestManager(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		rec := call(t, m, method, "/api/performance", "", nil)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: status %d, want 405", method, rec.Code)
		}
	}
}

func TestPerformanceAllRAMUsedWhenNothingIsFree(t *testing.T) {
	// No free, inactive or speculative pages: used RAM equals total RAM.
	m := newTestManager(t)
	h := newCannedHost()
	h.out["vm_stat"] = "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 0.\nPages inactive: 0.\nPages speculative: 0.\n"
	withSampler(t, m, h)
	var got struct {
		RAMUsedGB float64 `json:"ramUsedGB"`
	}
	decode(t, call(t, m, http.MethodGet, "/api/performance", "", nil), &got)
	if got.RAMUsedGB != 24 {
		t.Errorf("all RAM used: got %v, want 24", got.RAMUsedGB)
	}
}

func TestListenAndServeTakesFirstPerformanceSample(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	m.sampler = perf.NewSampler(newCannedHost().run)
	m.perfHistory = perf.NewHistory(&fixedSource{cpu: 30}, func() string { return "/" }, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()

	base := "http://" + addr
	waitForAPI(t, base)
	resp, err := http.Get(base + "/api/performance")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct {
		CPUPercent float64 `json:"cpuPercent"`
		RAMTotalGB float64 `json:"ramTotalGB"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.CPUPercent != 20 || got.RAMTotalGB != 24 {
		t.Errorf("first request: got %+v, want the sample taken at startup", got)
	}
	// The history sampler is started too, and takes its first sample in the background.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, h := m.perfHistory.Snapshot(); len(h) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ListenAndServe did not start the history sampler")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Errorf("ListenAndServe: %v", err)
	}
}

// fixedSource is a perf.Source with fixed values.
type fixedSource struct{ cpu float64 }

func (f *fixedSource) CPUPercent() (float64, error)           { return f.cpu, nil }
func (f *fixedSource) VirtualMemory() (uint64, uint64, error) { return 8 << 30, 16 << 30, nil }
func (f *fixedSource) MemoryPressure() (string, error)        { return "normal", nil }
func (f *fixedSource) DiskUsage(string) (uint64, uint64, error) {
	return 50, 100, nil
}
func (f *fixedSource) DiskCounters() (uint64, uint64, error) { return 1, 2, nil }
func (f *fixedSource) Uptime() (uint64, error)               { return 7200, nil }

func TestPerformanceHasLatestAndHistoryKeys(t *testing.T) {
	m := newTestManager(t)
	withSampler(t, m, newCannedHost())

	// Before any history sample: latest is the zero sample, history is [] not null.
	rec := call(t, m, http.MethodGet, "/api/performance", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var raw map[string]json.RawMessage
	decode(t, rec, &raw)
	if string(raw["history"]) != "[]" {
		t.Errorf("empty history: got %s, want []", raw["history"])
	}
	for _, k := range []string{"cpuPercent", "ramUsedGB", "ramTotalGB", "pressure", "host", "latest", "history"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}

	m.perfHistory = perf.NewHistory(&fixedSource{cpu: 41}, func() string { return "/" }, nil)
	m.perfHistory.Sample()
	m.perfHistory.Sample()
	var got struct {
		CPUPercent float64 `json:"cpuPercent"`
		Latest     struct {
			CPUPercent      float64 `json:"cpuPercent"`
			CPUAvailable    bool    `json:"cpuAvailable"`
			MemoryTotalByte uint64  `json:"memoryTotalBytes"`
			VMDiskTotal     uint64  `json:"vmDiskTotalBytes"`
			Pressure        string  `json:"memoryPressure"`
			Uptime          uint64  `json:"uptimeSeconds"`
		} `json:"latest"`
		History []struct {
			CPUPercent float64 `json:"cpuPercent"`
		} `json:"history"`
	}
	decode(t, call(t, m, http.MethodGet, "/api/performance", "", nil), &got)
	if got.CPUPercent != 20 {
		t.Errorf("header cpuPercent: got %v, want 20 from the 3 s sampler", got.CPUPercent)
	}
	if len(got.History) != 2 || got.History[1].CPUPercent != 41 {
		t.Errorf("history: %+v", got.History)
	}
	l := got.Latest
	if l.CPUPercent != 41 || !l.CPUAvailable || l.MemoryTotalByte != 16<<30 || l.VMDiskTotal != 100 ||
		l.Pressure != "normal" || l.Uptime != 7200 {
		t.Errorf("latest: %+v", l)
	}
}

func TestPerformanceHistoryIntervalEnv(t *testing.T) {
	t.Setenv(historyIntervalEnv, "")
	if got := newPerfHistory(t.TempDir()).Interval; got != perf.HistoryInterval {
		t.Errorf("default interval %v, want %v", got, perf.HistoryInterval)
	}
	t.Setenv(historyIntervalEnv, "2s")
	if got := newPerfHistory(t.TempDir()).Interval; got != 2*time.Second {
		t.Errorf("env interval %v, want 2s", got)
	}
	t.Setenv(historyIntervalEnv, "nonsense")
	if got := newPerfHistory(t.TempDir()).Interval; got != perf.HistoryInterval {
		t.Errorf("bad env must keep the default, got %v", got)
	}
}

func TestPerformanceHistoryZeroLeavesOutTheHistory(t *testing.T) {
	m := newTestManager(t)
	withSampler(t, m, newCannedHost())
	m.perfHistory = perf.NewHistory(&fixedSource{cpu: 41}, func() string { return "/" }, nil)
	m.perfHistory.Sample()
	rec := call(t, m, http.MethodGet, "/api/performance?history=0", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var raw map[string]json.RawMessage
	decode(t, rec, &raw)
	if _, ok := raw["history"]; ok {
		t.Error("history=0 must leave out history")
	}
	if _, ok := raw["latest"]; ok {
		t.Error("history=0 must leave out latest")
	}
	for _, k := range []string{"cpuPercent", "ramUsedGB", "ramTotalGB", "pressure", "host"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("missing header key %q", k)
		}
	}
}
