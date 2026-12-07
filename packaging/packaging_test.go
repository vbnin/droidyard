package packaging

// These tests run the install and uninstall scripts against a fake root. Every
// system path (/Library, /usr/local, the home folder) moves under a temporary
// folder through DROIDYARD_INSTALL_ROOT, and fake launchctl, pkill, pkgutil,
// id and stat go first on PATH. The installed droidyard is a fake shell script
// too. It and fake launchctl share state files, so a test can start an old
// server, make a stop fail, or make bootstrap fail. Nothing here touches this
// Mac's real user session, launchd, receipts or server.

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

	newVersion = "0.1.0-dev23" // the version the installer lays down
	oldVersion = "0.1.0-dev22" // an older server an upgrade has to replace
)

// fakeDroidyardBody is the body of the installed CLI and its server. The fake
// binary sets VERSION on line 2 (see fakeBinary), and fake launchctl reads that
// line when it starts a server.
//
// State lives in $FAKE_STATE: "server" holds the version of the answering server
// (absent when none answers), "agent" marks a server started by launchd, and
// "stubborn" makes `stop` fail. `open` starts a server (not an agent) when none
// answers, as the real one does. Every call is appended to calls.log.
const fakeDroidyardBody = `
S="$FAKE_STATE"
echo "droidyard $*" >> "$S/calls.log"
case "$1" in
    version)
        echo "$VERSION"
        ;;
    status)
        if [ -f "$S/server" ]; then
            printf '{\n  "running": true,\n  "version": "%s"\n}\n' "$(cat "$S/server")"
            exit 0
        fi
        echo '{"running": false}'
        exit 1
        ;;
    stop)
        if [ ! -f "$S/server" ]; then
            echo "DroidYard is not running"
            exit 0
        fi
        if [ -f "$S/stubborn" ]; then
            echo "the server still answers after a stop request" >&2
            exit 1
        fi
        rm -f "$S/server" "$S/agent"
        echo "DroidYard is stopped"
        exit 0
        ;;
    open)
        if [ ! -f "$S/server" ]; then echo "$VERSION" > "$S/server"; fi
        v=$(cat "$S/server" 2>/dev/null)
        echo "droidyard open-server=$v" >> "$S/calls.log"
        exit 0
        ;;
    *)
        echo "fake droidyard: unexpected $*" >&2
        exit 2
        ;;
esac
`

// fakeLaunchctl records every call. The service is registered while the
// "registered" state file exists. bootstrap starts a server, as launchd would,
// unless one already answers. "bootstrap_fails" holds a count of bootstrap
// failures to emulate (-1 means every bootstrap fails). "rogue" holds a version
// that answers right after a bootstrap, as an old server would. "disabled" holds
// the word print-disabled shows after the label ("disabled" or "true", as launchd
// prints it). Without the file the label reads "enabled". enable clears the file.
const fakeLaunchctlBody = `
S="$FAKE_STATE"
echo "launchctl $*" >> "$S/calls.log"
case "$1" in
    print)
        [ -f "$S/registered" ]
        ;;
    print-disabled)
        if [ -f "$S/disabled" ]; then
            echo "\"com.droidyard.agent\" => $(cat "$S/disabled")"
        else
            echo "\"com.droidyard.agent\" => enabled"
        fi
        exit 0
        ;;
    enable)
        rm -f "$S/disabled"
        exit 0
        ;;
    bootout)
        if [ -f "$S/registered" ]; then
            rm -f "$S/registered"
            if [ -f "$S/agent" ]; then rm -f "$S/server" "$S/agent"; fi
        fi
        exit 0
        ;;
    bootstrap)
        if [ -f "$S/bootstrap_fails" ]; then
            n=$(cat "$S/bootstrap_fails")
            if [ "$n" -ne 0 ]; then
                if [ "$n" -gt 0 ]; then echo $((n - 1)) > "$S/bootstrap_fails"; fi
                echo "Bootstrap failed: 5: Input/output error" >&2
                exit 5
            fi
        fi
        touch "$S/registered"
        if [ ! -f "$S/server" ]; then
            sed -n 's/^VERSION="\(.*\)"$/\1/p' "$FAKE_BIN" > "$S/server"
            touch "$S/agent"
        fi
        if [ -f "$S/rogue" ]; then cp "$S/rogue" "$S/server"; fi
        exit 0
        ;;
    *)
        exit 0
        ;;
esac
`

// fakeMac is one temporary root plus the stub tools for it.
type fakeMac struct {
	prefix string // stands in for /
	stubs  string // first on PATH; also holds the fake state files
	calls  string // every stub appends one line here
}

