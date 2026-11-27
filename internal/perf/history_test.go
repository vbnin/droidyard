package perf

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeSource returns fixed values. A non-nil error makes that metric fail.
type fakeSource struct {
	cpu                 float64
	used, total         uint64
	pressure            string
	diskUsed, diskTotal uint64
	read, write         uint64
	uptime              uint64
	cpuErr, memErr      error
	pressErr, diskErr   error
	ioErr, uptimeErr    error
	diskPaths           []string
	diskErrFor          string
	diskUsedFor         map[string]uint64
}

func (f *fakeSource) CPUPercent() (float64, error) { return f.cpu, f.cpuErr }
func (f *fakeSource) VirtualMemory() (uint64, uint64, error) {
	return f.used, f.total, f.memErr
}
func (f *fakeSource) MemoryPressure() (string, error) { return f.pressure, f.pressErr }
func (f *fakeSource) DiskUsage(path string) (uint64, uint64, error) {
	f.diskPaths = append(f.diskPaths, path)
	if path == f.diskErrFor {
		return 0, 0, errors.New("no such volume")
	}
	if u, ok := f.diskUsedFor[path]; ok {
		return u, f.diskTotal, nil
	}
	return f.diskUsed, f.diskTotal, f.diskErr
}
func (f *fakeSource) DiskCounters() (uint64, uint64, error) { return f.read, f.write, f.ioErr }
func (f *fakeSource) Uptime() (uint64, error)               { return f.uptime, f.uptimeErr }

func TestCollectFillsEveryField(t *testing.T) {
	f := &fakeSource{cpu: 37, used: 8, total: 16, pressure: "warning", diskUsed: 10, diskTotal: 100,
		read: 1000, write: 2000, uptime: 3600,
		diskUsedFor: map[string]uint64{"/data": 60}}
	now := time.Unix(1700000000, 0)
	s := (&Collector{Source: f}).Collect(now, "/data")
	if s.CPUPercent != 37 || !s.CPUAvailable {
		t.Errorf("cpu: %+v", s)
	}
	if s.MemoryUsedBytes != 8 || s.MemoryTotalBytes != 16 || !s.MemoryAvailable {
		t.Errorf("memory: %+v", s)
	}
	if s.MemoryPressure != "warning" || !s.PressureAvailable {
		t.Errorf("pressure: %+v", s)
	}
	if s.SystemDiskUsedBytes != 10 || s.VMDiskUsedBytes != 60 || !s.SystemDiskAvailable || !s.VMDiskAvailable {
		t.Errorf("disks: %+v", s)
	}
	if s.UptimeSeconds != 3600 || !s.UptimeAvailable || !s.DiskIOAvailable {
		t.Errorf("uptime or io: %+v", s)
	}
	if got := strings.Join(f.diskPaths, ","); got != "/,/data" {
		t.Errorf("disk paths: %s, want / then the storage path", got)
	}
	if !s.Timestamp.Equal(now) {
		t.Errorf("timestamp: %v", s.Timestamp)
	}
}

func TestCollectClampsCPU(t *testing.T) {
	for _, tc := range []struct{ in, want float64 }{{-5, 0}, {140, 100}, {42, 42}} {
		s := (&Collector{Source: &fakeSource{cpu: tc.in}}).Collect(time.Now(), "/")
		if s.CPUPercent != tc.want {
			t.Errorf("cpu %v: got %v, want %v", tc.in, s.CPUPercent, tc.want)
		}
	}
}

func TestCollectUnavailableMetricsClearTheirFlag(t *testing.T) {
	boom := errors.New("boom")
	f := &fakeSource{cpuErr: boom, memErr: boom, pressErr: boom, ioErr: boom, uptimeErr: boom, diskErrFor: "/data"}
	s := (&Collector{Source: f}).Collect(time.Now(), "/data")
	if s.CPUAvailable || s.MemoryAvailable || s.PressureAvailable || s.DiskIOAvailable || s.UptimeAvailable || s.VMDiskAvailable {
		t.Errorf("flags should all be false: %+v", s)
	}
	if !s.SystemDiskAvailable {
		t.Error("the system disk read succeeded, so its flag must stay true")
	}
}

