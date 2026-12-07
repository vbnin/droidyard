package packaging

// These tests run the install and uninstall scripts against a fake root. Every
// system path (/Library, /usr/local, the home folder) moves under a temporary
// folder through DROIDYARD_INSTALL_ROOT, and fake launchctl, pkill, pkgutil,
// id and stat go first on PATH. Nothing here touches this Mac's real user
// session, launchd or receipts.

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	testUser = "tester"
	testUID  = "501"
	appBin   = "/Library/Application Support/DroidYard/droidyard"
	agentLbl = "com.droidyard.agent"
)

// fakeMac is one temporary root plus the stub tools for it.
type fakeMac struct {
	prefix string // stands in for /
	stubs  string // first on PATH
	calls  string // every stub appends one line here
}

func newFakeMac(t *testing.T) *fakeMac {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("uses plutil")
	}
	m := &fakeMac{prefix: t.TempDir(), stubs: t.TempDir()}
	m.calls = filepath.Join(m.stubs, "calls.log")

	// launchctl, pkill and pkgutil only record their arguments.
	for _, tool := range []string{"launchctl", "pkill", "pkgutil"} {
		writeFile(t, filepath.Join(m.stubs, tool), 0o755,
			"#!/bin/sh\necho \""+tool+" $*\" >> '"+m.calls+"'\nexit 0\n")
	}
	// id always says 501 (not root). stat reports the console user, which a test
	// can change with FAKE_CONSOLE_USER.
	writeFile(t, filepath.Join(m.stubs, "id"), 0o755, "#!/bin/sh\necho 501\n")
	writeFile(t, filepath.Join(m.stubs, "stat"), 0o755,
		"#!/bin/sh\necho \"${FAKE_CONSOLE_USER-"+testUser+"}\"\n")

	// What the installer lays down before postinstall runs.
	writeFile(t, filepath.Join(m.prefix, appBin), 0o755, "#!/bin/sh\nexit 0\n")
	// The user's data folder must survive every script run.
	m.writeData(t, "keep me")
	return m
}

func (m *fakeMac) dataDir() string {
	return filepath.Join(m.prefix, "Users", testUser, "Library", "Application Support", "DroidYard")
}

func (m *fakeMac) writeData(t *testing.T, content string) {
	t.Helper()
	if err := os.MkdirAll(m.dataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(m.dataDir(), "state.json"), 0o644, content)
}

func (m *fakeMac) plist() string {
	return filepath.Join(m.prefix, "Users", testUser, "Library", "LaunchAgents", agentLbl+".plist")
}

func (m *fakeMac) logFile() string {
	return filepath.Join(m.prefix, "Users", testUser, "Library", "Logs", "DroidYard.log")
}

func (m *fakeMac) link() string {
	return filepath.Join(m.prefix, "usr", "local", "bin", "droidyard")
}

// run executes a script with the fake root in place. stdin may be empty.
func (m *fakeMac) run(t *testing.T, interp, script, stdin string, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	abs, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(interp, append([]string{abs}, args...)...)
	cmd.Env = append([]string{
		"PATH=" + m.stubs + ":/usr/bin:/bin",
		"HOME=" + filepath.Join(m.prefix, "Users", testUser),
		"DROIDYARD_INSTALL_ROOT=" + m.prefix,
		"SUDO_USER=" + testUser,
	}, extraEnv...)
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	return out.String(), err
}

// postinstall runs the installer's postinstall for an install onto "/".
func (m *fakeMac) postinstall(t *testing.T, extraEnv ...string) string {
	t.Helper()
	out, err := m.run(t, "sh", "scripts/postinstall", "", extraEnv, "DroidYard.pkg", "/", "/")
	if err != nil {
		t.Fatalf("postinstall failed: %v\n%s", err, out)
	}
	return out
}

func (m *fakeMac) callLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(m.calls)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, path string, mode os.FileMode, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func plistValue(t *testing.T, plist, key string) string {
	t.Helper()
	out, err := exec.Command("plutil", "-extract", key, "raw", "-o", "-", plist).Output()
	if err != nil {
		t.Fatalf("plutil -extract %s: %v", key, err)
	}
	return strings.TrimSpace(string(out))
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s should exist: %v", path, err)
	}
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		t.Errorf("%s should be gone", path)
	}
}