func fakeBinary(version string) string {
	return "#!/bin/sh\nVERSION=\"" + version + "\"\n" + fakeDroidyardBody
}

func newFakeMac(t *testing.T) *fakeMac {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("uses plutil")
	}
	m := &fakeMac{prefix: t.TempDir(), stubs: t.TempDir()}
	m.calls = filepath.Join(m.stubs, "calls.log")

	// pkill and pkgutil only record their arguments.
	for _, tool := range []string{"pkill", "pkgutil"} {
		writeFile(t, filepath.Join(m.stubs, tool), 0o755,
			"#!/bin/sh\necho \""+tool+" $*\" >> '"+m.calls+"'\nexit 0\n")
	}
	writeFile(t, filepath.Join(m.stubs, "launchctl"), 0o755, "#!/bin/sh"+fakeLaunchctlBody)
	// id always says 501 (not root). stat reports the console user, which a test
	// can change with FAKE_CONSOLE_USER.
	writeFile(t, filepath.Join(m.stubs, "id"), 0o755, "#!/bin/sh\necho 501\n")
	writeFile(t, filepath.Join(m.stubs, "stat"), 0o755,
		"#!/bin/sh\necho \"${FAKE_CONSOLE_USER-"+testUser+"}\"\n")

	// What the installer lays down before postinstall runs: the new binary.
	writeFile(t, filepath.Join(m.prefix, appBin), 0o755, fakeBinary(newVersion))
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
		// The fakes' state and the installed fake binary.
		"FAKE_STATE=" + m.stubs,
		"FAKE_BIN=" + filepath.Join(m.prefix, appBin),
		// No real waiting in tests. A test that needs a count sets it in extraEnv.
		"DROIDYARD_PI_SLEEP=0",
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

// ---- upgrade over an older server ------------------------------------------

// setState writes one of the fake state files (see fakeDroidyardBody).
func (m *fakeMac) setState(t *testing.T, name, content string) {
	t.Helper()
	writeFile(t, filepath.Join(m.stubs, name), 0o644, content)
}

// oldServer makes an older server answer. With agent, launchd runs it and the
// agent is registered. Without it, someone started it by hand.
func (m *fakeMac) oldServer(t *testing.T, agent bool) {
	t.Helper()
	m.setState(t, "server", oldVersion+"\n")
	if agent {
		m.setState(t, "agent", "")
		m.setState(t, "registered", "")
	}
}

// count is how many times s appears in calls.
func count(calls, s string) int {
	return strings.Count(calls, s)
}

// position is the index of the first s in calls, or -1.
func position(calls, s string) int {
	return strings.Index(calls, s)
}

func TestPostinstallCleanInstallStartsAndOpensOnce(t *testing.T) {
	m := newFakeMac(t)
	out := m.postinstall(t)

	calls := m.callLog(t)
	if n := count(calls, "droidyard open-server="); n != 1 {
		t.Errorf("open ran %d times, want 1:\n%s", n, calls)
	}
	if !strings.Contains(calls, "droidyard open-server="+newVersion+"\n") {
		t.Errorf("open did not run against the new version %s:\n%s", newVersion, calls)
	}
	if strings.Contains(calls, "asuser") {
		t.Errorf("test mode used launchctl asuser:\n%s", calls)
	}
	if strings.Contains(out, "DroidYard:") {
		t.Errorf("clean install printed a message:\n%s", out)
	}
}

func TestPostinstallUpgradeStopsAnAgentServerFirst(t *testing.T) {
	m := newFakeMac(t)
	m.oldServer(t, true)
	out := m.postinstall(t)

	calls := m.callLog(t)
	stop := position(calls, "droidyard stop\n")
	bootout := position(calls, "launchctl bootout gui/"+testUID+"/"+agentLbl+"\n")
	boot := position(calls, "launchctl bootstrap gui/"+testUID+" "+m.plist()+"\n")
	if stop < 0 || bootout < 0 || boot < 0 || stop > bootout || bootout > boot {
		t.Errorf("want stop, bootout, bootstrap in that order:\n%s", calls)
	}
	if count(calls, "open-server="+oldVersion) != 0 {
		t.Errorf("the old server was opened:\n%s", calls)
	}
	if !strings.Contains(calls, "droidyard open-server="+newVersion+"\n") {
		t.Errorf("open did not run against the new version:\n%s", calls)
	}
	if strings.Contains(out, "DroidYard:") {
		t.Errorf("upgrade printed a message:\n%s", out)
	}
}

