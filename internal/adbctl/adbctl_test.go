package adbctl

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// fakeCall is one recorded Runner call.
type fakeCall struct {
	serial string
	args   []string
}

// fakeRunner records every call and answers with reply.
type fakeRunner struct {
	calls []fakeCall
	reply func(ctx context.Context, args []string) (string, error)
}

func (f *fakeRunner) Run(ctx context.Context, serial string, args ...string) (string, error) {
	f.calls = append(f.calls, fakeCall{serial: serial, args: append([]string(nil), args...)})
	return f.reply(ctx, args)
}

// fixed returns a reply that always gives the same answer.
func fixed(out string, err error) func(context.Context, []string) (string, error) {
	return func(context.Context, []string) (string, error) { return out, err }
}

// infoRunner answers the three Info commands and fails on anything else.
func infoRunner(getprop, gms, owners string, ownersErr error) *fakeRunner {
	return &fakeRunner{reply: func(_ context.Context, args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "shell getprop":
			return getprop, nil
		case "shell pm list packages com.google.android.gms":
			return gms, nil
		case "shell dpm list-owners":
			return owners, ownersErr
		}
		return "", fmt.Errorf("unexpected args %q", args)
	}}
}

func TestExecSendsOneShellArgument(t *testing.T) {
	r := &fakeRunner{reply: fixed("1\n__DY_EXIT__0\n", nil)}
	c := New(r, "SER1")

	res, err := c.Exec(context.Background(), "getprop sys.boot_completed", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(r.calls))
	}
	want := fakeCall{serial: "SER1", args: []string{"shell", "(\ngetprop sys.boot_completed\n)\necho __DY_EXIT__$?"}}
	if !reflect.DeepEqual(r.calls[0], want) {
		t.Errorf("call = %+v, want %+v", r.calls[0], want)
	}
	if res.Output != "1\n" || res.ExitCode != 0 || res.TimedOut || res.Truncated {
		t.Errorf("result = %+v", res)
	}
}

func TestWrapCommandExactString(t *testing.T) {
	// `exit` inside the command must end only the subshell, so the outer shell
	// is still there to echo the marker.
	got := wrapCommand("echo before; exit 7")
	want := "(\necho before; exit 7\n)\necho __DY_EXIT__$?"
	if got != want {
		t.Errorf("wrapCommand = %q, want %q", got, want)
	}
}

func TestExecSendsWrappedCommandForExit(t *testing.T) {
	r := &fakeRunner{reply: fixed("before\n__DY_EXIT__7\n", nil)}
	res, err := New(r, "S").Exec(context.Background(), "echo before; exit 7", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(r.calls))
	}
	want := []string{"shell", "(\necho before; exit 7\n)\necho __DY_EXIT__$?"}
	if !reflect.DeepEqual(r.calls[0].args, want) {
		t.Errorf("args = %q, want %q", r.calls[0].args, want)
	}
	if res.Output != "before\n" || res.ExitCode != 7 {
		t.Errorf("result = %+v, want Output %q and ExitCode 7", res, "before\n")
	}
}

func TestExecNonZeroExitIsNotAnError(t *testing.T) {
	c := New(&fakeRunner{reply: fixed("boom\n__DY_EXIT__7\n", nil)}, "S")
	res, err := c.Exec(context.Background(), "false", 0)
	if err != nil {
		t.Fatalf("non-zero remote exit returned error: %v", err)
	}
	if res.ExitCode != 7 || res.Output != "boom\n" {
		t.Errorf("result = %+v, want ExitCode 7 and Output %q", res, "boom\n")
	}
}

func TestExecParsesMarkerWhenRunnerErrors(t *testing.T) {
	c := New(&fakeRunner{reply: fixed("x\n__DY_EXIT__3\n", errors.New("exit status 3"))}, "S")
	res, err := c.Exec(context.Background(), "cmd", 0)
	if err != nil {
		t.Fatalf("marker present but Exec returned error: %v", err)
	}
	if res.ExitCode != 3 || res.Output != "x\n" {
		t.Errorf("result = %+v", res)
	}
}

func TestExecRunnerErrorWithoutMarkerIsError(t *testing.T) {
	c := New(&fakeRunner{reply: fixed("", errors.New("device offline"))}, "S")
	res, err := c.Exec(context.Background(), "cmd", 0)
	if err == nil {
		t.Fatal("expected error")
	}
	if res.ExitCode != -1 || res.TimedOut {
		t.Errorf("result = %+v, want ExitCode -1", res)
	}
}

func TestExecMissingMarkerIsError(t *testing.T) {
	c := New(&fakeRunner{reply: fixed("hello\n", nil)}, "S")
	res, err := c.Exec(context.Background(), "cmd", 0)
	if err == nil {
		t.Fatal("expected error when marker is missing")
	}
	if res.ExitCode != -1 {
		t.Errorf("ExitCode = %d, want -1", res.ExitCode)
	}
}