// ---- postinstall ------------------------------------------------------------

func TestPostinstallLinksCLIAndInstallsAgent(t *testing.T) {
	m := newFakeMac(t)
	m.postinstall(t)

	target, err := os.Readlink(m.link())
	if err != nil {
		t.Fatalf("CLI link: %v", err)
	}
	if target != appBin {
		t.Errorf("link points at %q, want %q", target, appBin)
	}

	p := m.plist()
	mustExist(t, p)
	if out, err := exec.Command("plutil", "-lint", p).CombinedOutput(); err != nil {
		t.Fatalf("plist is not valid: %v\n%s", err, out)
	}
	if got := plistValue(t, p, "Label"); got != agentLbl {
		t.Errorf("Label = %q", got)
	}
	if got := plistValue(t, p, "ProgramArguments.0"); got != appBin {
		t.Errorf("program = %q", got)
	}
	if got := plistValue(t, p, "ProgramArguments.1"); got != "serve" {
		t.Errorf("argument 1 = %q, want serve", got)
	}
	// Defaults only: no -listen or -root.
	if out, err := exec.Command("plutil", "-extract", "ProgramArguments.2", "raw", "-o", "-", p).CombinedOutput(); err == nil {
		t.Errorf("unexpected extra argument %q", out)
	}
	if got := plistValue(t, p, "RunAtLoad"); got != "true" {
		t.Errorf("RunAtLoad = %q", got)
	}
	if got := plistValue(t, p, "KeepAlive.SuccessfulExit"); got != "false" {
		t.Errorf("KeepAlive.SuccessfulExit = %q, want false (restart on crash only)", got)
	}
	wantLog := filepath.Join(m.prefix, "Users", testUser, "Library", "Logs", "DroidYard.log")
	if got := plistValue(t, p, "StandardOutPath"); got != wantLog {
		t.Errorf("StandardOutPath = %q", got)
	}
	if got := plistValue(t, p, "StandardErrorPath"); got != wantLog {
		t.Errorf("StandardErrorPath = %q", got)
	}

	calls := m.callLog(t)
	for _, want := range []string{
		"launchctl bootout gui/" + testUID + "/" + agentLbl,
		"launchctl bootstrap gui/" + testUID + " " + p,
		"launchctl enable gui/" + testUID + "/" + agentLbl,
	} {
		if !strings.Contains(calls, want+"\n") {
			t.Errorf("missing launchctl call %q in:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "pkgutil") || strings.Contains(calls, "pkill") {
		t.Errorf("postinstall should not run pkgutil or pkill:\n%s", calls)
	}
}

func TestPostinstallNeverTouchesTheDataFolder(t *testing.T) {
	m := newFakeMac(t)
	m.postinstall(t)
	m.postinstall(t) // and a second time, as an upgrade would

	b, err := os.ReadFile(filepath.Join(m.dataDir(), "state.json"))
	if err != nil || string(b) != "keep me" {
		t.Fatalf("data folder changed: %q, %v", b, err)
	}
	entries, err := os.ReadDir(m.dataDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("postinstall added entries to the data folder: %d entries", len(entries))
	}
}

func TestPostinstallIsRerunnable(t *testing.T) {
	m := newFakeMac(t)
	m.postinstall(t)
	m.postinstall(t)

	if _, err := os.Readlink(m.link()); err != nil {
		t.Errorf("link missing after second run: %v", err)
	}
	if out, err := exec.Command("plutil", "-lint", m.plist()).CombinedOutput(); err != nil {
		t.Errorf("plist invalid after second run: %v\n%s", err, out)
	}
	// Each run bootouts before it bootstraps, so an upgrade replaces the server.
	calls := m.callLog(t)
	if strings.Count(calls, "launchctl bootout") != 2 || strings.Count(calls, "launchctl bootstrap") != 2 {
		t.Errorf("expected a bootout and a bootstrap per run:\n%s", calls)
	}
}

func TestPostinstallLeavesAnotherVolumeAlone(t *testing.T) {
	m := newFakeMac(t)
	out, err := m.run(t, "sh", "scripts/postinstall", "", nil, "DroidYard.pkg", "/", "/Volumes/Other")
	if err != nil {
		t.Fatalf("postinstall failed: %v\n%s", err, out)
	}
	if calls := m.callLog(t); calls != "" {
		t.Errorf("launchd touched when installing onto another volume:\n%s", calls)
	}
	mustNotExist(t, m.plist())
	mustNotExist(t, m.link())
}

func TestPostinstallKeepsAForeignFileAtTheLinkPath(t *testing.T) {
	m := newFakeMac(t)
	writeFile(t, m.link(), 0o644, "someone else's file")
	m.postinstall(t)

	b, err := os.ReadFile(m.link())
	if err != nil || string(b) != "someone else's file" {
		t.Errorf("foreign file was replaced: %q, %v", b, err)
	}
	mustExist(t, m.plist())
}

func TestPostinstallInstallsNoAgentWithoutAConsoleUser(t *testing.T) {
	for _, user := range []string{"", "root", "loginwindow", "_mbsetupuser"} {
		m := newFakeMac(t)
		m.postinstall(t, "FAKE_CONSOLE_USER="+user)
		if _, err := os.Readlink(m.link()); err != nil {
			t.Errorf("user %q: link should still be made: %v", user, err)
		}
		mustNotExist(t, m.plist())
		if calls := m.callLog(t); calls != "" {
			t.Errorf("user %q: launchctl called:\n%s", user, calls)
		}
	}
}

func TestPostinstallFailsWhenTheBinaryIsMissing(t *testing.T) {
	m := newFakeMac(t)
	if err := os.Remove(filepath.Join(m.prefix, appBin)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.run(t, "sh", "scripts/postinstall", "", nil, "DroidYard.pkg", "/", "/"); err == nil {
		t.Error("postinstall succeeded without the binary")
	}
	mustNotExist(t, m.plist())
}

// The dashboard step (step 4) waits for the server and opens a tab as the
// console user. Test mode skips it, so these tests check the script text and
// that a test-mode run never reaches it.
func TestPostinstallSkipsTheDashboardInTestMode(t *testing.T) {
	m := newFakeMac(t)
	m.postinstall(t)
	if calls := m.callLog(t); strings.Contains(calls, "asuser") {
		t.Errorf("test mode ran the dashboard step:\n%s", calls)
	}
}

func TestPostinstallDashboardStepIsWired(t *testing.T) {
	b, err := os.ReadFile("scripts/postinstall")
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	const marker = "# 4. Open the dashboard."
	idx := strings.Index(script, marker)
	if idx < 0 {
		t.Fatalf("step 4 marker %q missing", marker)
	}
	if boot := strings.Index(script, "launchctl bootstrap"); boot < 0 || boot > idx {
		t.Errorf("step 4 must come after the bootstrap call")
	}
	step := script[idx:]
	for _, want := range []string{
		`if [ -z "$PREFIX" ]; then`,                         // skipped in test mode
		`launchctl asuser "$uid" sudo -H -u "$user" "$BIN"`, // console user, GUI session
		`run_as_user status --json`,                         // readiness check
		`run_as_user open ||`,                               // dashboard open, failure tolerated
		`while [ "$i" -lt 20 ]; do`,                         // 20 s limit
		`sleep 1`,                                           // one-second poll
		`Check the log: $log`,                               // message with the log path
	} {
		if !strings.Contains(step, want) {
			t.Errorf("step 4 is missing %q", want)
		}
	}
	if strings.Contains(step, "9001") {
		t.Errorf("step 4 must not hardcode the default port 9001")
	}
	if strings.Contains(script, "set -e") {
		t.Errorf("postinstall must not use set -e: a failed step would fail the install")
	}
	if !strings.HasSuffix(strings.TrimSpace(script), "\nexit 0") {
		t.Errorf("postinstall must end with exit 0")
	}
}

// ---- uninstall --------------------------------------------------------------

// installed runs postinstall and adds the log file a running agent would have made.
func installed(t *testing.T) *fakeMac {
	t.Helper()
	m := newFakeMac(t)
	m.postinstall(t)
	writeFile(t, m.logFile(), 0o600, "server log\n")
	// Start from an empty call log so assertions see only the uninstall.
	if err := os.Remove(m.calls); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return m
}

func TestUninstallRemovesTheAppAndKeepsDataByDefault(t *testing.T) {
	m := installed(t)
	out, err := m.run(t, "bash", "../scripts/uninstall-droidyard.sh", "n\n", nil, "--yes")
	if err != nil {
		t.Fatalf("uninstall failed: %v\n%s", err, out)
	}
	mustNotExist(t, m.plist())
	mustNotExist(t, m.link())
	mustNotExist(t, filepath.Join(m.prefix, "Library", "Application Support", "DroidYard"))
	mustNotExist(t, m.logFile())
	mustExist(t, m.dataDir())
	if !strings.Contains(out, "Kept: "+m.dataDir()) {
		t.Errorf("output does not say the data folder was kept:\n%s", out)
	}
	calls := m.callLog(t)
	if !strings.Contains(calls, "launchctl bootout gui/"+testUID+"/"+agentLbl) {
		t.Errorf("agent not stopped:\n%s", calls)
	}
	if strings.Contains(calls, "pkgutil") {
		t.Errorf("a test run must not forget the real installer receipt:\n%s", calls)
	}
}

func TestUninstallDeletesDataOnlyWhenAsked(t *testing.T) {
	t.Run("answer yes", func(t *testing.T) {
		m := installed(t)
		if out, err := m.run(t, "bash", "../scripts/uninstall-droidyard.sh", "y\n", nil, "--yes"); err != nil {
			t.Fatalf("uninstall failed: %v\n%s", err, out)
		}
		mustNotExist(t, m.dataDir())
	})
	t.Run("flag", func(t *testing.T) {
		m := installed(t)
		if out, err := m.run(t, "bash", "../scripts/uninstall-droidyard.sh", "", nil, "--yes", "--delete-data"); err != nil {
			t.Fatalf("uninstall failed: %v\n%s", err, out)
		}
		mustNotExist(t, m.dataDir())
	})
	t.Run("no terminal keeps data", func(t *testing.T) {
		m := installed(t)
		if out, err := m.run(t, "bash", "../scripts/uninstall-droidyard.sh", "", nil, "--yes"); err != nil {
			t.Fatalf("uninstall failed: %v\n%s", err, out)
		}
		mustExist(t, m.dataDir())
	})
}

func TestUninstallDeclinedDoesNothing(t *testing.T) {
	m := installed(t)
	out, err := m.run(t, "bash", "../scripts/uninstall-droidyard.sh", "n\n", nil)
	if err != nil {
		t.Fatalf("uninstall failed: %v\n%s", err, out)
	}
	mustExist(t, m.plist())
	mustExist(t, m.link())
	if !strings.Contains(out, "Nothing done.") {
		t.Errorf("expected Nothing done:\n%s", out)
	}
}

func TestUninstallLeavesAForeignLinkAlone(t *testing.T) {
	m := installed(t)
	if err := os.Remove(m.link()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/Applications/Other.app/other", m.link()); err != nil {
		t.Fatal(err)
	}
	if out, err := m.run(t, "bash", "../scripts/uninstall-droidyard.sh", "n\n", nil, "--yes"); err != nil {
		t.Fatalf("uninstall failed: %v\n%s", err, out)
	}
	if target, err := os.Readlink(m.link()); err != nil || target != "/Applications/Other.app/other" {
		t.Errorf("foreign link changed: %q, %v", target, err)
	}
}

// ---- syntax -----------------------------------------------------------------

func TestScriptsParse(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses the macOS shells")
	}
	checks := map[string][]string{
		"sh":   {"scripts/postinstall"},
		"bash": {"build-pkg.sh", "../scripts/uninstall-droidyard.sh"},
	}
	for shell, files := range checks {
		for _, f := range files {
			if out, err := exec.Command(shell, "-n", f).CombinedOutput(); err != nil {
				t.Errorf("%s -n %s: %v\n%s", shell, f, err, out)
			}
		}
	}
}
