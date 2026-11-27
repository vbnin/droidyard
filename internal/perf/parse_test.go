package perf

import (
	"math"
	"testing"
)

// vmStatCaptured is `vm_stat` output captured on a 24 GiB Mac (16 KiB pages).
const vmStatCaptured = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                     5471.
Pages active:                                 189183.
Pages inactive:                               186321.
Pages speculative:                              1993.
Pages throttled:                                   0.
Pages wired down:                             798640.
Pages purgeable:                               10452.
"Translation faults":                     1829326071.
Pages copy-on-write:                       121674403.
Pages zero filled:                         978685869.
Pages reactivated:                         266040193.
Pages purged:                               71332017.
File-backed pages:                            128961.
Anonymous pages:                              248536.
Pages stored in compressor:                   723010.
Pages occupied by compressor:                 337270.
Decompressions:                            288645357.
Compressions:                              328986546.
Pageins:                                   144174577.
Pageouts:                                     499723.
Swapins:                                     8149749.
Swapouts:                                   10797489.
`

func TestParseMemsize(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    uint64
		wantErr bool
	}{
		{"captured 24 GiB", "25769803776\n", 25769803776, false},
		{"no newline", "17179869184", 17179869184, false},
		{"zero", "0\n", 0, true},
		{"empty", "", 0, true},
		{"not a number", "24G\n", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMemsize([]byte(tc.in))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestParseVMStatCaptured(t *testing.T) {
	v, err := ParseVMStat([]byte(vmStatCaptured))
	if err != nil {
		t.Fatal(err)
	}
	want := VMStat{PageSize: 16384, Free: 5471, Inactive: 186321, Speculative: 1993}
	if v != want {
		t.Errorf("got %+v, want %+v", v, want)
	}
}

func TestParseVMStatErrors(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"empty", ""},
		{"no page size", "Mach Virtual Memory Statistics: (something else)\nPages free: 1.\n"},
		{"zero page size", "Mach Virtual Memory Statistics: (page size of 0 bytes)\n"},
		{"missing inactive", "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 1.\nPages speculative: 2.\n"},
		{"bad count", "Mach Virtual Memory Statistics: (page size of 4096 bytes)\nPages free: x.\nPages inactive: 1.\nPages speculative: 1.\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseVMStat([]byte(tc.in)); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func TestRAMUsedBytes(t *testing.T) {
	v, err := ParseVMStat([]byte(vmStatCaptured))
	if err != nil {
		t.Fatal(err)
	}
	const total = 25769803776
	// (5471 + 186321 + 1993) pages * 16384 bytes = 3174973440 bytes reclaimable.
	if got, want := RAMUsedBytes(total, v), uint64(22594830336); got != want {
		t.Errorf("used: got %d, want %d", got, want)
	}
	// Reclaimable pages larger than total clamp to zero, never wrap.
	if got := RAMUsedBytes(1000, VMStat{PageSize: 4096, Free: 1}); got != 0 {
		t.Errorf("clamp: got %d, want 0", got)
	}
}

func TestParsePressure(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"1\n", PressureNormal, false}, // captured on the test Mac
		{"2\n", PressureWarning, false},
		{"4\n", PressureCritical, false},
		{"3\n", "", true},
		{"", "", true},
	}
	for _, tc := range tests {
		got, err := ParsePressure([]byte(tc.in))
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: err = %v, wantErr %v", tc.in, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

// topCaptured is `top -l 2 -n 0 -s 1` output captured on the test Mac, with
// the CPU usage lines as printed (trailing spaces included). The first line
// is the average since boot; the second is the live reading.
const topCaptured = "CPU usage: 12.42% user, 11.78% sys, 75.79% idle \n" +
	"CPU usage: 14.47% user, 5.88% sys, 79.63% idle \n"

func TestParseTopCPU(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    float64
		wantErr bool
	}{
		{"captured two samples, second is live", topCaptured, 20, false}, // 100 - 79.63 = 20.37
		{"only the second line counts", "CPU usage: 0.00% user, 0.00% sys, 100.00% idle\n" +
			"CPU usage: 30.00% user, 0.00% sys, 70.00% idle\n", 30, false},
		{"rounds to nearest", "CPU usage: 1% user, 1% sys, 50% idle\nCPU usage: 1% user, 1% sys, 28.24% idle\n", 72, false},
		{"fully idle", "CPU usage: 1% user, 1% sys, 99% idle\nCPU usage: 0% user, 0% sys, 100% idle\n", 0, false},
		{"idle above 100 clamps to 0", "CPU usage: 1% user, 1% sys, 99% idle\nCPU usage: 0% user, 0% sys, 100.4% idle\n", 0, false},
		{"fully busy", "CPU usage: 1% user, 1% sys, 99% idle\nCPU usage: 99% user, 1% sys, 0% idle\n", 100, false},
		{"one line only is an error", "CPU usage: 12.42% user, 11.78% sys, 75.79% idle \n", 0, true},
		{"no CPU lines", "Processes: 500 total\n", 0, true},
		{"garbage", "hello\x00\xff world\n", 0, true},
		{"empty", "", 0, true},
		{"line without idle figure", "CPU usage: 1% user\nCPU usage: 2% user\n", 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseTopCPU([]byte(tc.in))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if math.Abs(got-tc.want) > 1e-9 {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseHostModel(t *testing.T) {
	if got, err := ParseHostModel([]byte("Mac16,8\n")); err != nil || got != "Mac16,8" {
		t.Errorf("captured model: got %q, %v", got, err)
	}
	if _, err := ParseHostModel([]byte("\n")); err == nil {
		t.Error("empty model: want an error")
	}
}

func TestParseHostName(t *testing.T) {
	// The real ComputerName of the test Mac is not used here: this file is
	// tracked in a public repository.
	if got, err := ParseHostName([]byte("  Example Mac \n")); err != nil || got != "Example Mac" {
		t.Errorf("got %q, %v", got, err)
	}
	if _, err := ParseHostName([]byte("")); err == nil {
		t.Error("empty name: want an error")
	}
}

func TestRoundGB(t *testing.T) {
	if got := roundGB(22595342336); got != 21 {
		t.Errorf("21.04 GiB: got %v, want 21", got)
	}
	if got := roundGB(25769803776); got != 24 {
		t.Errorf("24 GiB: got %v, want 24", got)
	}
	if got := roundGB(1610612736); got != 1.5 {
		t.Errorf("1.5 GiB: got %v, want 1.5", got)
	}
}
