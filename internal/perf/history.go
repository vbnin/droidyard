package perf

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// HistoryLimit is how many samples the history keeps: 24 hours at one sample
// a minute. The history is in memory only and starts empty after a restart.
const HistoryLimit = 1440

// HistoryInterval is how often a started History takes a sample.
const HistoryInterval = 60 * time.Second

// Sample is the host's measurements at one moment, for the Performance tab.
// The JSON shape is in docs/dev/api-contract.md and matches Tart Oven's.
// Each *Available flag says whether that metric could be read for this
// sample. A false flag means the value is zero and must not be drawn.
type Sample struct {
	Timestamp               time.Time `json:"timestamp"`
	MemoryUsedBytes         uint64    `json:"memoryUsedBytes"`
	MemoryTotalBytes        uint64    `json:"memoryTotalBytes"`
	SystemDiskUsedBytes     uint64    `json:"systemDiskUsedBytes"`
	SystemDiskTotalBytes    uint64    `json:"systemDiskTotalBytes"`
	VMDiskUsedBytes         uint64    `json:"vmDiskUsedBytes"` // the volume holding the DroidYard root (SDK and devices)
	VMDiskTotalBytes        uint64    `json:"vmDiskTotalBytes"`
	UptimeSeconds           uint64    `json:"uptimeSeconds"`
	CPUPercent              float64   `json:"cpuPercent"`
	DiskReadBytesPerSecond  float64   `json:"diskReadBytesPerSecond"`
	DiskWriteBytesPerSecond float64   `json:"diskWriteBytesPerSecond"`
	MemoryPressure          string    `json:"memoryPressure"`
	CPUAvailable            bool      `json:"cpuAvailable"`
	MemoryAvailable         bool      `json:"memoryAvailable"`
	PressureAvailable       bool      `json:"pressureAvailable"`
	SystemDiskAvailable     bool      `json:"systemDiskAvailable"`
	VMDiskAvailable         bool      `json:"vmDiskAvailable"`
	DiskIOAvailable         bool      `json:"diskIOAvailable"`
	UptimeAvailable         bool      `json:"uptimeAvailable"`
}

// Source reads the raw host metrics. SystemSource is the macOS one. Tests use
// a fake.
type Source interface {
	CPUPercent() (float64, error)
	VirtualMemory() (used, total uint64, err error)
	MemoryPressure() (string, error)
	DiskUsage(path string) (used, total uint64, err error)
	// DiskCounters returns the bytes read and written since boot, summed over
	// all block storage drivers.
	DiskCounters() (readBytes, writeBytes uint64, err error)
	Uptime() (uint64, error)
}

// Collector turns a Source into Samples. It remembers the previous disk
// counters, so it can give the I/O rate.
type Collector struct {
	Source Source

	mu           sync.Mutex
	prevRead     uint64
	prevWrite    uint64
	prevRecorded time.Time
}

// Collect takes one Sample at time now. storagePath is any path on the volume
// that holds the DroidYard root. A failing metric leaves its flag false.
//
// The disk rate is the counter difference divided by the time since the
// previous call. The first call has no earlier counters, so its rate is 0. A
// counter that went down (for example after a driver reset) gives a rate of 0
// for that sample.
func (c *Collector) Collect(now time.Time, storagePath string) Sample {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := Sample{Timestamp: now}
	if v, err := c.Source.CPUPercent(); err == nil {
		s.CPUPercent = math.Min(math.Max(v, 0), 100)
		s.CPUAvailable = true
	}
	if used, total, err := c.Source.VirtualMemory(); err == nil {
		s.MemoryUsedBytes, s.MemoryTotalBytes, s.MemoryAvailable = used, total, true
	}
	if p, err := c.Source.MemoryPressure(); err == nil {
		s.MemoryPressure, s.PressureAvailable = p, true
	}
	if used, total, err := c.Source.DiskUsage("/"); err == nil {
		s.SystemDiskUsedBytes, s.SystemDiskTotalBytes, s.SystemDiskAvailable = used, total, true
	}
	if used, total, err := c.Source.DiskUsage(storagePath); err == nil {
		s.VMDiskUsedBytes, s.VMDiskTotalBytes, s.VMDiskAvailable = used, total, true
	}
	if r, w, err := c.Source.DiskCounters(); err == nil {
		s.DiskIOAvailable = true
		if !c.prevRecorded.IsZero() {
			elapsed := now.Sub(c.prevRecorded).Seconds()
			if elapsed > 0 && r >= c.prevRead && w >= c.prevWrite {
				s.DiskReadBytesPerSecond = float64(r-c.prevRead) / elapsed
				s.DiskWriteBytesPerSecond = float64(w-c.prevWrite) / elapsed
			}
		}
		c.prevRead, c.prevWrite, c.prevRecorded = r, w, now
	}
	if u, err := c.Source.Uptime(); err == nil {
		s.UptimeSeconds, s.UptimeAvailable = u, true
	}
	return s
}

