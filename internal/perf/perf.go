package perf

import (
	"context"
	"log"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Interval is how often a started Sampler refreshes.
const Interval = 3 * time.Second

// firstSampleWait is how long Start waits for the first sample before it
// returns anyway. The sample keeps running, so the listener is not held up by
// a slow command. Tests shorten it.
var firstSampleWait = 3 * time.Second

// commandTimeout bounds one shell command. top -l 2 -s 1 takes about 1.4 s,
// so 5 s leaves room, and a stuck tool cannot stall the sampler for long.
const commandTimeout = 5 * time.Second

// Stats is one sample of the host. The JSON shape is in docs/dev/api-contract.md.
type Stats struct {
	CPUPercent float64 // whole percent, 0 to 100
	RAMUsedGB  float64 // GiB, one decimal
	RAMTotalGB float64 // GiB, one decimal
	Pressure   string  // normal, warning or critical
	HostName   string  // the Sharing name (ComputerName)
	HostModel  string  // hw.model, for example Mac16,8
}

// Runner runs a command and returns its standard output. Tests replace it
// with canned output.
type Runner func(name string, args ...string) ([]byte, error)

// ExecRun is the Runner that runs real commands.
func ExecRun(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

// Sampler keeps the latest Stats. Start refreshes it in the background, so a
// caller of Latest never waits for a command.
type Sampler struct {
	run      Runner
	interval time.Duration

	// runMu serializes Refresh and guards the static facts below, which only
	// Refresh touches.
	runMu    sync.Mutex
	memTotal uint64 // bytes; 0 until read
	lastErr  string // last failure text logged, so a repeat is logged once

	// mu guards stats only. Latest takes it and no command runs under it.
	mu    sync.Mutex
	stats Stats
}

// NewSampler returns a Sampler that runs its commands through run. A nil run
// means ExecRun.
func NewSampler(run Runner) *Sampler {
	if run == nil {
		run = ExecRun
	}
	return &Sampler{run: run, interval: Interval}
}

// Start takes one sample, waiting at most firstSampleWait for it, so Latest
// has data when Start returns in the normal case. Then it refreshes every
// Interval until ctx is done. If the first sample is slower than the wait,
// Start returns anyway and the sample finishes in the background.
func (s *Sampler) Start(ctx context.Context) {
	first := make(chan struct{})
	go func() {
		s.Refresh()
		close(first)
	}()
	timer := time.NewTimer(firstSampleWait)
	defer timer.Stop()
	select {
	case <-first:
	case <-timer.C:
		log.Printf("perf: first sample still running after %s; serving without it", firstSampleWait)
	}
	go func() {
		t := time.NewTicker(s.interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.Refresh()
			}
		}
	}()
}

// Latest returns the most recent sample. It never runs a command.
func (s *Sampler) Latest() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Refresh takes one sample now and stores it. A field whose command fails
// keeps its last good value, and the failure is logged once until it clears.
// Facts that do not change (RAM size, name, model) are read until they
// succeed, then kept.
func (s *Sampler) Refresh() {
	s.runMu.Lock()
	defer s.runMu.Unlock()

	var errs []string
	fail := func(err error) {
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	next := s.Latest()

	// Static facts first, because the RAM figure needs the RAM size.
	if s.memTotal == 0 {
		out, err := s.run("sysctl", "-n", "hw.memsize")
		if err == nil {
			s.memTotal, err = ParseMemsize(out)
		}
		fail(err)
	}
	if next.HostModel == "" {
		out, err := s.run("sysctl", "-n", "hw.model")
		if err == nil {
			next.HostModel, err = ParseHostModel(out)
		}
		fail(err)
	}
	if next.HostName == "" {
		out, err := s.run("scutil", "--get", "ComputerName")
		if err == nil {
			next.HostName, err = ParseHostName(out)
		}
		if err != nil {
			// The Sharing name is not set. Use the system host name instead.
			name, herr := os.Hostname()
			fail(err)
			if herr == nil {
				next.HostName = name
			}
		}
	}
	if s.memTotal > 0 {
		next.RAMTotalGB = roundGB(s.memTotal)
	}

	// Dynamic facts.
	{
		out, err := s.run("top", "-l", "2", "-n", "0", "-s", "1")
		var pct float64
		if err == nil {
			pct, err = ParseTopCPU(out)
		}
		if err == nil {
			next.CPUPercent = pct
		}
		fail(err)
	}
	if s.memTotal > 0 {
		out, err := s.run("vm_stat")
		var v VMStat
		if err == nil {
			v, err = ParseVMStat(out)
		}
		if err == nil {
			next.RAMUsedGB = roundGB(RAMUsedBytes(s.memTotal, v))
		}
		fail(err)
	}
	{
		out, err := s.run("sysctl", "-n", "kern.memorystatus_vm_pressure_level")
		var p string
		if err == nil {
			p, err = ParsePressure(out)
		}
		if err == nil {
			next.Pressure = p
		}
		fail(err)
	}

	msg := ""
	for i, e := range errs {
		if i > 0 {
			msg += "; "
		}
		msg += e
	}
	if msg != "" && msg != s.lastErr {
		log.Printf("perf: %s", msg)
	}
	s.lastErr = msg

	s.mu.Lock()
	s.stats = next
	s.mu.Unlock()
}
