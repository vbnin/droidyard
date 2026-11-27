package main

import (
	"os"
	"strings"
	"testing"
)

func TestADBPortFromEnvValidation(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		want    int
		wantErr bool
	}{
		{"empty", "", 0, true},
		{"not a number", "abc", 0, true},
		{"privileged", "80", 0, true},
		{"Google's adb port", "5037", 0, true},
		{"out of range", "70000", 0, true},
		{"valid", "5100", 5100, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DROIDYARD_ADB_PORT", tc.value)
			got, err := adbPortFromEnv()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("adbPortFromEnv(%q) = %d, want an error", tc.value, got)
				}
				if !strings.Contains(err.Error(), "DROIDYARD_ADB_PORT") {
					t.Errorf("error %q does not name the variable", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("adbPortFromEnv(%q) = %d, %v; want %d", tc.value, got, err, tc.want)
			}
		})
	}
}

func TestADBPortFromEnvUnsetMeansDefault(t *testing.T) {
	t.Setenv("DROIDYARD_ADB_PORT", "")
	os.Unsetenv("DROIDYARD_ADB_PORT")
	got, err := adbPortFromEnv()
	if err != nil || got != 0 {
		t.Fatalf("unset: adbPortFromEnv() = %d, %v; want 0, nil", got, err)
	}
}

// serve must refuse a bad port before it starts anything. The listen address is
// a free port, not 9001, so a missing check could not reach the live server.
func TestServeRejectsBadADBPortBeforeStarting(t *testing.T) {
	t.Setenv("DROIDYARD_ADB_PORT", "5037")
	_, port, _ := strings.Cut(freePort(t), ":")
	code, _, errOut := runCLI(t, "", "serve", "-listen", "127.0.0.1:"+port, "-root", t.TempDir())
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "DROIDYARD_ADB_PORT") {
		t.Errorf("stderr = %q, want it to name DROIDYARD_ADB_PORT", errOut)
	}
}

// start must fail before it launches serve, so it does not wait out the start
// timeout on a child that exits at once.
func TestStartRefusesBadADBPortBeforeLaunching(t *testing.T) {
	launches := stubLauncher(t, nil)
	t.Setenv("DROIDYARD_ADB_PORT", "80")
	code, _, errOut := runCLI(t, "", "start", "-root", t.TempDir())
	expectCode(t, code, 1, errOut)
	if len(*launches) != 0 {
		t.Errorf("launched a server with a refused adb port")
	}
}