// Ring is a fixed-size history of Samples. When it is full the oldest sample
// is dropped. It is safe for concurrent use.
type Ring struct {
	mu    sync.Mutex
	limit int
	buf   []Sample // oldest first
}

// NewRing returns a Ring that keeps at most limit samples (at least 1).
func NewRing(limit int) *Ring {
	if limit < 1 {
		limit = 1
	}
	return &Ring{limit: limit}
}

// Add appends a sample, dropping the oldest one when the ring is full.
func (r *Ring) Add(s Sample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.buf) == r.limit {
		copy(r.buf, r.buf[1:])
		r.buf = r.buf[:r.limit-1]
	}
	r.buf = append(r.buf, s)
}

// Snapshot returns a copy of the samples, oldest first. It is never nil, so it
// encodes as an empty JSON array.
func (r *Ring) Snapshot() []Sample {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Sample, len(r.buf))
	copy(out, r.buf)
	return out
}

// History takes a Sample every Interval into a Ring.
type History struct {
	Interval time.Duration

	collector *Collector
	ring      *Ring
	path      func() string
	now       func() time.Time
}

// NewHistory returns a History that reads src and measures the disk holding
// the path that path returns. A nil now means time.Now.
func NewHistory(src Source, path func() string, now func() time.Time) *History {
	if now == nil {
		now = time.Now
	}
	return &History{
		Interval:  HistoryInterval,
		collector: &Collector{Source: src},
		ring:      NewRing(HistoryLimit),
		path:      path,
		now:       now,
	}
}

// Sample takes one sample now and stores it.
func (h *History) Sample() {
	h.ring.Add(h.collector.Collect(h.now(), h.path()))
}

// Start takes the first sample in the background, then one every Interval
// until ctx is done. It returns at once, because a sample can take seconds.
func (h *History) Start(ctx context.Context) {
	go func() {
		h.Sample()
		t := time.NewTicker(h.Interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.Sample()
			}
		}
	}()
}

// Snapshot returns the newest sample (zero when there is none) and a copy of
// the whole history, oldest first. It never runs a command.
func (h *History) Snapshot() (latest Sample, history []Sample) {
	history = h.ring.Snapshot()
	if n := len(history); n > 0 {
		latest = history[n-1]
	}
	return latest, history
}

// StatfsFunc is syscall.Statfs. Tests replace it.
type StatfsFunc func(path string, st *syscall.Statfs_t) error

// SystemSource reads the metrics on macOS. Run runs shell commands (nil means
// ExecRun), Statfs reads disk capacity (nil means syscall.Statfs) and Now is
// the clock for uptime (nil means time.Now).
type SystemSource struct {
	Run    Runner
	Statfs StatfsFunc
	Now    func() time.Time
}

func (s SystemSource) run(name string, args ...string) ([]byte, error) {
	if s.Run == nil {
		return ExecRun(name, args...)
	}
	return s.Run(name, args...)
}

// CPUPercent runs `top -l 2 -n 0 -s 1` (about 1.4 s).
func (s SystemSource) CPUPercent() (float64, error) {
	out, err := s.run("top", "-l", "2", "-n", "0", "-s", "1")
	if err != nil {
		return 0, err
	}
	return ParseTopCPU(out)
}

// VirtualMemory uses `sysctl -n hw.memsize` and `vm_stat`, the same figures as
// the header sampler.
func (s SystemSource) VirtualMemory() (uint64, uint64, error) {
	out, err := s.run("sysctl", "-n", "hw.memsize")
	if err != nil {
		return 0, 0, err
	}
	total, err := ParseMemsize(out)
	if err != nil {
		return 0, 0, err
	}
	out, err = s.run("vm_stat")
	if err != nil {
		return 0, 0, err
	}
	v, err := ParseVMStat(out)
	if err != nil {
		return 0, 0, err
	}
	return RAMUsedBytes(total, v), total, nil
}