func TestPostinstallUpgradeStopsAHandStartedServerBeforeBootout(t *testing.T) {
	m := newFakeMac(t)
	m.oldServer(t, false)
	m.postinstall(t)

	calls := m.callLog(t)
	stop := position(calls, "droidyard stop\n")
	bootout := position(calls, "launchctl bootout")
	boot := position(calls, "launchctl bootstrap")
	if stop < 0 || bootout < 0 || boot < 0 || stop > bootout || bootout > boot {
		t.Errorf("want stop before bootout before bootstrap:\n%s", calls)
	}
	// Open runs only once the new version answers, so the logged version is the new one.
	if count(calls, "droidyard open-server=") != 1 || !strings.Contains(calls, "droidyard open-server="+newVersion+"\n") {
		t.Errorf("open must run once, after the new version answers:\n%s", calls)
	}
}

func TestPostinstallRetriesABootstrapThatFailsWithInputOutput(t *testing.T) {
	m := newFakeMac(t)
	m.oldServer(t, true)
	m.setState(t, "bootstrap_fails", "2\n")
	out := m.postinstall(t)

	calls := m.callLog(t)
	if n := count(calls, "launchctl bootstrap "); n != 3 {
		t.Errorf("bootstrap ran %d times, want 3 (two failures, then success):\n%s", n, calls)
	}
	if strings.Contains(out, "DroidYard:") {
		t.Errorf("a retried bootstrap printed a message:\n%s", out)
	}
	if !strings.Contains(calls, "droidyard open-server="+newVersion+"\n") {
		t.Errorf("open did not run after the retry succeeded:\n%s", calls)
	}
}

func TestPostinstallReportsABootstrapThatNeverWorks(t *testing.T) {
	m := newFakeMac(t)
	m.oldServer(t, true)
	m.setState(t, "bootstrap_fails", "-1\n")
	out := m.postinstall(t) // exit 0 is checked by postinstall

	calls := m.callLog(t)
	if n := count(calls, "launchctl bootstrap "); n != 5 {
		t.Errorf("bootstrap ran %d times, want 5:\n%s", n, calls)
	}
	want := "DroidYard: launchctl could not load " + m.plist()
	if !strings.Contains(out, want) {
		t.Errorf("missing the load failure message %q in:\n%s", want, out)
	}
	if strings.Contains(calls, "open-server=") {
		t.Errorf("open ran although the agent did not load:\n%s", calls)
	}
}

func TestPostinstallDoesNotOpenAnOldServerThatCannotBeStopped(t *testing.T) {
	m := newFakeMac(t)
	m.oldServer(t, false)
	m.setState(t, "stubborn", "")
	out := m.postinstall(t) // exit 0 is checked by postinstall

	calls := m.callLog(t)
	if !strings.Contains(out, "DroidYard: the old server is still running. Run: droidyard stop, then: launchctl bootstrap gui/"+testUID+" "+m.plist()) {
		t.Errorf("missing the still-running message in:\n%s", out)
	}
	if !strings.Contains(out, "run droidyard stop by hand with --addr") {
		t.Errorf("missing the --addr hint in:\n%s", out)
	}
	if strings.Contains(calls, "launchctl bootstrap") {
		t.Errorf("the new agent was bootstrapped over a running old server:\n%s", calls)
	}
	if strings.Contains(calls, "open-server=") {
		t.Errorf("open ran against the old server:\n%s", calls)
	}
}

func TestPostinstallDoesNotOpenAnOlderServerAfterBootstrap(t *testing.T) {
	m := newFakeMac(t)
	// The new agent starts, but an old server answers in its place.
	m.setState(t, "rogue", oldVersion+"\n")
	out := m.postinstall(t) // exit 0 is checked by postinstall

	calls := m.callLog(t)
	want := "DroidYard: an older server (" + oldVersion + ") is still running; the new one did not start. Check the log: " + m.logFile()
	if !strings.Contains(out, want) {
		t.Errorf("missing %q in:\n%s", want, out)
	}
	if strings.Contains(calls, "open-server=") {
		t.Errorf("open ran against the older server:\n%s", calls)
	}
}

