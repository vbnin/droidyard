// Package perf samples the host's CPU, RAM, memory pressure and name for the
// web UI header. Commands run in a background Sampler, so an HTTP request
// only reads the last result.
//
// The parsers in this file are pure functions over command output, so tests
// use output captured from a real Mac.
package perf

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Pressure levels, as the API names them.
const (
	PressureNormal   = "normal"
	PressureWarning  = "warning"
	PressureCritical = "critical"
)

// bytesPerGB is GiB (2^30). The UI says GB, as Activity Monitor does, and
// the numbers are binary gibibytes.
const bytesPerGB = 1 << 30

// ParseMemsize reads the output of `sysctl -n hw.memsize`: the physical RAM
// in bytes, as one decimal number.
//
// Captured on the test Mac: "25769803776\n" (24 GiB).
func ParseMemsize(out []byte) (uint64, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("hw.memsize: %w", err)
	}
	if n == 0 {
		return 0, errors.New("hw.memsize: zero")
	}
	return n, nil
}

// vmStatPageSize matches the first line of `vm_stat`:
// "Mach Virtual Memory Statistics: (page size of 16384 bytes)".
var vmStatPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// VMStat holds the page counts that RAMUsedBytes needs from `vm_stat`.
type VMStat struct {
	PageSize    uint64
	Free        uint64
	Inactive    uint64
	Speculative uint64
}

// ParseVMStat reads the output of `vm_stat`. It needs the page size from the
// first line and the "Pages free", "Pages inactive" and "Pages speculative"
// counts. Other lines are ignored.
//
// Captured on the test Mac (trimmed to the lines used here):
//
//	Mach Virtual Memory Statistics: (page size of 16384 bytes)
//	Pages free:                                     5471.
//	Pages inactive:                               186321.
//	Pages speculative:                              1993.
func ParseVMStat(out []byte) (VMStat, error) {
	var v VMStat
	var found int
	sc := bufio.NewScanner(bytes.NewReader(out))
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			first = false
			m := vmStatPageSize.FindStringSubmatch(line)
			if m == nil {
				return VMStat{}, fmt.Errorf("vm_stat: no page size in first line %q", line)
			}
			v.PageSize, _ = strconv.ParseUint(m[1], 10, 64)
			if v.PageSize == 0 {
				return VMStat{}, errors.New("vm_stat: page size is zero")
			}
			continue
		}
		label, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		var dst *uint64
		switch strings.TrimSpace(label) {
		case "Pages free":
			dst = &v.Free
		case "Pages inactive":
			dst = &v.Inactive
		case "Pages speculative":
			dst = &v.Speculative
		default:
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64)
		if err != nil {
			return VMStat{}, fmt.Errorf("vm_stat: %s: %w", strings.TrimSpace(label), err)
		}
		*dst = n
		found++
	}
	if err := sc.Err(); err != nil {
		return VMStat{}, fmt.Errorf("vm_stat: %w", err)
	}
	if first {
		return VMStat{}, errors.New("vm_stat: no output")
	}
	if found != 3 {
		return VMStat{}, fmt.Errorf("vm_stat: found %d of 3 page counts", found)
	}
	return v, nil
}

// RAMUsedBytes is total RAM minus the pages that are free, inactive or
// speculative: used = total - (free + inactive + speculative) * pageSize.
// Clamped at zero.
//
// This is an approximation. Activity Monitor's "Memory Used" is App Memory
// plus Wired plus Compressed, and it counts purgeable pages differently. So
// this number can differ from Activity Monitor by a few GB under pressure.
func RAMUsedBytes(total uint64, v VMStat) uint64 {
	reclaimable := (v.Free + v.Inactive + v.Speculative) * v.PageSize
	if reclaimable >= total {
		return 0
	}
	return total - reclaimable
}

// ParsePressure reads the output of `sysctl -n kern.memorystatus_vm_pressure_level`
// and maps 1 to normal, 2 to warning and 4 to critical. Any other value is an
// error, so the sampler keeps its last good value.
//
// On the test Mac the output is "1\n" (normal). The values 2 and 4 are taken
// from the kernel's memorystatus constants and have not been seen on this Mac.
func ParsePressure(out []byte) (string, error) {
	switch strings.TrimSpace(string(out)) {
	case "1":
		return PressureNormal, nil
	case "2":
		return PressureWarning, nil
	case "4":
		return PressureCritical, nil
	}
	return "", fmt.Errorf("memorystatus_vm_pressure_level: unexpected value %q", strings.TrimSpace(string(out)))
}

// topIdle matches the idle figure on a top CPU line, such as "75.79% idle".
var topIdle = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)% idle`)

// ParseTopCPU reads the output of `top -l 2 -n 0 -s 1`. top prints one
// "CPU usage:" line per sample. The first line is the average since boot, so
// only the last line is used. The result is 100 minus idle, rounded to a whole
// number and clamped to 0..100.
//
// Output with fewer than two "CPU usage:" lines is an error. One line is the
// since-boot average, not a live reading, so the sampler keeps its last value.
//
// Captured on the test Mac (the two lines of one run):
//
//	CPU usage: 12.42% user, 11.78% sys, 75.79% idle
//	CPU usage: 14.47% user, 5.88% sys, 79.63% idle
func ParseTopCPU(out []byte) (float64, error) {
	var usage []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); strings.HasPrefix(line, "CPU usage:") {
			usage = append(usage, line)
		}
	}
	if err := sc.Err(); err != nil {
		return 0, fmt.Errorf("top: %w", err)
	}
	if len(usage) < 2 {
		return 0, fmt.Errorf("top: %d CPU usage line(s), need 2", len(usage))
	}
	last := usage[len(usage)-1]
	m := topIdle.FindStringSubmatch(last)
	if m == nil {
		return 0, fmt.Errorf("top: no idle figure in %q", last)
	}
	idle, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("top: idle: %w", err)
	}
	pct := math.Round(100 - idle)
	return math.Min(math.Max(pct, 0), 100), nil
}

// ParseHostModel reads the output of `sysctl -n hw.model`.
//
// Captured on the test Mac: "Mac16,8\n".
func ParseHostModel(out []byte) (string, error) {
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "", errors.New("hw.model: empty")
	}
	return s, nil
}

// ParseHostName reads the output of `scutil --get ComputerName`: one line,
// the name as shown in Sharing settings.
func ParseHostName(out []byte) (string, error) {
	s := strings.TrimSpace(string(out))
	if s == "" {
		return "", errors.New("ComputerName: empty")
	}
	return s, nil
}

// roundGB converts bytes to GiB and rounds to one decimal place.
func roundGB(b uint64) float64 {
	return math.Round(float64(b)/bytesPerGB*10) / 10
}
