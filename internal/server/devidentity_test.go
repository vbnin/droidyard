package server

import (
	"bytes"
	"crypto/rand"
	"errors"
	"regexp"
	"strings"
	"testing"

	"droidyard/internal/adbctl"
)

// fixedAndroidRandom makes newAndroidID draw bytes 01..08, so the ID is
// 0102030405060708. The reader is restored when the test ends.
func fixedAndroidRandom(t *testing.T) {
	t.Helper()
	old := androidIDRandom
	androidIDRandom = bytes.NewReader([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	t.Cleanup(func() { androidIDRandom = old })
}

// brokenAndroidRandom is a random source that always fails.
type brokenAndroidRandom struct{}

func (brokenAndroidRandom) Read([]byte) (int, error) {
	return 0, errors.New("no entropy")
}

// androidIDCall matches the one adb call that sets a fresh Android ID.
var androidIDCall = regexp.MustCompile(`^shell settings put secure android_id '[0-9a-f]{16}'$`)

// androidIDManager returns a Manager with a fake adb. d-clone1 is a running
// clone (FreshID), d-plain1 a running device without it, d-stop01 a stopped
// clone and d-boot01 a clone that is starting.
func androidIDManager(t *testing.T) (*Manager, *fakeADB) {
	t.Helper()
	m := newTestManager(t)
	fake := &fakeADB{}
	m.adbRunner = func(Device) adbctl.Runner { return fake }
	m.devices = []Device{
		{ID: "d-clone1", Name: "clone", State: DeviceRunning, Port: 5560, FreshID: true},
		{ID: "d-plain1", Name: "plain", State: DeviceRunning, Port: 5562},
		{ID: "d-stop01", Name: "stopped", State: DeviceStopped, FreshID: true},
		{ID: "d-boot01", Name: "booting", State: DeviceStarting, PID: 90, Port: 5564, FreshID: true},
	}
	return m, fake
}

// freshFlag reads FreshID of a device, failing the test when it is missing.
func freshFlag(t *testing.T, m *Manager, id string) bool {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	if i < 0 {
		t.Fatalf("no device %s", id)
	}
	return m.devices[i].FreshID
}

func TestAndroidIDFreshOnBoot(t *testing.T) {
	fixedAndroidRandom(t)
	m, fake := androidIDManager(t)
	m.applyFreshAndroidID("d-clone1")
	calls := fake.recorded()
	if len(calls) != 1 {
		t.Fatalf("adb calls = %d, want 1: %q", len(calls), fake.joined())
	}
	if calls[0].serial != "emulator-5560" {
		t.Errorf("serial = %q, want emulator-5560", calls[0].serial)
	}
	line := strings.Join(calls[0].args, " ")
	if !androidIDCall.MatchString(line) {
		t.Errorf("call = %q, want settings put secure android_id with 16 hex characters", line)
	}
	if !strings.Contains(line, "'0102030405060708'") {
		t.Errorf("call = %q, want the ID from the fixed random source", line)
	}
	if freshFlag(t, m, "d-clone1") {
		t.Error("FreshID is still set after the ID was written")
	}
}

func TestAndroidIDNoFlagNoCall(t *testing.T) {
	fixedAndroidRandom(t)
	m, fake := androidIDManager(t)
	m.applyFreshAndroidID("d-plain1")
	m.applyFreshAndroidID("d-stop01")
	m.applyFreshAndroidID("d-missing")
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb calls = %d, want 0: %q", n, fake.joined())
	}
	if !freshFlag(t, m, "d-stop01") {
		t.Error("a stopped clone lost FreshID before it ran")
	}
}

func TestAndroidIDFailureKeepsFlag(t *testing.T) {
	fixedAndroidRandom(t)
	m, fake := androidIDManager(t)
	fake.reply = func([]string) (string, error) { return "", errors.New("device offline") }
	m.applyFreshAndroidID("d-clone1")
	if n := len(fake.recorded()); n != 1 {
		t.Fatalf("adb calls = %d, want 1", n)
	}
	if !freshFlag(t, m, "d-clone1") {
		t.Fatal("FreshID was cleared although the write failed")
	}
	// The next boot retries and succeeds. The fixed reader is used up by the
	// first attempt, so it is made again for the retry.
	fake.reply = nil
	androidIDRandom = bytes.NewReader([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	m.applyFreshAndroidID("d-clone1")
	if n := len(fake.recorded()); n != 2 {
		t.Errorf("adb calls = %d after the retry, want 2", n)
	}
	if freshFlag(t, m, "d-clone1") {
		t.Error("FreshID is still set after the retry succeeded")
	}
}

func TestAndroidIDBadRandomKeepsFlag(t *testing.T) {
	old := androidIDRandom
	androidIDRandom = brokenAndroidRandom{}
	t.Cleanup(func() { androidIDRandom = old })
	m, fake := androidIDManager(t)
	m.applyFreshAndroidID("d-clone1")
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb calls = %d, want 0 when no ID could be made", n)
	}
	if !freshFlag(t, m, "d-clone1") {
		t.Error("FreshID was cleared although no ID was written")
	}
}

func TestAndroidIDFormat(t *testing.T) {
	old := androidIDRandom
	androidIDRandom = rand.Reader
	t.Cleanup(func() { androidIDRandom = old })
	onlyHex := regexp.MustCompile(`^[0-9a-f]{16}$`)
	for i := 0; i < 50; i++ {
		id, err := newAndroidID()
		if err != nil {
			t.Fatalf("newAndroidID: %v", err)
		}
		if !onlyHex.MatchString(id) {
			t.Fatalf("newAndroidID() = %q, want 16 lowercase hex characters", id)
		}
	}
}

func TestAndroidIDMarkRunningWiring(t *testing.T) {
	fixedAndroidRandom(t)
	m, fake := androidIDManager(t)
	m.markRunning("d-boot01", 90)
	if !strings.Contains(fake.joined(), "shell settings put secure android_id '0102030405060708'") {
		t.Errorf("adb calls = %q, want the fresh Android ID set at boot", fake.joined())
	}
	if freshFlag(t, m, "d-boot01") {
		t.Error("FreshID is still set after the boot")
	}
}
