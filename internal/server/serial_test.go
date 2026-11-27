package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var serialFormatRE = regexp.MustCompile(`^DY[A-Z0-9]{10}$`)

// setSerialRandom replaces the random source of newSerial until the test ends.
func setSerialRandom(t *testing.T, r io.Reader) {
	t.Helper()
	old := serialRandom
	serialRandom = r
	t.Cleanup(func() { serialRandom = old })
}

// serialBody is the JSON body of POST /api/device/serial.
func serialBody(id, serial string) string {
	return fmt.Sprintf(`{"id":%q,"serial":%q}`, id, serial)
}

// waitEmulatorArgs waits until the fake emulator has logged a start whose
// arguments contain want.
func waitEmulatorArgs(t *testing.T, ctl, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(ctl, "emulator.args"))
		if strings.Contains(string(b), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no emulator start with %q; the log says: %s", want, b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNewSerialFormatAndUniqueness(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		s, err := newSerial()
		if err != nil {
			t.Fatal(err)
		}
		if !serialFormatRE.MatchString(s) {
			t.Fatalf("serial %q does not match DY plus ten capital letters or digits", s)
		}
		if seen[s] {
			t.Fatalf("serial %q came up twice in 1000 draws", s)
		}
		seen[s] = true
	}
}

func TestNewSerialSkipsBytesThatWouldSkewTheLetters(t *testing.T) {
	// Bytes 252 to 255 are thrown away, so they never show up. Bytes 0 to 9 map
	// to A to J.
	setSerialRandom(t, bytes.NewReader([]byte{252, 253, 254, 255, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9}))
	s, err := newSerial()
	if err != nil {
		t.Fatal(err)
	}
	if want := "DYABCDEFGHIJ"; s != want {
		t.Fatalf("serial = %q, want %q", s, want)
	}
}

func TestFreshSerialSkipsASerialAnotherDeviceHas(t *testing.T) {
	// The first draw is DYAAAAAAAAAA, which a device already has, and the second
	// is DYBBBBBBBBBB. The comparison ignores case.
	input := append(bytes.Repeat([]byte{0}, serialRandLen), bytes.Repeat([]byte{1}, serialRandLen)...)
	for _, taken := range []string{"DYAAAAAAAAAA", "dyaaaaaaaaaa"} {
		setSerialRandom(t, bytes.NewReader(input))
		got, err := freshSerial([]Device{{ID: "d-a", Serial: taken}})
		if err != nil {
			t.Fatal(err)
		}
		if got != "DYBBBBBBBBBB" {
			t.Fatalf("with %s taken, freshSerial = %q, want DYBBBBBBBBBB", taken, got)
		}
	}
}

func TestFreshSerialGivesUpWhenEveryDrawIsTaken(t *testing.T) {
	setSerialRandom(t, bytes.NewReader(bytes.Repeat([]byte{0}, serialRandLen*serialTries)))
	if _, err := freshSerial([]Device{{ID: "d-a", Serial: "DYAAAAAAAAAA"}}); err == nil {
		t.Fatal("freshSerial returned a serial although every draw was taken")
	}
}

func TestCreateGivesEachDeviceItsOwnSerial(t *testing.T) {
	m, _ := newTestServer(t)
	var serials []string
	for _, name := range []string{"pixel-a", "pixel-b", "pixel-c"} {
		d := createViaAPI(t, m, name)
		if !serialFormatRE.MatchString(d.Serial) {
			t.Fatalf("%s: serial %q has the wrong format", name, d.Serial)
		}
		serials = append(serials, d.Serial)
	}
	if serials[0] == serials[1] || serials[1] == serials[2] || serials[0] == serials[2] {
		t.Fatalf("serials are not unique: %v", serials)
	}
	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var list struct {
		Devices []Device `json:"devices"`
	}
	decode(t, rec, &list)
	for i, d := range list.Devices {
		if d.Serial != serials[i] {
			t.Errorf("device list serial = %q, want %q", d.Serial, serials[i])
		}
	}
}

