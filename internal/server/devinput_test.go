package server

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// handwritingCall matches the one adb call that turns stylus handwriting off.
var handwritingCall = regexp.MustCompile(`^shell settings put secure stylus_handwriting_enabled '0'$`)

func TestStylusHandwritingOffAfterBoot(t *testing.T) {
	m, fake := opsManager(t)
	m.applyStylusHandwriting("d-run001")
	calls := fake.recorded()
	if len(calls) != 1 {
		t.Fatalf("adb calls = %d, want 1: %q", len(calls), fake.joined())
	}
	if calls[0].serial != "emulator-5554" {
		t.Errorf("serial = %q, want emulator-5554", calls[0].serial)
	}
	if line := fake.joined(); !handwritingCall.MatchString(line) {
		t.Errorf("call = %q, want settings put secure stylus_handwriting_enabled '0'", line)
	}
}

func TestStylusHandwritingNotRunningNoCall(t *testing.T) {
	m, fake := opsManager(t)
	m.applyStylusHandwriting("d-off001")
	m.applyStylusHandwriting("d-missing")
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb calls = %d, want 0: %q", n, fake.joined())
	}
}

func TestStylusHandwritingFailureIsLoggedOnly(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func([]string) (string, error) { return "", errors.New("device offline") }
	m.applyStylusHandwriting("d-run001")
	if n := len(fake.recorded()); n != 1 {
		t.Fatalf("adb calls = %d, want 1 (no retry)", n)
	}
	m.mu.Lock()
	st := m.devices[indexOf(m.devices, "d-run001")].State
	m.mu.Unlock()
	if st != DeviceRunning {
		t.Errorf("state = %s after a failed setting, want running", st)
	}
}

func TestEnableKeyboardAtLaunchRewritesConfig(t *testing.T) {
	m := newTestManager(t)
	m.emu.AVDHome = t.TempDir()
	dir := filepath.Join(m.emu.AVDHome, "old.avd")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.ini")
	if err := os.WriteFile(path, []byte("AvdId=old\nhw.keyboard=no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.enableKeyboardConfig("old")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "AvdId=old\nhw.keyboard=yes\n" {
		t.Fatalf("config.ini = %q, want hw.keyboard=yes", got)
	}
}

func TestEnableKeyboardAtLaunchMissingAVDIsIgnored(t *testing.T) {
	m := newTestManager(t)
	m.emu.AVDHome = t.TempDir()
	m.enableKeyboardConfig("nothere")
	if _, err := os.Stat(filepath.Join(m.emu.AVDHome, "nothere.avd")); !os.IsNotExist(err) {
		t.Fatalf("a missing AVD was created: %v", err)
	}
}
