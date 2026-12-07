package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMac is a temp folder laid out like an installed DroidYard, plus fakes
// for everything outside it. Nothing here runs launchctl, pkgutil, sudo or a
// server.
type fakeMac struct {
	t       *testing.T
	prefix  string // stands in for /
	home    string // the logged-in user's home, inside prefix
	data    string // the data folder in home
	outside string // a folder outside prefix that must never be touched
	calls   []string
	stopped []string
	// userRemoved records every path deleted through removeAsUser.
	userRemoved []string
	stuck       bool // a stop request does not stop the device
	servers     int  // stop requests sent to the server
	pauses      int
	reach       bool
	devices     []device
	out         bytes.Buffer
}

func newFakeMac(t *testing.T) *fakeMac {
	t.Helper()
	prefix := realTempDir(t)
	f := &fakeMac{t: t, prefix: prefix, home: filepath.Join(prefix, "Users", "tester"), reach: true}
	f.data = filepath.Join(f.home, "Library", "Application Support", "DroidYard")
	f.outside = realTempDir(t)

	mustWrite(t, f.prefix+appBinary, "binary")
	mustWrite(t, filepath.Join(f.prefix+appFolder, "notes.txt"), "not ours")
	mustWrite(t, filepath.Join(f.home, "Library", "LaunchAgents", agentLabel+".plist"), "plist")
	mustWrite(t, filepath.Join(f.home, "Library", "Logs", "DroidYard.log"), "log")
	if err := os.MkdirAll(filepath.Dir(f.prefix+appLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(appBinary, f.prefix+appLink); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(f.data, "sdk", "bin", "sdkmanager"), "sdk")
	mustWrite(t, filepath.Join(f.data, "avd", "pixel.avd", "config.ini"), "avd")
	mustWrite(t, filepath.Join(f.data, "avd", "pixel.ini"), "avd")
	mustWrite(t, filepath.Join(f.data, "android-home", "adbkey"), "key")
	f.writeState("", "")
	return f
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeState saves the settings the server keeps in state.json.
func (f *fakeMac) writeState(sdk, avd string) {
	f.t.Helper()
	raw, err := json.Marshal(map[string]any{
		"config":  map[string]any{"sdkPath": sdk, "avdPath": avd},
		"devices": []any{},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	mustWrite(f.t, filepath.Join(f.data, "state.json"), string(raw))
}

func (f *fakeMac) runningNow() []device {
	var out []device
	for _, d := range f.devices {
		if d.State == "running" || d.State == "stopping" {
			out = append(out, d)
		}
	}
	return out
}

// uninstaller returns a root run as the user "tester" (uid 501) with the fakes
// wired in. Tests change fields on the result.
func (f *fakeMac) uninstaller(all, yes bool) *selfUninstall {
	return &selfUninstall{
		prefix:   f.prefix,
		all:      all,
		yes:      yes,
		euid:     0,
		sudoUser: "tester",
		in:       strings.NewReader(""),
		out:      &f.out,
		consoleUser: func() (string, error) {
			return "", errors.New("no console owner in tests")
		},
		lookupUser: func(name string) (int, string, error) {
			return 501, f.home, nil
		},
		run: func(name string, args ...string) error {
			f.calls = append(f.calls, strings.Join(append([]string{name}, args...), " "))
			return nil
		},
		removeAsUser: func(path string) error {
			f.userRemoved = append(f.userRemoved, path)
			if !f.allowedAsUser(path) {
				return fmt.Errorf("fake: %s is not inside a temp folder of this test", path)
			}
			return os.RemoveAll(path)
		},
		devices: func(root string) ([]device, bool, error) {
			if !f.reach {
				return nil, false, nil
			}
			return f.runningNow(), true, nil
		},
		stopDevice: func(root, id string) error {
			f.stopped = append(f.stopped, id)
			if !f.stuck {
				for i := range f.devices {
					if f.devices[i].ID == id {
						f.devices[i].State = "stopped"
					}
				}
			}
			return nil
		},
		stopServer: func(root string) error {
			f.servers++
			return nil
		},
		pause: func() { f.pauses++ },
	}
}

func expectGone(t *testing.T, path string) {
	t.Helper()
	if pathExists(path) {
		t.Errorf("%s still exists, want it removed", path)
	}
}

func expectThere(t *testing.T, path string) {
	t.Helper()
	if !pathExists(path) {
		t.Errorf("%s is gone, want it kept", path)
	}
}

func (f *fakeMac) installerGone(t *testing.T) {
	t.Helper()
	expectGone(t, filepath.Join(f.home, "Library", "LaunchAgents", agentLabel+".plist"))
	expectGone(t, f.prefix+appLink)
	expectGone(t, f.prefix+appFolder)
	expectGone(t, filepath.Join(f.home, "Library", "Logs", "DroidYard.log"))
}

func TestUninstallTargetDispatch(t *testing.T) {
	cases := []struct {
		name  string
		pos   []string
		all   bool
		yes   bool
		self  bool
		usage bool
	}{
		{name: "no arguments removes DroidYard", self: true},
		{name: "no arguments with flags", pos: nil, all: true, yes: true, self: true},
		{name: "two arguments remove an app", pos: []string{"pixel", "com.example"}},
		{name: "one argument is a usage error", pos: []string{"pixel"}, usage: true},
		{name: "three arguments are a usage error", pos: []string{"a", "b", "c"}, usage: true},
		{name: "--all with an app removal is a usage error", pos: []string{"pixel", "com.example"}, all: true, usage: true},
		{name: "--yes with an app removal is a usage error", pos: []string{"pixel", "com.example"}, yes: true, usage: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			self, err := uninstallTarget(tc.pos, tc.all, tc.yes)
			if self != tc.self {
				t.Errorf("self = %v, want %v", self, tc.self)
			}
			var ue usageError
			isUsage := errors.As(err, &ue)
			if isUsage != tc.usage {
				t.Fatalf("usage error = %v (err %v), want %v", isUsage, err, tc.usage)
			}
			// A wrong number of arguments must name both forms.
			if len(tc.pos) != 2 && tc.usage {
				for _, want := range []string{"<name|id> <package>", "sudo droidyard uninstall"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("usage text lacks %q: %q", want, err.Error())
					}
				}
			}
		})
	}
}

func TestCmdUninstallRejectsBadArgsWithoutSideEffects(t *testing.T) {
	e := &env{out: io.Discard, errOut: io.Discard, in: strings.NewReader("")}
	for _, args := range [][]string{{"pixel"}, {"a", "b", "c"}, {"--all", "pixel", "com.example"}} {
		err := cmdUninstall(e, args)
		var ue usageError
		if !errors.As(err, &ue) {
			t.Errorf("cmdUninstall(%v) = %v, want a usage error", args, err)
		}
	}
}

func TestSelfUninstallRefusesNonRoot(t *testing.T) {
	f := newFakeMac(t)
	u := f.uninstaller(false, true)
	u.euid = 501
	err := u.uninstall()
	if err == nil || err.Error() != "run: sudo droidyard uninstall" {
		t.Fatalf("err = %v, want the sudo message", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("commands ran as non-root: %v", f.calls)
	}
	expectThere(t, f.prefix+appBinary)
	expectThere(t, f.data)
}

func TestSelfUninstallRefusesBadUser(t *testing.T) {
	f := newFakeMac(t)

	u := f.uninstaller(false, true)
	u.sudoUser = ""
	u.consoleUser = func() (string, error) { return "root", nil }
	if err := u.uninstall(); err == nil || err.Error() != noUserMsg {
		t.Errorf("root console owner: err = %v, want the no-user message", err)
	}

	u = f.uninstaller(false, true)
	u.sudoUser = "../tester"
	if err := u.uninstall(); err == nil || !strings.Contains(err.Error(), "bad user name") {
		t.Errorf("path-like user: err = %v, want a bad user name error", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("commands ran for a bad user: %v", f.calls)
	}
	expectThere(t, f.prefix+appBinary)
}

func TestSelfUninstallRefusesRunningDevices(t *testing.T) {
	f := newFakeMac(t)
	f.devices = []device{{ID: "id-pixel", Name: "pixel", State: "running"}}
	u := f.uninstaller(false, true)
	err := u.uninstall()
	if err == nil {
		t.Fatal("uninstall ran with a running device")
	}
	if !strings.Contains(err.Error(), "pixel") || !strings.Contains(err.Error(), "--all") {
		t.Errorf("refusal does not list the device or name --all: %q", err.Error())
	}
	if len(f.calls) != 0 || len(f.stopped) != 0 {
		t.Errorf("commands ran after the refusal: calls %v, stopped %v", f.calls, f.stopped)
	}
	expectThere(t, f.prefix+appBinary)
	expectThere(t, filepath.Join(f.data, "sdk", "bin", "sdkmanager"))
}

func TestSelfUninstallDefaultRemovesAppAndOnlySDK(t *testing.T) {
	f := newFakeMac(t)
	outsideSentinel := filepath.Join(f.outside, "keep.txt")
	mustWrite(t, outsideSentinel, "keep")

	u := f.uninstaller(false, true)
	if err := u.uninstall(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, f.out.String())
	}

	f.installerGone(t)
	expectGone(t, filepath.Join(f.data, "sdk"))
	expectThere(t, filepath.Join(f.data, "avd", "pixel.avd", "config.ini"))
	expectThere(t, filepath.Join(f.data, "avd", "pixel.ini"))
	expectThere(t, filepath.Join(f.data, "android-home", "adbkey"))
	expectThere(t, filepath.Join(f.data, "state.json"))
	expectThere(t, f.data)
	expectThere(t, outsideSentinel)

	wantCalls := []string{
		"launchctl bootout gui/501/" + agentLabel,
		"pkgutil --forget " + receiptID,
	}
	for _, want := range wantCalls {
		if !containsString(f.calls, want) {
			t.Errorf("command %q not run; calls were %v", want, f.calls)
		}
	}
	if f.servers != 1 {
		t.Errorf("server stop requests = %d, want 1", f.servers)
	}
	if len(f.stopped) != 0 {
		t.Errorf("devices were stopped without --all: %v", f.stopped)
	}

	// The binary is removed last, after the other files of the app folder.
	out := f.out.String()
	notesAt := strings.Index(out, "Removed: "+f.prefix+appFolder+"/notes.txt")
	binAt := strings.Index(out, "Removed: "+f.prefix+appBinary)
	if notesAt < 0 || binAt < 0 || binAt < notesAt {
		t.Errorf("binary is not removed last (notes at %d, binary at %d)", notesAt, binAt)
	}
}

func TestSelfUninstallLeavesLinkToOtherFile(t *testing.T) {
	f := newFakeMac(t)
	link := f.prefix + appLink
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/opt/elsewhere/droidyard", link); err != nil {
		t.Fatal(err)
	}
	if err := f.uninstaller(false, true).uninstall(); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	expectThere(t, link)
}

func TestSelfUninstallKeepsCustomSDKFolders(t *testing.T) {
	t.Run("custom folder outside the data folder", func(t *testing.T) {
		f := newFakeMac(t)
		custom := filepath.Join(f.outside, "sdk")
		mustWrite(t, filepath.Join(custom, "bin", "sdkmanager"), "custom")
		f.writeState(custom, "")
		if err := f.uninstaller(false, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectThere(t, filepath.Join(custom, "bin", "sdkmanager"))
		expectGone(t, filepath.Join(f.data, "sdk"))
	})
	t.Run("custom folder inside the default SDK folder", func(t *testing.T) {
		f := newFakeMac(t)
		custom := filepath.Join(f.data, "sdk", "custom")
		mustWrite(t, filepath.Join(custom, "bin", "sdkmanager"), "custom")
		f.writeState(custom, "")
		if err := f.uninstaller(false, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectThere(t, filepath.Join(custom, "bin", "sdkmanager"))
		expectThere(t, filepath.Join(f.data, "sdk"))
	})
	t.Run("state.json unreadable keeps the SDK", func(t *testing.T) {
		f := newFakeMac(t)
		mustWrite(t, filepath.Join(f.data, "state.json"), "{not json")
		if err := f.uninstaller(false, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectThere(t, filepath.Join(f.data, "sdk", "bin", "sdkmanager"))
	})
}

func TestSelfUninstallKeepsSDKWhenAVDInsideIt(t *testing.T) {
	f := newFakeMac(t)
	avd := filepath.Join(f.data, "sdk", "custom-avd")
	mustWrite(t, filepath.Join(avd, "pixel.ini"), "x")
	f.writeState("", avd)
	if err := f.uninstaller(false, true).uninstall(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, f.out.String())
	}
	if !strings.Contains(f.out.String(), "  the virtual devices folder is inside it, so the SDK is kept\n") {
		t.Errorf("plan does not say the SDK is kept:\n%s", f.out.String())
	}
	expectThere(t, filepath.Join(f.data, "sdk", "bin", "sdkmanager"))
	expectThere(t, filepath.Join(avd, "pixel.ini"))
	f.installerGone(t)
}

func TestSelfUninstallConfirmation(t *testing.T) {
	t.Run("no terminal refuses and removes nothing", func(t *testing.T) {
		f := newFakeMac(t)
		u := f.uninstaller(false, false)
		err := u.uninstall()
		if err == nil || !strings.Contains(err.Error(), "--yes") {
			t.Fatalf("err = %v, want a refusal that names --yes", err)
		}
		expectThere(t, f.prefix+appBinary)
		if len(f.calls) != 0 {
			t.Errorf("commands ran: %v", f.calls)
		}
	})
	t.Run("answer no", func(t *testing.T) {
		f := newFakeMac(t)
		u := f.uninstaller(false, false)
		u.terminal = true
		u.in = strings.NewReader("n\n")
		if err := u.uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		if !strings.Contains(f.out.String(), "Nothing done.") {
			t.Errorf("no 'Nothing done.' in output:\n%s", f.out.String())
		}
		expectThere(t, f.prefix+appBinary)
		if len(f.calls) != 0 {
			t.Errorf("commands ran after a no: %v", f.calls)
		}
	})
	t.Run("answer yes", func(t *testing.T) {
		f := newFakeMac(t)
		u := f.uninstaller(false, false)
		u.terminal = true
		u.in = strings.NewReader("y\n")
		if err := u.uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		f.installerGone(t)
	})
}

func TestSelfUninstallAllStopsDevicesAndDeletesData(t *testing.T) {
	f := newFakeMac(t)
	f.devices = []device{{ID: "id-pixel", Name: "pixel", State: "running"}}
	outsideSentinel := filepath.Join(f.outside, "keep.txt")
	mustWrite(t, outsideSentinel, "keep")

	u := f.uninstaller(true, true)
	if err := u.uninstall(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, f.out.String())
	}

	if !containsString(f.stopped, "id-pixel") {
		t.Errorf("pixel was not stopped; stopped = %v", f.stopped)
	}
	f.installerGone(t)
	expectGone(t, f.data)
	expectThere(t, outsideSentinel)
	if f.servers != 1 {
		t.Errorf("server stop requests = %d, want 1", f.servers)
	}
}

func TestSelfUninstallAllStopsBeforeDeleting(t *testing.T) {
	f := newFakeMac(t)
	f.devices = []device{{ID: "id-pixel", Name: "pixel", State: "running"}}
	f.stuck = true
	u := f.uninstaller(true, true)
	err := u.uninstall()
	if err == nil || !strings.Contains(err.Error(), "did not stop") {
		t.Fatalf("err = %v, want a did-not-stop error", err)
	}
	if f.pauses != stopChecks-1 {
		t.Errorf("waited %d times, want %d", f.pauses, stopChecks-1)
	}
	if containsString(f.calls, "launchctl bootout gui/501/"+agentLabel) {
		t.Error("the agent was unloaded although the devices did not stop")
	}
	expectThere(t, f.prefix+appBinary)
	expectThere(t, filepath.Join(f.data, "avd", "pixel.ini"))
	expectThere(t, f.prefix+appLink)
}

func TestSelfUninstallAllWaitsForStoppingDevice(t *testing.T) {
	f := newFakeMac(t)
	f.devices = []device{{ID: "id-pixel", Name: "pixel", State: "stopping"}}
	u := f.uninstaller(true, true)
	u.pause = func() {
		f.pauses++
		for i := range f.devices {
			f.devices[i].State = "stopped"
		}
	}
	if err := u.uninstall(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, f.out.String())
	}
	if containsString(f.stopped, "id-pixel") {
		t.Errorf("stop was sent to a device that is already stopping: %v", f.stopped)
	}
	if f.pauses != 1 {
		t.Errorf("waited %d times, want 1", f.pauses)
	}
	f.installerGone(t)
	expectGone(t, f.data)
}

func TestSelfUninstallAllStopFailureRemovesNothing(t *testing.T) {
	f := newFakeMac(t)
	f.devices = []device{{ID: "id-pixel", Name: "pixel", State: "running"}}
	u := f.uninstaller(true, true)
	u.stopDevice = func(root, id string) error { return errors.New("server said no") }
	err := u.uninstall()
	if err == nil || !strings.Contains(err.Error(), "stop pixel") {
		t.Fatalf("err = %v, want a stop pixel error", err)
	}
	expectThere(t, f.prefix+appBinary)
	expectThere(t, f.data)
}

func TestSelfUninstallAllCustomAVDFolder(t *testing.T) {
	t.Run("AVD folder with devices is deleted", func(t *testing.T) {
		f := newFakeMac(t)
		avd := filepath.Join(f.outside, "avd")
		mustWrite(t, filepath.Join(avd, "pixel.avd", "config.ini"), "x")
		mustWrite(t, filepath.Join(avd, "pixel.ini"), "x")
		f.writeState("", avd)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectGone(t, avd)
		expectGone(t, f.data)
	})
	t.Run("devices are deleted and an unrelated file keeps the folder", func(t *testing.T) {
		f := newFakeMac(t)
		avd := filepath.Join(f.outside, "avd")
		mustWrite(t, filepath.Join(avd, "pixel.avd", "config.ini"), "x")
		mustWrite(t, filepath.Join(avd, "pixel.ini"), "x")
		mustWrite(t, filepath.Join(avd, "tablet.avd", "config.ini"), "x")
		mustWrite(t, filepath.Join(avd, "tablet.ini"), "x")
		mustWrite(t, filepath.Join(avd, "notes.txt"), "keep me")
		f.writeState("", avd)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectGone(t, filepath.Join(avd, "pixel.avd"))
		expectGone(t, filepath.Join(avd, "pixel.ini"))
		expectGone(t, filepath.Join(avd, "tablet.avd"))
		expectGone(t, filepath.Join(avd, "tablet.ini"))
		expectThere(t, filepath.Join(avd, "notes.txt"))
		expectThere(t, avd)
		if !strings.Contains(f.out.String(), "Kept "+avd+": it holds other files") {
			t.Errorf("output does not say the folder was kept:\n%s", f.out.String())
		}
	})
	t.Run("folder with other files is kept", func(t *testing.T) {
		f := newFakeMac(t)
		avd := filepath.Join(f.outside, "photos")
		mustWrite(t, filepath.Join(avd, "holiday.jpg"), "x")
		f.writeState("", avd)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectThere(t, filepath.Join(avd, "holiday.jpg"))
		expectGone(t, f.data)
	})
	t.Run("home folder is kept", func(t *testing.T) {
		f := newFakeMac(t)
		mustWrite(t, filepath.Join(f.home, "Documents", "a.txt"), "x")
		f.writeState("", f.home)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectThere(t, filepath.Join(f.home, "Documents", "a.txt"))
	})
	t.Run("relative path is kept", func(t *testing.T) {
		f := newFakeMac(t)
		f.writeState("", "avd/pixel")
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectGone(t, f.data)
	})
	t.Run("without --all the custom folder is never touched", func(t *testing.T) {
		f := newFakeMac(t)
		avd := filepath.Join(f.outside, "avd")
		mustWrite(t, filepath.Join(avd, "pixel.ini"), "x")
		f.writeState("", avd)
		if err := f.uninstaller(false, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		expectThere(t, filepath.Join(avd, "pixel.ini"))
	})
}

func TestSelfUninstallNeverTouchesOutsidePrefixExceptValidatedAVD(t *testing.T) {
	f := newFakeMac(t)
	customSDK := filepath.Join(f.outside, "sdk")
	mustWrite(t, filepath.Join(customSDK, "bin", "sdkmanager"), "sdk")
	notesFolder := filepath.Join(f.outside, "avd")
	mustWrite(t, filepath.Join(notesFolder, "notes.txt"), "x")
	f.writeState(customSDK, notesFolder)

	if err := f.uninstaller(true, true).uninstall(); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	expectThere(t, filepath.Join(customSDK, "bin", "sdkmanager"))
	expectThere(t, filepath.Join(notesFolder, "notes.txt"))
	for _, line := range strings.Split(f.out.String(), "\n") {
		if strings.HasPrefix(line, "Removed: ") && !strings.Contains(line, f.prefix) {
			t.Errorf("removed something outside the prefix: %q", line)
		}
	}

	u := f.uninstaller(true, true)
	if err := u.remove(f.outside); err == nil {
		t.Error("remove accepted a folder outside the prefix")
	}
	if err := u.remove(f.prefix); err == nil {
		t.Error("remove accepted the prefix itself")
	}
	expectThere(t, f.outside)
	expectThere(t, f.prefix)
}

func TestAVDFolderProblem(t *testing.T) {
	home := t.TempDir()
	empty := t.TempDir()
	withINI := t.TempDir()
	mustWrite(t, filepath.Join(withINI, "pixel.ini"), "x")
	withOther := t.TempDir()
	mustWrite(t, filepath.Join(withOther, "notes.txt"), "x")
	asFile := filepath.Join(t.TempDir(), "file.ini")
	mustWrite(t, asFile, "x")

	cases := []struct {
		name string
		dir  string
		ok   bool
	}{
		{"relative path", "avd/pixel", false},
		{"root folder", "/", false},
		{"home folder", home, false},
		{"folder above home", filepath.Dir(home), false},
		{"empty folder", empty, true},
		{"folder with .ini entries", withINI, true},
		{"folder with other files", withOther, false},
		{"a file, not a folder", asFile, false},
		{"missing folder has nothing to delete", filepath.Join(empty, "missing"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			why := avdFolderProblem(tc.dir, home)
			if (why == "") != tc.ok {
				t.Errorf("avdFolderProblem(%q) = %q, want ok=%v", tc.dir, why, tc.ok)
			}
		})
	}
}

// realTempDir is t.TempDir with symlinks resolved. On macOS /var is a link to
// /private/var, and the symlink checks compare a path with its resolved form.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// allowedAsUser is the test stand-in for the guard on removeAsUser. It deletes
// only inside one of the two temp folders of a test: the prefix that stands for
// /, and the outside folder that holds custom AVD folders.
func (f *fakeMac) allowedAsUser(path string) bool {
	clean := filepath.Clean(path)
	for _, root := range []string{f.prefix, f.outside} {
		if clean != root && within(root, clean) {
			return true
		}
	}
	return false
}

// expectNothingRemoved checks that a refused uninstall changed nothing.
func (f *fakeMac) expectNothingRemoved(t *testing.T) {
	t.Helper()
	expectThere(t, f.prefix+appBinary)
	expectThere(t, filepath.Join(f.home, "Library", "LaunchAgents", agentLabel+".plist"))
	expectThere(t, filepath.Join(f.home, "Library", "Logs", "DroidYard.log"))
	if len(f.calls) != 0 || len(f.userRemoved) != 0 || f.servers != 0 {
		t.Errorf("something ran after the refusal: calls %v, user removals %v, server stops %d", f.calls, f.userRemoved, f.servers)
	}
}

func TestSelfUninstallRefusesSymlinkedDataFolder(t *testing.T) {
	t.Run("data folder is a symlink", func(t *testing.T) {
		f := newFakeMac(t)
		target := filepath.Join(f.outside, "elsewhere")
		if err := os.Rename(f.data, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, f.data); err != nil {
			t.Fatal(err)
		}
		err := f.uninstaller(true, true).uninstall()
		if err == nil || !strings.Contains(err.Error(), "refusing: "+f.data+" is a symlink or sits behind one") {
			t.Fatalf("err = %v, want a refusal that names the data folder", err)
		}
		f.expectNothingRemoved(t)
		expectThere(t, filepath.Join(target, "sdk", "bin", "sdkmanager"))
	})
	t.Run("folder above the data folder is a symlink", func(t *testing.T) {
		f := newFakeMac(t)
		support := filepath.Join(f.home, "Library", "Application Support")
		target := filepath.Join(f.outside, "support")
		if err := os.Rename(support, target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, support); err != nil {
			t.Fatal(err)
		}
		err := f.uninstaller(false, true).uninstall()
		if err == nil || !strings.Contains(err.Error(), "is a symlink or sits behind one") {
			t.Fatalf("err = %v, want a symlink refusal", err)
		}
		f.expectNothingRemoved(t)
		expectThere(t, filepath.Join(target, "DroidYard", "sdk", "bin", "sdkmanager"))
	})
}

func TestSelfUninstallKeepsSymlinkedAVDFolder(t *testing.T) {
	t.Run("folder is a symlink", func(t *testing.T) {
		f := newFakeMac(t)
		target := filepath.Join(f.outside, "real-avd")
		mustWrite(t, filepath.Join(target, "pixel.ini"), "x")
		link := filepath.Join(f.outside, "avd-link")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		f.writeState("", link)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v\n%s", err, f.out.String())
		}
		expectThere(t, filepath.Join(target, "pixel.ini"))
		expectThere(t, link)
		if !strings.Contains(f.out.String(), "Keeps the AVD folder "+link+": it is a symlink or sits behind one") {
			t.Errorf("output does not say the AVD folder was kept:\n%s", f.out.String())
		}
		expectGone(t, f.data)
	})
	t.Run("folder sits behind a symlink", func(t *testing.T) {
		f := newFakeMac(t)
		target := filepath.Join(f.outside, "real")
		mustWrite(t, filepath.Join(target, "avd", "pixel.ini"), "x")
		parent := filepath.Join(f.outside, "parent-link")
		if err := os.Symlink(target, parent); err != nil {
			t.Fatal(err)
		}
		avd := filepath.Join(parent, "avd")
		f.writeState("", avd)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v\n%s", err, f.out.String())
		}
		expectThere(t, filepath.Join(target, "avd", "pixel.ini"))
		if !strings.Contains(f.out.String(), "Keeps the AVD folder "+avd+": it is a symlink or sits behind one") {
			t.Errorf("output does not say the AVD folder was kept:\n%s", f.out.String())
		}
		for _, p := range f.userRemoved {
			if strings.HasPrefix(p, target) {
				t.Errorf("removed %s, which is behind a symlink", p)
			}
		}
	})
}

func TestSelfUninstallSkipsSymlinkEntries(t *testing.T) {
	f := newFakeMac(t)
	avd := filepath.Join(f.outside, "avd")
	victimFile := filepath.Join(f.outside, "victim.ini")
	victimDir := filepath.Join(f.outside, "victim.avd")
	mustWrite(t, victimFile, "keep")
	mustWrite(t, filepath.Join(victimDir, "config.ini"), "keep")
	mustWrite(t, filepath.Join(avd, "tablet.ini"), "x")
	if err := os.Symlink(victimFile, filepath.Join(avd, "pixel.ini")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victimDir, filepath.Join(avd, "pixel.avd")); err != nil {
		t.Fatal(err)
	}
	f.writeState("", avd)
	if err := f.uninstaller(true, true).uninstall(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, f.out.String())
	}
	expectThere(t, victimFile)
	expectThere(t, filepath.Join(victimDir, "config.ini"))
	expectThere(t, filepath.Join(avd, "pixel.ini"))
	expectThere(t, filepath.Join(avd, "pixel.avd"))
	expectGone(t, filepath.Join(avd, "tablet.ini"))
	expectThere(t, avd)
	if !strings.Contains(f.out.String(), "Skipped symlink, its target is not touched: "+filepath.Join(avd, "pixel.ini")) {
		t.Errorf("output does not say the symlink was skipped:\n%s", f.out.String())
	}
	for _, p := range f.userRemoved {
		if p == victimFile || p == victimDir || p == filepath.Join(avd, "pixel.ini") || p == filepath.Join(avd, "pixel.avd") {
			t.Errorf("removed %s, a symlink entry or its target", p)
		}
	}
}

