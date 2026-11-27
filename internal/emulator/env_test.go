package emulator

import (
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// envEntries returns every entry in env whose name is key.
func envEntries(env []string, key string) []string {
	var out []string
	for _, line := range env {
		if strings.HasPrefix(line, key+"=") {
			out = append(out, line)
		}
	}
	return out
}

func TestEnvironIsClean(t *testing.T) {
	// The session variables Environ passes through. Fixed here so the exact
	// list below does not depend on the machine running the test.
	t.Setenv("USER", "fake-user")
	t.Setenv("LOGNAME", "fake-user")
	t.Setenv("TMPDIR", "/fake/tmp/")

	// Caller variables that must never leak into child processes.
	t.Setenv("ANDROID_SDK_HOME", "/leak/sdkhome")
	t.Setenv("ANDROID_HOME", "/leak/home")
	t.Setenv("ANDROID_AVD_HOME", "/leak/avd")
	t.Setenv("ADB_VENDOR_KEYS", "/leak/keys")
	t.Setenv("ADB_TRACE", "all")
	t.Setenv("JAVA_HOME", "/leak/java")
	t.Setenv("JAVA_TOOL_OPTIONS", "-Dleak=1")

	e := Env{SDKRoot: "/sdk", Home: "/home/dy", AVDHome: "/home/dy/avd", ADBPort: DefaultADBPort}
	want := []string{
		"HOME=/home/dy",
		"ANDROID_USER_HOME=/home/dy",
		"ANDROID_EMULATOR_HOME=/home/dy",
		"ANDROID_SDK_ROOT=/sdk",
		"ANDROID_AVD_HOME=/home/dy/avd",
		"ANDROID_ADB_SERVER_PORT=5038",
		"PATH=/usr/bin:/bin",
		"USER=fake-user",
		"LOGNAME=fake-user",
		"TMPDIR=/fake/tmp/",
	}
	if got := e.Environ(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Environ() =\n%v\nwant\n%v", got, want)
	}
}

// TestEnvironPassesSessionVariables is the regression test for the netsimd
// crash measured on 2026-11-23: with a clean environment that lacks USER,
// LOGNAME and TMPDIR, the emulator's netsimd helper aborted six times per start.
func TestEnvironPassesSessionVariables(t *testing.T) {
	t.Setenv("USER", "fake-user")
	t.Setenv("LOGNAME", "fake-login")
	t.Setenv("TMPDIR", "/fake/tmp/")

	got := Env{SDKRoot: "/sdk", Home: "/home/dy", AVDHome: "/home/dy/avd", ADBPort: DefaultADBPort}.Environ()
	for key, want := range map[string]string{
		"USER":    "USER=fake-user",
		"LOGNAME": "LOGNAME=fake-login",
		"TMPDIR":  "TMPDIR=/fake/tmp/",
	} {
		if entries := envEntries(got, key); !reflect.DeepEqual(entries, []string{want}) {
			t.Errorf("%s entries = %v, want exactly [%s]", key, entries, want)
		}
	}
}

// TestEnvironFallsBackWhenSessionVariablesUnset checks the fallbacks: USER and
// LOGNAME come from os/user, and TMPDIR comes from os.TempDir().
func TestEnvironFallsBackWhenSessionVariablesUnset(t *testing.T) {
	current, err := user.Current()
	if err != nil || current.Username == "" {
		t.Skipf("os/user cannot name the current user here: %v", err)
	}
	for _, key := range []string{"USER", "LOGNAME", "TMPDIR"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}

	got := Env{SDKRoot: "/sdk", Home: "/home/dy", AVDHome: "/home/dy/avd", ADBPort: DefaultADBPort}.Environ()
	for key, want := range map[string]string{
		"USER":    "USER=" + current.Username,
		"LOGNAME": "LOGNAME=" + current.Username,
		"TMPDIR":  "TMPDIR=" + os.TempDir(),
	} {
		if entries := envEntries(got, key); !reflect.DeepEqual(entries, []string{want}) {
			t.Errorf("%s entries = %v, want exactly [%s]", key, entries, want)
		}
	}
}

func TestDefaultADBPortIsNotTheUsersPort(t *testing.T) {
	if DefaultADBPort != 5038 {
		t.Fatalf("DefaultADBPort = %d, want 5038", DefaultADBPort)
	}
}

// adbCalls counts the fake adb calls whose verb (first argument) is verb.
// It returns 0 when adb has not been called at all.
func adbCalls(t *testing.T, f *fixture, verb string) int {
	t.Helper()
	if !fileExists(f.path("adb.log")) {
		return 0
	}
	n := 0
	for _, line := range strings.Split(f.read(t, "adb.log"), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == verb {
			n++
		}
	}
	return n
}

func TestEnsureKeysCreatesAndCopies(t *testing.T) {
	resetRestartedServers()
	f := newFixture(t)
	if err := EnsureKeys(f.env); err != nil {
		t.Fatalf("EnsureKeys: %v", err)
	}
	// keygen made the missing key, and the server was restarted once.
	if log := f.read(t, "adb.log"); !strings.Contains(log, "keygen "+filepath.Join(f.env.Home, ".android", "adbkey")+"\n") {
		t.Fatalf("adb.log = %q, want a keygen call for the Home key", log)
	}
	if n := adbCalls(t, f, "keygen"); n != 1 {
		t.Fatalf("keygen calls = %d, want 1", n)
	}
	if n := adbCalls(t, f, "kill-server"); n != 1 {
		t.Fatalf("kill-server calls = %d, want 1", n)
	}
	if n := adbCalls(t, f, "start-server"); n != 1 {
		t.Fatalf("start-server calls = %d, want 1", n)
	}
	for name, want := range map[string]string{
		"adbkey":     "fake-private-key\n",
		"adbkey.pub": "fake-public-key\n",
	} {
		b, err := os.ReadFile(filepath.Join(f.env.Home, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(b) != want {
			t.Errorf("%s = %q, want %q", name, b, want)
		}
	}
	info, err := os.Stat(filepath.Join(f.env.Home, ".android"))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf(".android mode = %o, want 700", perm)
	}
}

// TestEnsureKeysSkipsKeygenWhenKeyExists: an existing key is never regenerated.
// The server still restarts once, because the key is used either way.
func TestEnsureKeysSkipsKeygenWhenKeyExists(t *testing.T) {
	resetRestartedServers()
	f := newFixture(t)
	androidDir := filepath.Join(f.env.Home, ".android")
	if err := os.MkdirAll(androidDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(androidDir, "adbkey"), []byte("K\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(androidDir, "adbkey.pub"), []byte("P\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureKeys(f.env); err != nil {
		t.Fatalf("EnsureKeys: %v", err)
	}
	if n := adbCalls(t, f, "keygen"); n != 0 {
		t.Fatalf("keygen calls = %d, want 0 when the key exists", n)
	}
	if n := adbCalls(t, f, "start-server"); n != 1 {
		t.Fatalf("start-server calls = %d, want 1", n)
	}
	b, _ := os.ReadFile(filepath.Join(f.env.Home, "adbkey.pub"))
	if string(b) != "P\n" {
		t.Errorf("adbkey.pub = %q, want the existing key", b)
	}
}

// TestEnsureKeysSucceedsWhenServerWritesNoKey models a stale adb server: its
// start-server creates nothing. keygen makes the keys anyway, so EnsureKeys
// succeeds. Before keygen was used this case failed with "missing".
func TestEnsureKeysSucceedsWhenServerWritesNoKey(t *testing.T) {
	resetRestartedServers()
	f := newFixture(t)
	f.touch(t, "no_keys")
	if err := EnsureKeys(f.env); err != nil {
		t.Fatalf("EnsureKeys: %v", err)
	}
	for name, want := range map[string]string{
		"adbkey":     "fake-private-key\n",
		"adbkey.pub": "fake-public-key\n",
	} {
		b, err := os.ReadFile(filepath.Join(f.env.Home, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(b) != want {
			t.Errorf("%s = %q, want %q", name, b, want)
		}
	}
}

// TestEnsureKeysRestartsServerOncePerHomeAndPort: the first call for a Home and
// port restarts that adb server; a second call with the same env does not; a
// different Home or port restarts again.
func TestEnsureKeysRestartsServerOncePerHomeAndPort(t *testing.T) {
	resetRestartedServers()
	f := newFixture(t)
	if err := EnsureKeys(f.env); err != nil {
		t.Fatalf("EnsureKeys: %v", err)
	}
	if kill, start := adbCalls(t, f, "kill-server"), adbCalls(t, f, "start-server"); kill != 1 || start != 1 {
		t.Fatalf("after first call: kill-server=%d start-server=%d, want 1 and 1", kill, start)
	}

	if err := EnsureKeys(f.env); err != nil {
		t.Fatalf("second EnsureKeys: %v", err)
	}
	if kill, start := adbCalls(t, f, "kill-server"), adbCalls(t, f, "start-server"); kill != 1 || start != 1 {
		t.Fatalf("after second call with the same env: kill-server=%d start-server=%d, want 1 and 1", kill, start)
	}

	otherHome := f.env
	otherHome.Home = filepath.Join(t.TempDir(), "home2")
	if err := EnsureKeys(otherHome); err != nil {
		t.Fatalf("EnsureKeys with another Home: %v", err)
	}
	if kill, start := adbCalls(t, f, "kill-server"), adbCalls(t, f, "start-server"); kill != 2 || start != 2 {
		t.Fatalf("after another Home: kill-server=%d start-server=%d, want 2 and 2", kill, start)
	}

	otherPort := f.env
	otherPort.ADBPort = DefaultADBPort + 1
	if err := EnsureKeys(otherPort); err != nil {
		t.Fatalf("EnsureKeys with another port: %v", err)
	}
	if kill, start := adbCalls(t, f, "kill-server"), adbCalls(t, f, "start-server"); kill != 3 || start != 3 {
		t.Fatalf("after another port: kill-server=%d start-server=%d, want 3 and 3", kill, start)
	}
}

func TestEnsureKeysFailsWhenKeygenWritesNoKey(t *testing.T) {
	resetRestartedServers()
	f := newFixture(t)
	f.touch(t, "no_keygen")
	err := EnsureKeys(f.env)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("EnsureKeys err = %v, want a missing key pair error", err)
	}
}