func TestCollectDiskRateIsCounterDeltaOverElapsedTime(t *testing.T) {
	f := &fakeSource{read: 1000, write: 5000}
	c := &Collector{Source: f}
	t0 := time.Unix(1700000000, 0)

	first := c.Collect(t0, "/")
	if !first.DiskIOAvailable || first.DiskReadBytesPerSecond != 0 || first.DiskWriteBytesPerSecond != 0 {
		t.Errorf("first sample has no earlier counters, so rate 0: %+v", first)
	}

	f.read, f.write = 7000, 5600
	second := c.Collect(t0.Add(60*time.Second), "/")
	if second.DiskReadBytesPerSecond != 100 || second.DiskWriteBytesPerSecond != 10 {
		t.Errorf("rates: read %v write %v, want 100 and 10", second.DiskReadBytesPerSecond, second.DiskWriteBytesPerSecond)
	}

	// A counter that went backwards gives rate 0, and the new value is the baseline.
	f.read, f.write = 100, 100
	third := c.Collect(t0.Add(120*time.Second), "/")
	if third.DiskReadBytesPerSecond != 0 || third.DiskWriteBytesPerSecond != 0 {
		t.Errorf("counter reset should give 0: %+v", third)
	}
	f.read, f.write = 700, 100
	fourth := c.Collect(t0.Add(150*time.Second), "/")
	if fourth.DiskReadBytesPerSecond != 20 || fourth.DiskWriteBytesPerSecond != 0 {
		t.Errorf("after reset: %+v", fourth)
	}

	// Same instant: no division by zero.
	fifth := c.Collect(t0.Add(150*time.Second), "/")
	if fifth.DiskReadBytesPerSecond != 0 {
		t.Errorf("zero elapsed: %+v", fifth)
	}
}

func TestRingKeepsTheNewestSamplesUpToTheLimit(t *testing.T) {
	r := NewRing(3)
	if got := r.Snapshot(); got == nil || len(got) != 0 {
		t.Fatalf("empty ring: got %#v, want empty non-nil slice", got)
	}
	for i := 1; i <= 5; i++ {
		r.Add(Sample{UptimeSeconds: uint64(i)})
	}
	got := r.Snapshot()
	if len(got) != 3 || got[0].UptimeSeconds != 3 || got[2].UptimeSeconds != 5 {
		t.Errorf("ring: %+v, want samples 3 to 5", got)
	}
	got[0].UptimeSeconds = 99
	if r.Snapshot()[0].UptimeSeconds != 3 {
		t.Error("Snapshot must return a copy")
	}
}

func TestHistoryLimitIs1440(t *testing.T) {
	if HistoryLimit != 1440 || HistoryInterval != 60*time.Second {
		t.Fatalf("limit %d, interval %v", HistoryLimit, HistoryInterval)
	}
	h := NewHistory(&fakeSource{}, func() string { return "/" }, nil)
	for range HistoryLimit + 10 {
		h.Sample()
	}
	_, hist := h.Snapshot()
	if len(hist) != HistoryLimit {
		t.Errorf("history length %d, want %d", len(hist), HistoryLimit)
	}
}

func TestHistorySnapshotLatestIsNewestSample(t *testing.T) {
	f := &fakeSource{cpu: 1}
	n := time.Unix(1700000000, 0)
	h := NewHistory(f, func() string { return "/" }, func() time.Time { n = n.Add(time.Minute); return n })
	latest, hist := h.Snapshot()
	if hist == nil || len(hist) != 0 || !latest.Timestamp.IsZero() {
		t.Errorf("empty: latest %+v hist %#v", latest, hist)
	}
	h.Sample()
	f.cpu = 2
	h.Sample()
	latest, hist = h.Snapshot()
	if len(hist) != 2 || latest.CPUPercent != 2 || hist[0].CPUPercent != 1 {
		t.Errorf("latest %+v hist %+v", latest, hist)
	}
}

func TestHistoryStartSamplesAndStops(t *testing.T) {
	h := NewHistory(&fakeSource{cpu: 5}, func() string { return "/" }, nil)
	h.Interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	h.Start(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, hist := h.Snapshot(); len(hist) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no 3 samples in 3 s")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	_, a := h.Snapshot()
	time.Sleep(60 * time.Millisecond)
	_, b := h.Snapshot()
	if len(a) != len(b) {
		t.Errorf("sampling continued after cancel: %d then %d", len(a), len(b))
	}
}

func TestSampleJSONShapeMatchesTartOven(t *testing.T) {
	out, err := json.Marshal(Sample{})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"timestamp", "memoryUsedBytes", "memoryTotalBytes", "systemDiskUsedBytes",
		"systemDiskTotalBytes", "vmDiskUsedBytes", "vmDiskTotalBytes", "uptimeSeconds", "cpuPercent",
		"diskReadBytesPerSecond", "diskWriteBytesPerSecond", "memoryPressure", "cpuAvailable",
		"memoryAvailable", "pressureAvailable", "systemDiskAvailable", "vmDiskAvailable",
		"diskIOAvailable", "uptimeAvailable"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing JSON key %q", k)
		}
	}
	if len(m) != 19 {
		t.Errorf("%d keys, want 19", len(m))
	}
}