func TestSelfUninstallDeletesUserFilesAsUser(t *testing.T) {
	t.Run("uninstall --all", func(t *testing.T) {
		f := newFakeMac(t)
		avd := filepath.Join(f.outside, "avd")
		mustWrite(t, filepath.Join(avd, "pixel.ini"), "x")
		mustWrite(t, filepath.Join(avd, "pixel.avd", "config.ini"), "x")
		f.writeState("", avd)
		if err := f.uninstaller(true, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v\n%s", err, f.out.String())
		}
		f.installerGone(t)
		expectGone(t, f.data)
		expectGone(t, avd)
		for _, want := range []string{
			filepath.Join(f.home, "Library", "LaunchAgents", agentLabel+".plist"),
			filepath.Join(f.home, "Library", "Logs", "DroidYard.log"),
			f.data,
			filepath.Join(avd, "pixel.ini"),
			filepath.Join(avd, "pixel.avd"),
			avd,
		} {
			if !containsString(f.userRemoved, want) {
				t.Errorf("%s was not removed as the user; user removals were %v", want, f.userRemoved)
			}
		}
		assertNotUserRemoved(t, f)
	})
	t.Run("default uninstall", func(t *testing.T) {
		f := newFakeMac(t)
		if err := f.uninstaller(false, true).uninstall(); err != nil {
			t.Fatalf("uninstall: %v\n%s", err, f.out.String())
		}
		for _, want := range []string{
			filepath.Join(f.home, "Library", "LaunchAgents", agentLabel+".plist"),
			filepath.Join(f.home, "Library", "Logs", "DroidYard.log"),
			filepath.Join(f.data, "sdk"),
		} {
			if !containsString(f.userRemoved, want) {
				t.Errorf("%s was not removed as the user; user removals were %v", want, f.userRemoved)
			}
		}
		if containsString(f.userRemoved, f.data) {
			t.Error("the data folder was removed although the default uninstall keeps it")
		}
		assertNotUserRemoved(t, f)
	})
}