func TestExecBadMarkerIsError(t *testing.T) {
	c := New(&fakeRunner{reply: fixed("x\n__DY_EXIT__\n", nil)}, "S")
	if _, err := c.Exec(context.Background(), "cmd", 0); err == nil {
		t.Fatal("expected error when no digits follow the marker")
	}
}

func TestExecUsesLastMarker(t *testing.T) {
	c := New(&fakeRunner{reply: fixed("a __DY_EXIT__9 b\n__DY_EXIT__0\n", nil)}, "S")
	res, err := c.Exec(context.Background(), "cmd", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.ExitCode != 0 || res.Output != "a __DY_EXIT__9 b\n" {
		t.Errorf("result = %+v", res)
	}
}

func TestExecTruncatesOutput(t *testing.T) {
	big := strings.Repeat("a", maxOutputBytes+100)
	c := New(&fakeRunner{reply: fixed(big+"__DY_EXIT__5\n", nil)}, "S")
	res, err := c.Exec(context.Background(), "cmd", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if !res.Truncated || len(res.Output) != maxOutputBytes {
		t.Errorf("Truncated = %v, len = %d; want true, %d", res.Truncated, len(res.Output), maxOutputBytes)
	}
	if res.ExitCode != 5 {
		t.Errorf("ExitCode = %d, want 5 (marker must be read before truncation)", res.ExitCode)
	}
}

func TestExecTruncationKeepsRuneBoundary(t *testing.T) {
	// "é" is two bytes, starting at maxOutputBytes-1. A cut at maxOutputBytes
	// would split it, so the output stops one byte earlier.
	s := strings.Repeat("a", maxOutputBytes-1) + "é" + "tail"
	c := New(&fakeRunner{reply: fixed(s+"__DY_EXIT__0\n", nil)}, "S")
	res, err := c.Exec(context.Background(), "cmd", 0)
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if !res.Truncated || len(res.Output) != maxOutputBytes-1 {
		t.Errorf("Truncated = %v, len = %d; want true, %d", res.Truncated, len(res.Output), maxOutputBytes-1)
	}
	if !utf8.ValidString(res.Output) {
		t.Error("truncated output is not valid UTF-8")
	}
}

func TestExecTimeout(t *testing.T) {
	r := &fakeRunner{reply: func(ctx context.Context, _ []string) (string, error) {
		<-ctx.Done()
		return "partial\n", ctx.Err()
	}}
	c := New(r, "S")
	res, err := c.Exec(context.Background(), "sleep 100", 20*time.Millisecond)
	if err != nil {
		t.Fatalf("timeout returned error: %v", err)
	}
	if !res.TimedOut || res.ExitCode != -1 || res.Output != "partial\n" {
		t.Errorf("result = %+v, want TimedOut, ExitCode -1, Output %q", res, "partial\n")
	}
}

func TestExecTimeoutDefaults(t *testing.T) {
	cases := []struct {
		name    string
		timeout time.Duration
		min     time.Duration
		max     time.Duration
	}{
		{"zero means 120s", 0, 119 * time.Second, 120 * time.Second},
		{"negative means 120s", -5 * time.Second, 119 * time.Second, 120 * time.Second},
		{"over max is cut to 1800s", 2 * time.Hour, 1799 * time.Second, 1800 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var deadline time.Time
			r := &fakeRunner{reply: func(ctx context.Context, _ []string) (string, error) {
				deadline, _ = ctx.Deadline()
				return "__DY_EXIT__0\n", nil
			}}
			if _, err := New(r, "S").Exec(context.Background(), "cmd", tc.timeout); err != nil {
				t.Fatalf("Exec: %v", err)
			}
			left := time.Until(deadline)
			if left > tc.max || left < tc.min {
				t.Errorf("time left = %v, want between %v and %v", left, tc.min, tc.max)
			}
		})
	}
}

func TestExecRejectsEmptyCommand(t *testing.T) {
	r := &fakeRunner{reply: fixed("__DY_EXIT__0\n", nil)}
	for _, cmd := range []string{"", "  \n\t "} {
		if _, err := New(r, "S").Exec(context.Background(), cmd, 0); err == nil {
			t.Errorf("command %q: expected error", cmd)
		}
	}
	if len(r.calls) != 0 {
		t.Errorf("runner called %d times for empty commands", len(r.calls))
	}
}

func TestExecRejectsOversizedCommand(t *testing.T) {
	r := &fakeRunner{reply: fixed("__DY_EXIT__0\n", nil)}
	if _, err := New(r, "S").Exec(context.Background(), strings.Repeat("a", maxCommandBytes+1), 0); err == nil {
		t.Fatal("expected error for oversized command")
	}
	if len(r.calls) != 0 {
		t.Errorf("runner called %d times for oversized command", len(r.calls))
	}
}

func TestExecAcceptsCommandAtLimit(t *testing.T) {
	r := &fakeRunner{reply: fixed("__DY_EXIT__0\n", nil)}
	if _, err := New(r, "S").Exec(context.Background(), strings.Repeat("a", maxCommandBytes), 0); err != nil {
		t.Fatalf("command at the limit rejected: %v", err)
	}
}

func TestInfoParsesGetprop(t *testing.T) {
	getprop := "[ro.product.model]: [Pixel 8]\r\n" +
		"[ro.build.version.release]: [15]\n" +
		"[ro.build.version.sdk]: [35]\n" +
		"[ro.product.cpu.abi]: [arm64-v8a]\n" +
		"[ro.product.manufacturer]: [Google]\n" +
		"[sys.boot_completed]: [1]\n" +
		"not a property line\n" +
		"[unrelated.prop]: [x]\n"
	r := infoRunner(getprop, "", "", nil)
	info, err := New(r, "S").Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	want := Info{
		Model:         "Pixel 8",
		Release:       "15",
		SDK:           "35",
		ABI:           "arm64-v8a",
		Manufacturer:  "Google",
		BootCompleted: true,
		Owners:        []string{}, // empty dpm output: an empty slice, not nil
		OwnerList:     []Owner{},
		OwnerSummary:  "Not managed",
	}
	if !reflect.DeepEqual(info, want) {
		t.Errorf("Info = %+v\nwant %+v", info, want)
	}
}

func TestInfoBootCompleted(t *testing.T) {
	cases := map[string]bool{
		"[sys.boot_completed]: [1]\n": true,
		"[sys.boot_completed]: [0]\n": false,
		"[ro.product.model]: [X]\n":   false,
	}
	for getprop, want := range cases {
		info, err := New(infoRunner(getprop, "", "", nil), "S").Info(context.Background())
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if info.BootCompleted != want {
			t.Errorf("getprop %q: BootCompleted = %v, want %v", getprop, info.BootCompleted, want)
		}
	}
}

func TestInfoGMS(t *testing.T) {
	cases := []struct {
		name string
		gms  string
		want bool
	}{
		{"present", "package:com.google.android.gms\n", true},
		{"absent", "", false},
		{"other packages only", "package:com.android.settings\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, err := New(infoRunner("", tc.gms, "", nil), "S").Info(context.Background())
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if info.GMS != tc.want {
				t.Errorf("GMS = %v, want %v", info.GMS, tc.want)
			}
		})
	}
}

