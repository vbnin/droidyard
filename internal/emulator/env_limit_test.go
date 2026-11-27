package emulator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// limitEnv returns an Env whose platform-tools/adb is the given shell body,
// in a temp SDK. Nothing touches the real SDK or the real adb server.
func limitEnv(t *testing.T, body string) Env {
	t.Helper()
	base := t.TempDir()
	env := Env{
		SDKRoot: filepath.Join(base, "sdk"),
		Home:    filepath.Join(base, "home"),
		AVDHome: filepath.Join(base, "avd"),
		ADBPort: DefaultADBPort,
	}
	writeScript(t, filepath.Join(env.SDKRoot, "platform-tools", "adb"), body)
	return env
}

// TestRunBoundedKeepsHeadAndTail prints about 3 MB with a known head and tail
// and checks what RunBounded keeps: the head, the tail with the exit marker,
// the total count, and that nothing was killed.
func TestRunBoundedKeepsHeadAndTail(t *testing.T) {
	env := limitEnv(t, `printf 'HEAD'; head -c 3000000 /dev/zero | tr '\0' x; printf 'TAILPART'; echo __DY_EXIT__5`)
	head, tail, total, killed, err := env.RunBounded(context.Background(), "", 10, 64, 1<<30, "shell", "cmd")
	if err != nil {
		t.Fatalf("RunBounded: %v", err)
	}
	if killed {
		t.Fatal("killed = true, want false")
	}
	const wantTotal = int64(len("HEAD") + 3000000 + len("TAILPART") + len("__DY_EXIT__5\n"))
	if total != wantTotal {
		t.Errorf("total = %d, want %d", total, wantTotal)
	}
	if head != "HEADxxxxxx" {
		t.Errorf("head = %q, want %q", head, "HEADxxxxxx")
	}
	if len(tail) != 64 || !strings.HasSuffix(tail, "TAILPART__DY_EXIT__5\n") {
		t.Errorf("tail = %d bytes %q, want 64 bytes ending in the marker line", len(tail), tail)
	}
}

// TestRunBoundedSmallOutputIsWhole checks that when nothing is dropped,
// head+tail is the whole output, with no overlap and no gap.
func TestRunBoundedSmallOutputIsWhole(t *testing.T) {
	env := limitEnv(t, `printf 'hello\n'`)
	head, tail, total, killed, err := env.RunBounded(context.Background(), "", 4, 100, -1, "shell", "cmd")
	if err != nil || killed {
		t.Fatalf("RunBounded = killed %v, err %v", killed, err)
	}
	if total != 6 || head != "hell" || tail != "o\n" || head+tail != "hello\n" {
		t.Errorf("total %d head %q tail %q", total, head, tail)
	}
}

// TestRunBoundedKillsRunawayOutput runs `yes` and sets a small killAfter. It
// checks that the command stops soon after the limit, that the kill is
// reported, and that the process is gone.
func TestRunBoundedKillsRunawayOutput(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	env := limitEnv(t, "echo $$ > "+shQuote(pidFile)+"\nexec yes\n")
	const killAfter = 1 << 20
	start := time.Now()
	head, tail, total, killed, err := env.RunBounded(context.Background(), "", 1024, 1024, killAfter, "shell", "cmd")
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("RunBounded took %v after the limit; the process was not stopped promptly", elapsed)
	}
	if err != nil {
		t.Fatalf("RunBounded: %v", err)
	}
	if !killed {
		t.Fatal("killed = false, want true")
	}
	if total <= killAfter {
		t.Errorf("total = %d, want more than %d", total, killAfter)
	}
	if len(head) != 1024 || len(tail) > 1024 {
		t.Errorf("head %d bytes, tail %d bytes; want 1024 and at most 1024", len(head), len(tail))
	}
	pid, perr := os.ReadFile(pidFile)
	if perr != nil {
		t.Fatalf("read pid: %v", perr)
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(pid)))
	if n <= 0 {
		t.Fatalf("pid file holds %q", pid)
	}
	if err := syscall.Kill(n, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("process %d still exists after the kill (kill 0 = %v)", n, err)
	}
}

// TestRunCapsStdoutBuffer shrinks the Run cap and prints more than it. Run must
// return only the cap, with no error, and not grow past it.
func TestRunCapsStdoutBuffer(t *testing.T) {
	old := runStdoutMax
	runStdoutMax = 1000
	t.Cleanup(func() { runStdoutMax = old })
	env := limitEnv(t, `head -c 5000 /dev/zero | tr '\0' y`)
	out, err := env.Run(context.Background(), "")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out) != 1000 {
		t.Errorf("len(out) = %d, want 1000", len(out))
	}
}

// TestRunKeepsSmallOutput checks that normal output is returned whole.
func TestRunKeepsSmallOutput(t *testing.T) {
	env := limitEnv(t, `printf 'abc\n'`)
	out, err := env.Run(context.Background(), "", "devices")
	if err != nil || out != "abc\n" {
		t.Errorf("Run = %q, %v; want \"abc\\n\", nil", out, err)
	}
}