// MemoryPressure reads `sysctl -n kern.memorystatus_vm_pressure_level`.
func (s SystemSource) MemoryPressure() (string, error) {
	out, err := s.run("sysctl", "-n", "kern.memorystatus_vm_pressure_level")
	if err != nil {
		return "", err
	}
	return ParsePressure(out)
}

// DiskUsage reads the volume holding path with statfs. Used is total minus
// the space available to a user. On APFS a volume shares its container, so
// this is the real fullness, not just the bytes on that one volume.
func (s SystemSource) DiskUsage(path string) (uint64, uint64, error) {
	statfs := s.Statfs
	if statfs == nil {
		statfs = syscall.Statfs
	}
	var st syscall.Statfs_t
	if err := statfs(path, &st); err != nil {
		return 0, 0, fmt.Errorf("statfs %s: %w", path, err)
	}
	return DiskUsedTotal(uint64(st.Blocks), uint64(st.Bavail), uint64(st.Bsize))
}

// DiskUsedTotal turns statfs block counts into used and total bytes.
func DiskUsedTotal(blocks, avail, blockSize uint64) (used, total uint64, err error) {
	total = blocks * blockSize
	if total == 0 {
		return 0, 0, errors.New("statfs: zero size")
	}
	free := min(avail*blockSize, total)
	return total - free, total, nil
}

// DiskCounters sums the byte counters of every IOBlockStorageDriver from
// `ioreg -c IOBlockStorageDriver -r -w0`.
func (s SystemSource) DiskCounters() (uint64, uint64, error) {
	out, err := s.run("ioreg", "-c", "IOBlockStorageDriver", "-r", "-w0")
	if err != nil {
		return 0, 0, err
	}
	return ParseIOCounters(out)
}

// Uptime is now minus the boot time from `sysctl -n kern.boottime`.
func (s SystemSource) Uptime() (uint64, error) {
	out, err := s.run("sysctl", "-n", "kern.boottime")
	if err != nil {
		return 0, err
	}
	boot, err := ParseBootTime(out)
	if err != nil {
		return 0, err
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	d := now().Sub(boot)
	if d < 0 {
		return 0, errors.New("kern.boottime is in the future")
	}
	return uint64(d / time.Second), nil
}

var (
	bootSec    = regexp.MustCompile(`sec = (\d+)`)
	ioBytesRd  = regexp.MustCompile(`"Bytes \(Read\)"=(\d+)`)
	ioBytesWr  = regexp.MustCompile(`"Bytes \(Write\)"=(\d+)`)
	ioStatsKey = regexp.MustCompile(`"Statistics" = \{`)
)

// ParseBootTime reads the output of `sysctl -n kern.boottime`.
//
// Captured on the test Mac: "{ sec = 1795454301, usec = 420581 } Mon Nov 23 18:18:21 2026".
func ParseBootTime(out []byte) (time.Time, error) {
	m := bootSec.FindSubmatch(out)
	if m == nil {
		return time.Time{}, fmt.Errorf("kern.boottime: no sec in %q", out)
	}
	sec, err := strconv.ParseInt(string(m[1]), 10, 64)
	if err != nil || sec <= 0 {
		return time.Time{}, fmt.Errorf("kern.boottime: bad sec %q", m[1])
	}
	return time.Unix(sec, 0), nil
}

// ParseIOCounters sums "Bytes (Read)" and "Bytes (Write)" over every
// "Statistics" dictionary in the output of `ioreg -c IOBlockStorageDriver -r -w0`.
// Output with no Statistics dictionary is an error.
//
// Captured on the test Mac (one line, trimmed):
//
//	"Statistics" = {"Operations (Write)"=707555,"Bytes (Read)"=44065013760,"Bytes (Write)"=16184238080,...}
func ParseIOCounters(out []byte) (read, write uint64, err error) {
	if !ioStatsKey.Match(out) {
		return 0, 0, errors.New("ioreg: no block storage statistics")
	}
	for _, m := range ioBytesRd.FindAllSubmatch(out, -1) {
		n, perr := strconv.ParseUint(string(m[1]), 10, 64)
		if perr != nil {
			return 0, 0, fmt.Errorf("ioreg: bytes read: %w", perr)
		}
		read += n
	}
	for _, m := range ioBytesWr.FindAllSubmatch(out, -1) {
		n, perr := strconv.ParseUint(string(m[1]), 10, 64)
		if perr != nil {
			return 0, 0, fmt.Errorf("ioreg: bytes written: %w", perr)
		}
		write += n
	}
	return read, write, nil
}