func TestInfoOwnersRawLines(t *testing.T) {
	owners := "  Device owner: com.example.mdm\n\n  Profile owner: x\r\n   \n"
	info, err := New(infoRunner("", "", owners, nil), "S").Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	want := []string{"Device owner: com.example.mdm", "Profile owner: x"}
	if !reflect.DeepEqual(info.Owners, want) {
		t.Errorf("Owners = %q, want %q", info.Owners, want)
	}
}

// TestInfoOwnersNoOwners uses the output captured from a real Android 15
// (API 35) emulator with no management. The device has no owner, so Owners
// must be an empty slice, not nil, so that JSON shows [].
func TestInfoOwnersNoOwners(t *testing.T) {
	info, err := New(infoRunner("", "", "no owners\n", nil), "S").Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Owners == nil {
		t.Fatal("Owners is nil, want an empty slice so JSON shows []")
	}
	if len(info.Owners) != 0 {
		t.Errorf("Owners = %q, want empty", info.Owners)
	}
}

// TestInfoOwnersNoOwnersMixed checks that a "no owners" line is dropped
// wherever it sits and whatever its case, and that other lines stay.
func TestInfoOwnersNoOwnersMixed(t *testing.T) {
	owners := "NO Owners\n  Device owner: com.example.mdm  \n"
	info, err := New(infoRunner("", "", owners, nil), "S").Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	want := []string{"Device owner: com.example.mdm"}
	if !reflect.DeepEqual(info.Owners, want) {
		t.Errorf("Owners = %q, want %q", info.Owners, want)
	}
}

// TestInfoOwnersManagedRaw keeps owner lines raw. The two lines are INVENTED
// for this test: the real managed format is unconfirmed, so the test only
// proves that lines other than "no owners" pass through unchanged.
func TestInfoOwnersManagedRaw(t *testing.T) {
	owners := "Device owner: com.example.dpc\nProfile owner (User 10): com.example.work\n"
	info, err := New(infoRunner("", "", owners, nil), "S").Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	want := []string{"Device owner: com.example.dpc", "Profile owner (User 10): com.example.work"}
	if !reflect.DeepEqual(info.Owners, want) {
		t.Errorf("Owners = %q, want %q", info.Owners, want)
	}
}

func TestInfoOwnersErrorIsIgnored(t *testing.T) {
	info, err := New(infoRunner("", "", "", errors.New("dpm: not found")), "S").Info(context.Background())
	if err != nil {
		t.Fatalf("dpm error must not fail Info: %v", err)
	}
	if len(info.Owners) != 0 {
		t.Errorf("Owners = %q, want empty", info.Owners)
	}
}

func TestInfoGetpropErrorIsReturned(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if _, err := New(r, "S").Info(context.Background()); err == nil {
		t.Fatal("expected error when getprop fails")
	}
}
