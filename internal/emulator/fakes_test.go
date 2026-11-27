package emulator

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeEmulatorBody is the SDK's emulator/emulator stand-in. It records its
// arguments and environment, and exits at once if exit_now exists. It writes
// its pid, traps TERM if ignore_term exists, then execs sleep so the pid stays
// the same.
const fakeEmulatorBody = `DIR=%[1]s
echo "$@" > "$DIR/emulator.args"
env > "$DIR/emulator.env"
if [ -f "$DIR/exit_now" ]; then exit 3; fi
echo $$ > "$DIR/emulator.pid"
if [ -f "$DIR/ignore_term" ]; then trap '' TERM; fi
exec sleep 1000
`

// fakeADBBody is the platform-tools/adb stand-in. It logs every call to
// adb.log. keygen <path> writes <path> and <path>.pub unless no_keygen exists.
// start-server writes the key pair under $HOME unless no_keys exists, which
// models a stale server that creates nothing. kill-server only logs. getprop
// fails with "device offline" until it has been called more than ready_after
// times. emu kill sends TERM to the fake emulator if honour_kill exists.
const fakeADBBody = `DIR=%[1]s
echo "$@" >> "$DIR/adb.log"
if [ "$1" = "keygen" ]; then
  if [ ! -f "$DIR/no_keygen" ]; then
    printf 'fake-private-key\n' > "$2"
    printf 'fake-public-key\n' > "$2.pub"
  fi
  exit 0
fi
if [ "$1" = "kill-server" ]; then exit 0; fi
if [ "$1" = "start-server" ]; then
  if [ ! -f "$DIR/no_keys" ]; then
    mkdir -p "$HOME/.android"
    printf 'fake-private-key\n' > "$HOME/.android/adbkey"
    printf 'fake-public-key\n' > "$HOME/.android/adbkey.pub"
  fi
  exit 0
fi
if [ "$1" = "-s" ]; then shift 2; fi
if [ "$1" = "emu" ] && [ "$2" = "kill" ]; then
  if [ -f "$DIR/honour_kill" ]; then kill -TERM "$(cat "$DIR/emulator.pid")" 2>/dev/null; fi
  echo OK
  exit 0
fi
if [ "$1" = "shell" ] && [ "$2" = "getprop" ]; then
  n=$(cat "$DIR/getprop_count" 2>/dev/null || echo 0)
  n=$((n+1))
  echo $n > "$DIR/getprop_count"
  ready=$(cat "$DIR/ready_after" 2>/dev/null || echo 0)
  if [ "$n" -gt "$ready" ]; then echo 1; exit 0; fi
  echo "error: device offline" >&2
  exit 1
fi
exit 0
`

// shQuote quotes s for a POSIX shell.
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// fixture is a temp SDK with fake emulator and adb scripts, a private HOME and
// an AVD home. Nothing here touches the real SDK or the real Android state.
type fixture struct {
	env Env
	dir string // state files for the fakes
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	base := t.TempDir()
	f := &fixture{dir: filepath.Join(base, "fake")}
	f.env = Env{
		SDKRoot: filepath.Join(base, "sdk"),
		Home:    filepath.Join(base, "home"),
		AVDHome: filepath.Join(base, "avd"),
		ADBPort: DefaultADBPort,
	}
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.env.SDKRoot, "system-images", "android-35", "google_apis", "arm64-v8a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(f.env.SDKRoot, "system-images", "android-35", "google_apis_playstore", "arm64-v8a"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeScript(t, filepath.Join(f.env.SDKRoot, "emulator", "emulator"), fmt.Sprintf(fakeEmulatorBody, shQuote(f.dir)))
	writeScript(t, filepath.Join(f.env.SDKRoot, "platform-tools", "adb"), fmt.Sprintf(fakeADBBody, shQuote(f.dir)))
	return f
}

func (f *fixture) path(name string) string { return filepath.Join(f.dir, name) }

func (f *fixture) touch(t *testing.T, name string) {
	t.Helper()
	if err := os.WriteFile(f.path(name), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) set(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(f.path(name), []byte(content+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(f.path(name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// makeAVD writes a pixel_6 AVD on the google_apis image.
func (f *fixture) makeAVD(t *testing.T, name string) {
	t.Helper()
	err := WriteAVD(f.env, AVDSpec{Name: name, Image: "system-images;android-35;google_apis;arm64-v8a", Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4})
	if err != nil {
		t.Fatalf("WriteAVD: %v", err)
	}
}

// start launches the fake emulator and kills its process group at cleanup, so
// no fake process outlives the test.
func (f *fixture) start(t *testing.T, opts StartOptions) *Process {
	t.Helper()
	p, err := Start(context.Background(), f.env, opts)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-p.PID, syscall.SIGKILL) })
	return p
}

// waitFile waits until path exists, for up to 5 s.
func waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fileExists(path) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

// waitDone waits for a Process.Done value, for up to 5 s.
func waitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("process did not exit")
		return nil
	}
}

// shrink sets a timing variable for one test and restores it at cleanup.
func shrink(t *testing.T, target *time.Duration, d time.Duration) {
	t.Helper()
	old := *target
	*target = d
	t.Cleanup(func() { *target = old })
}
