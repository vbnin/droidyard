package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeLaunchctl records the launchctl calls a test makes. Tests never run the
// real launchctl.
type fakeLaunchctl struct {
	calls [][]string
	out   string
	err   error
}

func (f *fakeLaunchctl) run(args ...string) (string, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	return f.out, f.err
}

// newLaunchTestManager returns a manager whose LaunchAgents folder is a temp
// dir, whose launchctl is a fake, and whose program path is exe. The real
// ~/Library/LaunchAgents and the real launchctl are never touched.
func newLaunchTestManager(t *testing.T, exe string) (*Manager, *fakeLaunchctl, string) {
	t.Helper()
	m := newTestManager(t)
	agents := t.TempDir()
	m.agentsDir = agents
	fake := &fakeLaunchctl{}
	m.launchctl = fake.run
	m.executable = func() (string, error) { return exe, nil }
	return m, fake, agents
}

func launchPlistPath(t *testing.T, agents string) string {
	t.Helper()
	return filepath.Join(agents, launchLabel+".plist")
}

func TestLaunchAgentGetNotInstalled(t *testing.T) {
	m, fake, agents := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	rec := call(t, m, http.MethodGet, "/api/server/launchagent", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var v launchAgentView
	decode(t, rec, &v)
	if v.Installed || !v.Enabled || v.Binary != "" {
		t.Errorf("got %+v, want not installed, enabled, no binary", v)
	}
	if v.Plist != launchPlistPath(t, agents) {
		t.Errorf("plist = %q, want %q", v.Plist, launchPlistPath(t, agents))
	}
	if len(fake.calls) != 1 || !reflect.DeepEqual(fake.calls[0], []string{"print-disabled", launchDomain()}) {
		t.Errorf("launchctl calls = %v, want one print-disabled on %s", fake.calls, launchDomain())
	}
}

func TestLaunchAgentGetInstalledAndDisabled(t *testing.T) {
	m, fake, agents := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	plist := launchPlistPath(t, agents)
	if err := os.WriteFile(plist, buildLaunchPlist("/opt/droidyard/bin/droidyard", "", "/tmp/x.log"), 0o644); err != nil {
		t.Fatal(err)
	}
	fake.out = "disabled services = {\n\t\"com.apple.other\" => enabled\n\t\"" + launchLabel + "\" => disabled\n}\n"
	rec := call(t, m, http.MethodGet, "/api/server/launchagent", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var v launchAgentView
	decode(t, rec, &v)
	if !v.Installed || v.Enabled {
		t.Errorf("got %+v, want installed and disabled", v)
	}
	if v.Binary != "/opt/droidyard/bin/droidyard" {
		t.Errorf("binary = %q", v.Binary)
	}
	if v.Plist != plist {
		t.Errorf("plist = %q, want %q", v.Plist, plist)
	}
}

func TestLaunchAgentGetAssumesEnabledWhenCheckFails(t *testing.T) {
	m, fake, _ := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	fake.err = fmt.Errorf("launchctl unavailable")
	fake.out = `"` + launchLabel + `" => disabled`
	var v launchAgentView
	decode(t, call(t, m, http.MethodGet, "/api/server/launchagent", "", nil), &v)
	if !v.Enabled {
		t.Errorf("enabled = false, want true when the check fails")
	}
}

func TestLaunchDisabledParser(t *testing.T) {
	label := launchLabel
	cases := map[string]bool{
		"":                                  false,
		`"` + label + `" => enabled`:        false,
		`"` + label + `" => disabled`:       true,
		`"` + label + `" => true`:           true,
		`"` + label + `" => false`:          false,
		`"` + label + `.other" => disabled`: false,
		`"com.apple.x" => disabled`:         false,
	}
	for out, want := range cases {
		if got := launchDisabled(out, label); got != want {
			t.Errorf("launchDisabled(%q) = %v, want %v", out, got, want)
		}
	}
}

func TestLaunchAgentEnableWritesPlistAndEnables(t *testing.T) {
	// The path has characters that must be escaped in XML.
	exe := "/opt/Dy & Co <1>/droidyard"
	m, fake, agents := newLaunchTestManager(t, exe)
	rec := call(t, m, http.MethodPost, "/api/server/launchagent", `{"enabled":true}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var act launchAgentAction
	decode(t, rec, &act)
	if !act.OK || !act.Installed || !act.Enabled {
		t.Errorf("answer %+v", act)
	}
	if !strings.Contains(act.Note, "Takes effect at your next login") || !strings.Contains(act.Note, exe) {
		t.Errorf("note %q must say when it takes effect and name the binary", act.Note)
	}

	plist := launchPlistPath(t, agents)
	fi, err := os.Stat(plist)
	if err != nil {
		t.Fatalf("plist not written: %v", err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("plist mode = %o, want 644", fi.Mode().Perm())
	}
	data, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{
		"<string>" + launchLabel + "</string>",
		"<key>RunAtLoad</key>",
		"<key>SuccessfulExit</key>",
		"Dy &amp; Co &lt;1&gt;",
		"<string>serve</string>",
		"<string>-root</string>",
		"<string>" + m.root + "</string>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("plist lacks %q:\n%s", want, s)
		}
	}
	for _, bad := range []string{"-sdk", "-listen", "bootstrap"} {
		if strings.Contains(s, bad) {
			t.Errorf("plist must not contain %q", bad)
		}
	}
	if got := plistBinary(data); got != exe {
		t.Errorf("plist binary = %q, want %q", got, exe)
	}
	if err := plistWellFormed(data); err != nil {
		t.Errorf("plist is not well-formed XML: %v", err)
	}

	want := [][]string{{"enable", launchTarget()}}
	if !reflect.DeepEqual(fake.calls, want) {
		t.Errorf("launchctl calls = %v, want %v (no bootstrap, no bootout)", fake.calls, want)
	}
}

func TestLaunchAgentEnableWithDefaultRootOmitsRootArg(t *testing.T) {
	m, _, agents := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	def := defaultDataRoot()
	if def == "" {
		t.Skip("no home folder")
	}
	m.root = def
	wantStatus(t, call(t, m, http.MethodPost, "/api/server/launchagent", `{"enabled":true}`, nil), http.StatusOK)
	data, err := os.ReadFile(launchPlistPath(t, agents))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "-root") {
		t.Errorf("default root must not be passed:\n%s", data)
	}
}

func TestLaunchAgentEnableKeepsExistingPlist(t *testing.T) {
	m, fake, agents := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	plist := launchPlistPath(t, agents)
	old := buildLaunchPlist("/opt/old/droidyard", "", "/tmp/x.log")
	if err := os.WriteFile(plist, old, 0o644); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/server/launchagent", `{"enabled":true}`, nil), http.StatusOK)
	got, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(old) {
		t.Errorf("an existing plist was rewritten")
	}
	if len(fake.calls) != 1 || fake.calls[0][0] != "enable" {
		t.Errorf("launchctl calls = %v", fake.calls)
	}
}

func TestLaunchAgentRefusesTempFolderBinary(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "droidyard")
	m, fake, agents := newLaunchTestManager(t, exe)
	rec := call(t, m, http.MethodPost, "/api/server/launchagent", `{"enabled":true}`, nil)
	wantStatus(t, rec, http.StatusConflict)
	if _, err := os.Stat(launchPlistPath(t, agents)); !os.IsNotExist(err) {
		t.Errorf("a plist was written for a temp binary")
	}
	if len(fake.calls) != 0 {
		t.Errorf("launchctl ran for a temp binary: %v", fake.calls)
	}
}

func TestLaunchAgentDisableKeepsFile(t *testing.T) {
	m, fake, agents := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	plist := launchPlistPath(t, agents)
	if err := os.WriteFile(plist, buildLaunchPlist("/opt/droidyard/bin/droidyard", "", "/tmp/x.log"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := call(t, m, http.MethodPost, "/api/server/launchagent", `{"enabled":false}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var act launchAgentAction
	decode(t, rec, &act)
	if !act.OK || act.Enabled || !act.Installed {
		t.Errorf("answer %+v", act)
	}
	if _, err := os.Stat(plist); err != nil {
		t.Errorf("disable removed the plist: %v", err)
	}
	want := [][]string{{"disable", launchTarget()}}
	if !reflect.DeepEqual(fake.calls, want) {
		t.Errorf("launchctl calls = %v, want %v", fake.calls, want)
	}
}

func TestLaunchAgentDisableWithoutPlist(t *testing.T) {
	m, fake, agents := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	rec := call(t, m, http.MethodPost, "/api/server/launchagent", `{"enabled":false}`, nil)
	wantStatus(t, rec, http.StatusOK)
	if _, err := os.Stat(launchPlistPath(t, agents)); !os.IsNotExist(err) {
		t.Errorf("disable wrote a plist")
	}
	if len(fake.calls) != 1 || fake.calls[0][0] != "disable" {
		t.Errorf("launchctl calls = %v", fake.calls)
	}
}

func TestLaunchAgentBadBodies(t *testing.T) {
	m, fake, _ := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	for _, body := range []string{"{", `{"enabled":"yes"}`, `{}`, ``} {
		rec := call(t, m, http.MethodPost, "/api/server/launchagent", body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: got %d, want 400", body, rec.Code)
		}
	}
	if len(fake.calls) != 0 {
		t.Errorf("a bad body ran launchctl: %v", fake.calls)
	}
}

func TestLaunchAgentMethodNotAllowed(t *testing.T) {
	m, _, _ := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	for _, method := range []string{http.MethodDelete, http.MethodPut} {
		wantStatus(t, call(t, m, method, "/api/server/launchagent", "", nil), http.StatusMethodNotAllowed)
	}
}

func TestLaunchAgentRoutesAreListed(t *testing.T) {
	m, _, _ := newLaunchTestManager(t, "/opt/droidyard/bin/droidyard")
	found := map[string]bool{}
	for _, rt := range m.routeList() {
		found[rt.pattern] = true
	}
	for _, p := range []string{"GET /api/server/launchagent", "POST /api/server/launchagent"} {
		if !found[p] {
			t.Errorf("route %q missing from routeList", p)
		}
	}
}

func TestPlistBinaryRoundTrip(t *testing.T) {
	for _, bin := range []string{"/usr/local/bin/droidyard", "/a&b/<c>/\"d\"/'e'"} {
		data := buildLaunchPlist(bin, "/r&s", "/l.log")
		if got := plistBinary(data); got != bin {
			t.Errorf("plistBinary = %q, want %q", got, bin)
		}
	}
	if got := plistBinary([]byte("not xml")); got != "" {
		t.Errorf("plistBinary(garbage) = %q, want empty", got)
	}
}