// assertNotUserRemoved checks that root removed the app folder, the binary and
// the link itself, and that none of them went through removeAsUser.
func assertNotUserRemoved(t *testing.T, f *fakeMac) {
	t.Helper()
	for _, root := range []string{f.prefix + appFolder, f.prefix + appBinary, f.prefix + appLink} {
		if containsString(f.userRemoved, root) {
			t.Errorf("%s was removed as the user, want root", root)
		}
	}
}

func TestSelfUninstallContinuesWhenSavedAddressUnusable(t *testing.T) {
	f := newFakeMac(t)
	reason := "the saved address 192.168.1.5:9123 is not loopback"
	u := f.uninstaller(false, true)
	u.devices = func(root string) ([]device, bool, error) {
		return nil, false, errors.New(reason)
	}
	if err := u.uninstall(); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, f.out.String())
	}
	want := "  Could not reach the server at its saved address (" + reason + "). Running devices cannot be checked: stop them yourself if any run.\n"
	if !strings.Contains(f.out.String(), want) {
		t.Errorf("plan lacks the unreachable line:\n%s", f.out.String())
	}
	if f.servers != 0 {
		t.Errorf("server stop requests = %d, want 0 when the address is unusable", f.servers)
	}
	f.installerGone(t)
}

func TestSelfUninstallStopsOnServerErrorWhenReachable(t *testing.T) {
	f := newFakeMac(t)
	u := f.uninstaller(false, true)
	u.devices = func(root string) ([]device, bool, error) {
		return nil, true, errors.New("boom")
	}
	err := u.uninstall()
	if err == nil || !strings.Contains(err.Error(), "ask the server for its devices") {
		t.Fatalf("err = %v, want the server error", err)
	}
	f.expectNothingRemoved(t)
}