// Launch at login switched off: launchd keeps the label disabled. The upgrade
// still stops the old server, but it must not bootstrap or enable the agent. It
// opens a server for this session only.
func TestPostinstallLaunchAtLoginOffStaysOff(t *testing.T) {
	for _, style := range []string{"disabled", "true"} {
		t.Run(style, func(t *testing.T) {
			m := newFakeMac(t)
			m.oldServer(t, true)
			m.setState(t, "disabled", style+"\n")
			out := m.postinstall(t)

			calls := m.callLog(t)
			stop := position(calls, "droidyard stop\n")
			bootout := position(calls, "launchctl bootout gui/"+testUID+"/"+agentLbl+"\n")
			if stop < 0 || bootout < 0 || stop > bootout {
				t.Errorf("want stop before bootout:\n%s", calls)
			}
			if n := count(calls, "launchctl bootstrap"); n != 0 {
				t.Errorf("a disabled agent was bootstrapped %d times:\n%s", n, calls)
			}
			if n := count(calls, "launchctl enable"); n != 0 {
				t.Errorf("a disabled agent was enabled %d times:\n%s", n, calls)
			}
			if n := count(calls, "droidyard open-server="); n != 1 {
				t.Errorf("open ran %d times, want 1:\n%s", n, calls)
			}
			if !strings.Contains(calls, "droidyard open-server="+newVersion+"\n") {
				t.Errorf("open did not run against the new version:\n%s", calls)
			}
			want := "DroidYard: Launch at login is off, so the server was started for this session only."
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in:\n%s", want, out)
			}
		})
	}
}

// With Launch at login on, the label is enabled before it is bootstrapped.
func TestPostinstallEnablesBeforeBootstrapWhenLaunchAtLoginIsOn(t *testing.T) {
	m := newFakeMac(t)
	m.oldServer(t, true)
	m.postinstall(t)

	calls := m.callLog(t)
	enable := position(calls, "launchctl enable gui/"+testUID+"/"+agentLbl+"\n")
	boot := position(calls, "launchctl bootstrap")
	if enable < 0 || boot < 0 || enable > boot {
		t.Errorf("want enable before bootstrap:\n%s", calls)
	}
}

// Each readiness poll makes one status call. The budget is one per poll (the
// poll count plus one) and three fixed checks around the waits.
func TestPostinstallAsksOneStatusPerPoll(t *testing.T) {
	m := newFakeMac(t)
	m.setState(t, "rogue", oldVersion+"\n") // an older server answers every poll
	m.postinstall(t, "DROIDYARD_PI_WAIT_READY=5")

	calls := m.callLog(t)
	if n := count(calls, "droidyard status"); n > 5+1+3 {
		t.Errorf("status ran %d times for 5 readiness polls:\n%s", n, calls)
	}
}

// The dashboard step runs in test mode too, through the fake binary. Here we
// check the script text the step depends on.
func TestPostinstallUpgradeStepsAreWired(t *testing.T) {
	b, err := os.ReadFile("scripts/postinstall")
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)

	order := func(first, second string) {
		t.Helper()
		i, j := strings.Index(script, first), strings.Index(script, second)
		if i < 0 || j < 0 || i > j {
			t.Errorf("%q must come before %q", first, second)
		}
	}
	order("run_as_user() {", "run_as_user stop")
	order("launchctl print-disabled", "run_as_user stop")
	order("run_as_user stop", `launchctl bootout "gui/$uid/$LABEL"`)
	order(`launchctl bootout "gui/$uid/$LABEL"`, `launchctl bootstrap "gui/$uid"`)
	order(`launchctl bootstrap "gui/$uid"`, "# 4. Open the dashboard")

	for _, want := range []string{
		"DROIDYARD_PI_WAIT_STOP",
		"DROIDYARD_PI_WAIT_READY",
		"DROIDYARD_PI_BOOTSTRAP_TRIES",
		"DROIDYARD_PI_SLEEP",
		`launchctl print "gui/$uid/$LABEL"`,   // service gone
		`launchctl print-disabled "gui/$uid"`, // Launch at login switched off
		`ask_status`,                          // one status call per poll
		`run_as_user version`,                 // the installed version
		`run_as_user open ||`,                 // dashboard open, failure tolerated
		`an older server (`,                   // message for another version
		`Check the log: $log`,                 // message with the log path
	} {
		if !strings.Contains(script, want) {
			t.Errorf("postinstall is missing %q", want)
		}
	}
	// Test mode runs the same steps, so nothing skips them.
	if strings.Contains(script, `if [ -z "$PREFIX" ]; then`) {
		t.Errorf("a test-mode skip would hide the upgrade steps")
	}
	step := script[strings.Index(script, "# 3. Stop"):]
	if strings.Contains(step, "9001") {
		t.Errorf("steps 3 and 4 must not hardcode the default port 9001")
	}
	for _, banned := range []string{"pkill", "killall", "set -e"} {
		if strings.Contains(script, banned) {
			t.Errorf("postinstall must not contain %q", banned)
		}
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