func TestSerialRouteValidation(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "pixel-test")
	for _, tc := range []struct{ name, serial string }{
		{"five characters", "ABCDE"},
		{"21 characters", strings.Repeat("A", 21)},
		{"dash", "DY-12345"},
		{"space", "DY 12345"},
		{"underscore", "DY_12345"},
		{"non-ASCII", "DYé12345"},
	} {
		rec := call(t, m, http.MethodPost, "/api/device/serial", serialBody(d.ID, tc.serial), nil)
		wantStatus(t, rec, http.StatusBadRequest)
		if !strings.Contains(rec.Body.String(), "serial must be 6 to 20 ASCII letters or digits") {
			t.Errorf("%s: body %s", tc.name, rec.Body.String())
		}
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/serial", `{"serial":"ABCDEF"}`, nil), http.StatusBadRequest)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/serial", serialBody("d-nope01", "ABCDEF"), nil), http.StatusNotFound)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/serial", `{"id":`, nil), http.StatusBadRequest)
}

func TestSerialRouteAcceptsValuesRandomAndEmpty(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "pixel-test")
	// The answer embeds Device, which has its own UnmarshalJSON, so the reply is
	// decoded into a plain struct here.
	type reply struct {
		Serial  string `json:"serial"`
		Message string `json:"message"`
	}
	for _, value := range []string{"ABCDEF", "abcdef123456", strings.Repeat("Z", 20)} {
		rec := call(t, m, http.MethodPost, "/api/device/serial", serialBody(d.ID, value), nil)
		wantStatus(t, rec, http.StatusOK)
		var got reply
		decode(t, rec, &got)
		if got.Serial != value || got.Message != "saved; applies at next start" {
			t.Errorf("serial %q: answer %+v", value, got)
		}
	}
	// "" and "random" both give a new random serial in the usual format.
	for _, value := range []string{"", "random"} {
		before, _ := deviceByID(m, d.ID)
		rec := call(t, m, http.MethodPost, "/api/device/serial", serialBody(d.ID, value), nil)
		wantStatus(t, rec, http.StatusOK)
		var got reply
		decode(t, rec, &got)
		if !serialFormatRE.MatchString(got.Serial) {
			t.Errorf("%q: serial %q has the wrong format", value, got.Serial)
		}
		if got.Serial == before.Serial {
			t.Errorf("%q: the old serial %q was kept", value, before.Serial)
		}
	}
}

func TestSerialRefusesAValueAnotherDeviceHas(t *testing.T) {
	m, _ := newTestServer(t)
	a := createViaAPI(t, m, "pixel-a")
	b := createViaAPI(t, m, "pixel-b")
	for _, value := range []string{a.Serial, strings.ToLower(a.Serial)} {
		rec := call(t, m, http.MethodPost, "/api/device/serial", serialBody(b.ID, value), nil)
		wantStatus(t, rec, http.StatusConflict)
	}
	if got, _ := deviceByID(m, b.ID); got.Serial != b.Serial {
		t.Errorf("refused change still altered the serial: %q, was %q", got.Serial, b.Serial)
	}
	// A device may keep its own serial.
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/serial", serialBody(a.ID, a.Serial), nil), http.StatusOK)
}

func TestSerialSetSurvivesWipeAndRestart(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "pixel-test")
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/serial", serialBody(d.ID, "ABCDEF123456"), nil), http.StatusOK)

	// A wipe starts the device again. The serial stays the same.
	rec := call(t, m, http.MethodPost, "/api/device/wipe", fmt.Sprintf(`{"id":%q,"confirm":true}`, d.ID), nil)
	wantStatus(t, rec, http.StatusOK)
	if got, _ := deviceByID(m, d.ID); got.Serial != "ABCDEF123456" {
		t.Fatalf("serial after wipe = %q", got.Serial)
	}

	// A new server reads the same state file and still has the serial.
	m2, err := New(Options{Root: m.root, SDKRoot: m.sdkRoot})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got, _ := deviceByID(m2, d.ID); got.Serial != "ABCDEF123456" {
		t.Fatalf("serial after restart = %q, want ABCDEF123456", got.Serial)
	}
}