const ioregSample = `    | |   "Statistics" = {"Operations (Write)"=707555,"Latency Time (Write)"=0,"Bytes (Read)"=44065013760,"Errors (Write)"=0,"Total Time (Read)"=495396605157,"Bytes (Write)"=16184238080,"Operations (Read)"=2558766}
    | |   "Statistics" = {"Operations (Write)"=0,"Bytes (Read)"=14425088,"Bytes (Write)"=0,"Operations (Read)"=243}
    | |   "Statistics" = {"Bytes (Read)"=0,"Bytes (Write)"=0}
`

func TestParseIOCountersSumsEveryDriver(t *testing.T) {
	r, w, err := ParseIOCounters([]byte(ioregSample))
	if err != nil {
		t.Fatal(err)
	}
	if r != 44065013760+14425088 || w != 16184238080 {
		t.Errorf("read %d write %d", r, w)
	}
	if _, _, err := ParseIOCounters([]byte("nothing here\n")); err == nil {
		t.Error("output with no statistics must be an error")
	}
	if _, _, err := ParseIOCounters(nil); err == nil {
		t.Error("empty output must be an error")
	}
}

func TestParseBootTime(t *testing.T) {
	b, err := ParseBootTime([]byte("{ sec = 1795454301, usec = 420581 } Mon Nov 23 18:18:21 2026\n"))
	if err != nil || b.Unix() != 1795454301 {
		t.Fatalf("got %v, %v", b, err)
	}
	for _, bad := range []string{"", "garbage", "{ sec = 0, usec = 1 }"} {
		if _, err := ParseBootTime([]byte(bad)); err == nil {
			t.Errorf("%q should fail", bad)
		}
	}
}

func TestDiskUsedTotal(t *testing.T) {
	used, total, err := DiskUsedTotal(1000, 250, 4096)
	if err != nil || total != 4096000 || used != 3072000 {
		t.Errorf("used %d total %d err %v", used, total, err)
	}
	// More available than total (odd filesystems): used is 0, never negative.
	used, _, _ = DiskUsedTotal(10, 99, 1)
	if used != 0 {
		t.Errorf("used %d, want 0", used)
	}
	if _, _, err := DiskUsedTotal(0, 0, 4096); err == nil {
		t.Error("zero size must be an error")
	}
}

func TestSystemSourceThroughFakeRunner(t *testing.T) {
	canned := map[string]string{
		"sysctl -n hw.memsize": "25769803776\n",
		"vm_stat":              "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 5471.\nPages inactive: 186321.\nPages speculative: 1993.\n",
		"sysctl -n kern.memorystatus_vm_pressure_level": "2\n",
		"top -l 2 -n 0 -s 1":                            "CPU usage: 12.42% user, 11.78% sys, 75.79% idle \nCPU usage: 14.47% user, 5.88% sys, 79.63% idle \n",
		"ioreg -c IOBlockStorageDriver -r -w0":          ioregSample,
		"sysctl -n kern.boottime":                       "{ sec = 1000, usec = 0 } x\n",
	}
	run := func(name string, args ...string) ([]byte, error) {
		out, ok := canned[strings.Join(append([]string{name}, args...), " ")]
		if !ok {
			return nil, errors.New("not canned")
		}
		return []byte(out), nil
	}
	fakeStatfs := func(path string, st *syscall.Statfs_t) error {
		st.Blocks, st.Bavail, st.Bsize = 1000, 250, 4096
		return nil
	}
	src := SystemSource{Run: run, Statfs: fakeStatfs, Now: func() time.Time { return time.Unix(4600, 0) }}
	s := (&Collector{Source: src}).Collect(time.Unix(4600, 0), "/x")
	if s.CPUPercent != 20 || s.MemoryTotalBytes != 25769803776 || s.MemoryPressure != "warning" {
		t.Errorf("cpu/mem/pressure: %+v", s)
	}
	if s.UptimeSeconds != 3600 || !s.UptimeAvailable {
		t.Errorf("uptime: %+v", s)
	}
	if s.SystemDiskTotalBytes != 4096000 || s.VMDiskUsedBytes != 3072000 {
		t.Errorf("disks: %+v", s)
	}
	if !s.DiskIOAvailable {
		t.Errorf("io: %+v", s)
	}

	failing := SystemSource{Run: func(string, ...string) ([]byte, error) { return nil, errors.New("fail") },
		Statfs: func(string, *syscall.Statfs_t) error { return errors.New("fail") }}
	u := (&Collector{Source: failing}).Collect(time.Now(), "/x")
	if u.CPUAvailable || u.MemoryAvailable || u.PressureAvailable || u.SystemDiskAvailable ||
		u.VMDiskAvailable || u.DiskIOAvailable || u.UptimeAvailable {
		t.Errorf("a failing host must leave every flag false: %+v", u)
	}
}
