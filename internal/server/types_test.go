package server

import (
	"runtime"
	"testing"
)

func TestNewConfigMaxRunningIsFour(t *testing.T) {
	if got := defaultConfig().MaxRunning; got != 4 {
		t.Errorf("default maxRunning: got %d, want 4", got)
	}
}

func TestClampMaxRunning(t *testing.T) {
	if got := clampMaxRunning(0); got != 4 {
		t.Errorf("zero: got %d, want the default 4", got)
	}
	if got := clampMaxRunning(-5); got < minMaxRunning {
		t.Errorf("negative: got %d", got)
	}
	if got := clampMaxRunning(500); got != maxMaxRunning {
		t.Errorf("large: got %d, want %d", got, maxMaxRunning)
	}
	if got := clampMaxRunning(5); got != 5 {
		t.Errorf("in range: got %d, want 5", got)
	}
}

func TestHostMemoryBytes(t *testing.T) {
	got := hostMemoryBytes()
	if runtime.GOOS != "darwin" {
		if got != 0 {
			t.Errorf("non-darwin: got %d, want 0", got)
		}
		return
	}
	// A Mac always has at least 1 GB, so a zero here means the sysctl decode failed.
	if got < 1<<30 {
		t.Errorf("hw.memsize decoded to %d bytes", got)
	}
}