func TestSerialSetWorksWhileRunning(t *testing.T) {
	m, _ := opsManager(t)
	rec := call(t, m, http.MethodPost, "/api/device/serial", serialBody("d-run001", "ABCDEF"), nil)
	wantStatus(t, rec, http.StatusOK)
	if got, _ := deviceByID(m, "d-run001"); got.Serial != "ABCDEF" || got.State != DeviceRunning {
		t.Fatalf("running device after the change: %+v", got)
	}
}

func TestOldStateFileGetsASerialAtNextStart(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "old-device")
	// Make the state look like one saved before serials existed.
	m.mu.Lock()
	m.devices[indexOf(m.devices, d.ID)].Serial = ""
	m.mu.Unlock()
	saveForTest(t, m)
	if got, _ := deviceByID(m, d.ID); got.Serial != "" {
		t.Fatalf("serial before the start = %q, want none", got.Serial)
	}

	started := runViaAPI(t, m, d.ID)
	if !serialFormatRE.MatchString(started.Serial) {
		t.Fatalf("serial after the start = %q, want DY plus ten characters", started.Serial)
	}
	waitEmulatorArgs(t, ctl, "-android-serialno "+started.Serial)
	// The serial was saved before the emulator started, so the state file has it.
	b, err := os.ReadFile(m.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), started.Serial) {
		t.Errorf("state.json lacks the new serial %s", started.Serial)
	}
}

func TestLaunchPassesTheSerialFlag(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "pixel-test")
	started := runViaAPI(t, m, d.ID)
	if started.Serial != d.Serial {
		t.Fatalf("start changed the serial: %q, was %q", started.Serial, d.Serial)
	}
	waitEmulatorArgs(t, ctl, "-android-serialno "+d.Serial)
}

func TestSerialRouteNeedsTheAccessToken(t *testing.T) {
	m, _ := newProtected(t)
	found := false
	for _, rt := range m.routeList() {
		if rt.pattern == "POST /api/device/serial" {
			found = true
		}
	}
	if !found {
		t.Fatal("POST /api/device/serial is not in routeList")
	}
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodPost, "/api/device/serial", `{"id":"d-1","serial":"ABCDEF"}`, nil), http.StatusUnauthorized)
}

func TestInfoShowsSavedAndReportedSerial(t *testing.T) {
	m, fake := opsManager(t)
	m.devices[0].Serial = "DYTEST123456"
	fake.reply = func(args []string) (string, error) {
		if strings.Join(args, " ") == "shell getprop ro.serialno" {
			return "EMULATOR37X3X10X0\n", nil
		}
		return "", nil
	}
	rec := call(t, m, http.MethodGet, "/api/device/info?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Serial         string `json:"serial"`
		ReportedSerial string `json:"reportedSerial"`
	}
	decode(t, rec, &got)
	if got.Serial != "DYTEST123456" || got.ReportedSerial != "EMULATOR37X3X10X0" {
		t.Fatalf("info serials = %+v", got)
	}

	// When adb cannot read the property, the reported serial is empty.
	fake.reply = func(args []string) (string, error) {
		if strings.Join(args, " ") == "shell getprop ro.serialno" {
			return "", errors.New("device offline")
		}
		return "", nil
	}
	rec = call(t, m, http.MethodGet, "/api/device/info?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	decode(t, rec, &got)
	if got.ReportedSerial != "" || got.Serial != "DYTEST123456" {
		t.Fatalf("info serials with an unreadable property = %+v", got)
	}
}