func TestUninstallDevicesSavedAddressUnusable(t *testing.T) {
	root := t.TempDir()
	saveListenIn(t, root, "192.168.1.5:9123")
	e := &env{}
	running, reachable, err := e.uninstallDevices(root)
	if err == nil || reachable || len(running) != 0 {
		t.Fatalf("uninstallDevices = %v, %v, %v; want an error, unreachable, no devices", running, reachable, err)
	}
}

func TestSelfUninstallRefusesWhenGroupUnknown(t *testing.T) {
	f := newFakeMac(t)
	u := f.uninstaller(true, true)
	u.removeAsUser = nil
	u.sudoUser = "no-such-user-droidyard-test"
	err := u.uninstall()
	if err == nil || !strings.Contains(err.Error(), "find the group") {
		t.Fatalf("err = %v, want a group lookup error", err)
	}
	f.expectNothingRemoved(t)
}

func TestLookupMacGroupUnknownUser(t *testing.T) {
	if _, err := lookupMacGroup("no-such-user-droidyard-test"); err == nil || !strings.Contains(err.Error(), "find the group of user") {
		t.Fatalf("err = %v, want a group lookup error", err)
	}
}

func TestSelfUninstallRemovalErrorStopsBeforeRoot(t *testing.T) {
	f := newFakeMac(t)
	u := f.uninstaller(false, true)
	u.removeAsUser = func(path string) error { return errors.New("rm said no") }
	err := u.uninstall()
	if err == nil || !strings.Contains(err.Error(), "rm said no") {
		t.Fatalf("err = %v, want the removal error", err)
	}
	expectThere(t, f.prefix+appBinary)
	expectThere(t, f.prefix+appLink)
}

// userRemover runs the real /bin/rm as the current user, on a temp folder, to
// check the production remover: a symlink is removed and its target is kept.
func TestUserRemoverRemovesLinkNotTarget(t *testing.T) {
	dir := realTempDir(t)
	target := filepath.Join(dir, "target.txt")
	mustWrite(t, target, "keep")
	folder := filepath.Join(dir, "folder")
	mustWrite(t, filepath.Join(folder, "file"), "x")
	if err := os.Symlink(target, filepath.Join(folder, "link")); err != nil {
		t.Fatal(err)
	}
	if err := userRemover(os.Getuid(), os.Getgid())(folder); err != nil {
		t.Fatalf("userRemover: %v", err)
	}
	expectGone(t, folder)
	expectThere(t, target)
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
