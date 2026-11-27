package adbctl

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// expectOneCall checks that the runner was called once, on serial "S", with
// exactly these args.
func expectOneCall(t *testing.T, r *fakeRunner, args ...string) {
	t.Helper()
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d (%+v), want 1", len(r.calls), r.calls)
	}
	want := fakeCall{serial: "S", args: args}
	if !reflect.DeepEqual(r.calls[0], want) {
		t.Errorf("call = %+v, want %+v", r.calls[0], want)
	}
}

// expectNoCalls checks that a rejected request never reached adb.
func expectNoCalls(t *testing.T, r *fakeRunner) {
	t.Helper()
	if len(r.calls) != 0 {
		t.Errorf("runner called %d times, want 0: %+v", len(r.calls), r.calls)
	}
}

// writeHostFile writes a small regular file at p.
func writeHostFile(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sparseFile makes a file of the given size without writing its bytes.
func sparseFile(t *testing.T, p string, size int64) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":                       "''",
		"com.example.app":        "'com.example.app'",
		"it's":                   `'it'\''s'`,
		"a'; rm -rf /sdcard; '":  `'a'\''; rm -rf /sdcard; '\'''`,
		"/sdcard/x y/$(id)`id`*": "'/sdcard/x y/$(id)`id`*'",
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestShellQuoteRoundTripsThroughSh checks the quoting with a real shell. The
// payloads are harmless: if quoting broke, the worst case is "exit 3".
func TestShellQuoteRoundTripsThroughSh(t *testing.T) {
	inputs := []string{
		"com.example.app",
		"it's",
		"a'; exit 3; '",
		"$(echo hi)",
		`back\slash "quoted" *`,
	}
	for _, in := range inputs {
		out, err := exec.Command("/bin/sh", "-c", "printf '%s' "+shellQuote(in)).Output()
		if err != nil {
			t.Fatalf("sh for %q: %v", in, err)
		}
		if string(out) != in {
			t.Errorf("sh gave %q for input %q", out, in)
		}
	}
}

func TestCheckText(t *testing.T) {
	for _, s := range []string{"a\nb", "a\tb", "a\rb", "a\x00b", "a\x7fb"} {
		if err := checkText("name", s); err == nil {
			t.Errorf("checkText(%q): expected error", s)
		}
	}
	for _, s := range []string{"", "plain name", "unicode é ok"} {
		if err := checkText("name", s); err != nil {
			t.Errorf("checkText(%q): %v", s, err)
		}
	}
}

func TestInstallAPKRunsInstall(t *testing.T) {
	apk := filepath.Join(t.TempDir(), "App.APK")
	writeHostFile(t, apk)
	r := &fakeRunner{reply: fixed("Performing Streamed Install\nSuccess\n", nil)}
	out, err := New(r, "S").InstallAPK(context.Background(), apk)
	if err != nil {
		t.Fatalf("InstallAPK: %v", err)
	}
	if !strings.Contains(out, "Success") {
		t.Errorf("output = %q, want the adb output", out)
	}
	expectOneCall(t, r, "install", "-r", "-g", apk)
}

func TestInstallAPKFailureCarriesOutput(t *testing.T) {
	apk := filepath.Join(t.TempDir(), "app.apk")
	writeHostFile(t, apk)
	r := &fakeRunner{reply: fixed("Failure [INSTALL_FAILED_VERSION_DOWNGRADE]\n", nil)}
	_, err := New(r, "S").InstallAPK(context.Background(), apk)
	if err == nil || !strings.Contains(err.Error(), "INSTALL_FAILED_VERSION_DOWNGRADE") {
		t.Fatalf("err = %v, want one that includes adb's output", err)
	}
}

func TestInstallAPKRunErrorIsReturned(t *testing.T) {
	apk := filepath.Join(t.TempDir(), "app.apk")
	writeHostFile(t, apk)
	r := &fakeRunner{reply: fixed("adb: device offline\n", errors.New("exit status 1"))}
	if _, err := New(r, "S").InstallAPK(context.Background(), apk); err == nil {
		t.Fatal("expected error when adb fails")
	}
}

func TestInstallAPKRejects(t *testing.T) {
	dir := t.TempDir()
	notAPK := filepath.Join(dir, "notes.txt")
	writeHostFile(t, notAPK)
	folder := filepath.Join(dir, "folder.apk")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	newline := filepath.Join(dir, "a\nb.apk")
	writeHostFile(t, newline)
	tooBig := filepath.Join(dir, "big.apk")
	sparseFile(t, tooBig, maxAPKBytes+1)

	cases := map[string]string{
		"wrong extension": notAPK,
		"directory":       folder,
		"newline in name": newline,
		"over 500 MiB":    tooBig,
		"relative path":   "app.apk",
		"missing file":    filepath.Join(dir, "missing.apk"),
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("Success\n", nil)}
			if _, err := New(r, "S").InstallAPK(context.Background(), p); err == nil {
				t.Fatalf("InstallAPK(%q): expected error", p)
			}
			expectNoCalls(t, r)
		})
	}
}

func TestUninstall(t *testing.T) {
	r := &fakeRunner{reply: fixed("Success\n", nil)}
	if err := New(r, "S").Uninstall(context.Background(), "com.example.app"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	expectOneCall(t, r, "uninstall", "com.example.app")
}

func TestUninstallFailure(t *testing.T) {
	r := &fakeRunner{reply: fixed("Failure [DELETE_FAILED_INTERNAL_ERROR]\n", nil)}
	err := New(r, "S").Uninstall(context.Background(), "com.example.app")
	if err == nil || !strings.Contains(err.Error(), "DELETE_FAILED_INTERNAL_ERROR") {
		t.Fatalf("err = %v, want one that includes adb's output", err)
	}
	r = &fakeRunner{reply: fixed("", errors.New("exit status 1"))}
	if err := New(r, "S").Uninstall(context.Background(), "com.example.app"); err == nil {
		t.Fatal("expected error when adb fails")
	}
}

func TestUninstallRejectsBadPackage(t *testing.T) {
	bad := []string{
		"", "com", "1com.example", "-com.example", "com..example", "com.example.",
		"com.example.app; rm -rf /sdcard", "com.example.app\n", "com.exa mple.app", "a'b.c",
	}
	for _, pkg := range bad {
		r := &fakeRunner{reply: fixed("Success\n", nil)}
		if err := New(r, "S").Uninstall(context.Background(), pkg); err == nil {
			t.Errorf("Uninstall(%q): expected error", pkg)
		}
		expectNoCalls(t, r)
	}
}

func TestListPackagesSortedAndDeduplicated(t *testing.T) {
	out := "package:com.b\r\npackage:com.a\npackage:com.a\n\nnoise line\npackage:com.c\n"
	r := &fakeRunner{reply: fixed(out, nil)}
	pkgs, err := New(r, "S").ListPackages(context.Background(), false)
	if err != nil {
		t.Fatalf("ListPackages: %v", err)
	}
	if want := []string{"com.a", "com.b", "com.c"}; !reflect.DeepEqual(pkgs, want) {
		t.Errorf("packages = %q, want %q", pkgs, want)
	}
	expectOneCall(t, r, "shell", "pm", "list", "packages")
}

func TestListPackagesThirdPartyOnly(t *testing.T) {
	r := &fakeRunner{reply: fixed("package:com.example.app\n", nil)}
	if _, err := New(r, "S").ListPackages(context.Background(), true); err != nil {
		t.Fatalf("ListPackages: %v", err)
	}
	expectOneCall(t, r, "shell", "pm", "list", "packages", "-3")
}

func TestListPackagesEmptyAndError(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	pkgs, err := New(r, "S").ListPackages(context.Background(), false)
	if err != nil || len(pkgs) != 0 {
		t.Errorf("empty output: pkgs = %q, err = %v", pkgs, err)
	}
	r = &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if _, err := New(r, "S").ListPackages(context.Background(), false); err == nil {
		t.Error("expected error when adb fails")
	}
}

func TestStartApp(t *testing.T) {
	r := &fakeRunner{reply: fixed("Events injected: 1\n", nil)}
	if err := New(r, "S").StartApp(context.Background(), "com.example.app"); err != nil {
		t.Fatalf("StartApp: %v", err)
	}
	expectOneCall(t, r, "shell", "monkey", "-p", "'com.example.app'",
		"-c", "android.intent.category.LAUNCHER", "1")
}

func TestStartAppFailures(t *testing.T) {
	for _, out := range []string{
		"** No activities found to run, exiting\n",
		"** Error: aborted\n// monkey aborted.\n",
	} {
		r := &fakeRunner{reply: fixed(out, nil)}
		if err := New(r, "S").StartApp(context.Background(), "com.example.app"); err == nil {
			t.Errorf("output %q: expected error", out)
		}
	}
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").StartApp(context.Background(), "com.example.app"); err == nil {
		t.Error("expected error when adb fails")
	}
}

func TestForceStop(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").ForceStop(context.Background(), "com.example.app"); err != nil {
		t.Fatalf("ForceStop: %v", err)
	}
	expectOneCall(t, r, "shell", "am", "force-stop", "'com.example.app'")
}

func TestForceStopRejectsBadPackageAndRunError(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").ForceStop(context.Background(), "com.example.app; reboot"); err == nil {
		t.Error("expected error for bad package")
	}
	expectNoCalls(t, r)

	r = &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").ForceStop(context.Background(), "com.example.app"); err == nil {
		t.Error("expected error when adb fails")
	}
}

func TestOpenURL(t *testing.T) {
	const u = "https://example.com/a?b=1&c=2"
	r := &fakeRunner{reply: fixed("Starting: Intent { act=android.intent.action.VIEW }\n", nil)}
	if err := New(r, "S").OpenURL(context.Background(), u); err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	expectOneCall(t, r, "shell", "am", "start",
		"-a", "android.intent.action.VIEW", "-d", "'"+u+"'")
}

func TestOpenURLInjectionStaysOneArgument(t *testing.T) {
	const u = "https://example.com/'; rm -rf /sdcard; '"
	r := &fakeRunner{reply: fixed("Starting: Intent\n", nil)}
	if err := New(r, "S").OpenURL(context.Background(), u); err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	expectOneCall(t, r, "shell", "am", "start",
		"-a", "android.intent.action.VIEW", "-d", shellQuote(u))
}

func TestOpenURLFailures(t *testing.T) {
	r := &fakeRunner{reply: fixed("Error: Activity not started, unable to resolve Intent\n", nil)}
	if err := New(r, "S").OpenURL(context.Background(), "https://example.com"); err == nil {
		t.Error("expected error when am reports Error")
	}
	r = &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").OpenURL(context.Background(), "https://example.com"); err == nil {
		t.Error("expected error when adb fails")
	}
}

func TestOpenURLRejects(t *testing.T) {
	longURL := "https://e.com/" + strings.Repeat("a", maxURLLength-len("https://e.com/")+1)
	bad := []string{
		"", "file:///sdcard/x", "javascript:alert(1)", "intent://x#Intent;end",
		"content://x", "https://example.com/\n", "https://example.com/\x7f",
		"http://[::1", longURL,
	}
	for _, u := range bad {
		r := &fakeRunner{reply: fixed("Starting\n", nil)}
		if err := New(r, "S").OpenURL(context.Background(), u); err == nil {
			t.Errorf("OpenURL(%q): expected error", u)
		}
		expectNoCalls(t, r)
	}
}

func TestOpenURLAcceptsLengthLimit(t *testing.T) {
	u := "https://e.com/" + strings.Repeat("a", maxURLLength-len("https://e.com/"))
	if len(u) != maxURLLength {
		t.Fatalf("test URL is %d bytes, want %d", len(u), maxURLLength)
	}
	r := &fakeRunner{reply: fixed("Starting\n", nil)}
	if err := New(r, "S").OpenURL(context.Background(), u); err != nil {
		t.Fatalf("URL at the limit rejected: %v", err)
	}
}

// enrollURL is an Android Enterprise enrollment link.
const enrollURL = "https://enterprise.google.com/android/enroll?et=AAAA-token_123"

// amNoHandler is what am prints when no activity can take the intent.
const amNoHandler = "Error type 3\nError: Activity not started, unable to resolve Intent " +
	"{ act=android.intent.action.VIEW dat=https://enterprise.google.com/android/enroll?et=AAAA-token_123 " +
	"pkg=com.google.android.gms }\n"

// expectCallArgs checks the runner's calls, in order, against want.
func expectCallArgs(t *testing.T, r *fakeRunner, want ...[]string) {
	t.Helper()
	if len(r.calls) != len(want) {
		t.Fatalf("calls = %d (%+v), want %d", len(r.calls), r.calls, len(want))
	}
	for i, args := range want {
		if w := (fakeCall{serial: "S", args: args}); !reflect.DeepEqual(r.calls[i], w) {
			t.Errorf("call %d = %+v, want %+v", i, r.calls[i], w)
		}
	}
}

// noHandlerForPackage answers amNoHandler when the intent is restricted to
// Play services, and a normal start otherwise.
func noHandlerForPackage(_ context.Context, args []string) (string, error) {
	if strings.Contains(strings.Join(args, " "), "-p com.google.android.gms") {
		return amNoHandler, nil
	}
	return "Starting: Intent { act=android.intent.action.VIEW }\n", nil
}

func TestOpenURLEnrollmentUsesPackageFirst(t *testing.T) {
	r := &fakeRunner{reply: fixed("Starting: Intent { act=android.intent.action.VIEW pkg=com.google.android.gms }\n", nil)}
	if err := New(r, "S").OpenURL(context.Background(), enrollURL); err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	expectOneCall(t, r, "shell", "am", "start",
		"-a", "android.intent.action.VIEW", "-c", "android.intent.category.BROWSABLE",
		"-p", "com.google.android.gms", "-d", "'"+enrollURL+"'")
}

func TestOpenURLEnrollmentFallsBackToPlainIntent(t *testing.T) {
	r := &fakeRunner{reply: noHandlerForPackage}
	if err := New(r, "S").OpenURL(context.Background(), enrollURL); err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	expectCallArgs(t, r,
		[]string{"shell", "am", "start", "-a", "android.intent.action.VIEW",
			"-c", "android.intent.category.BROWSABLE", "-p", "com.google.android.gms",
			"-d", "'" + enrollURL + "'"},
		[]string{"shell", "am", "start", "-a", "android.intent.action.VIEW",
			"-d", "'" + enrollURL + "'"},
	)
}

func TestOpenURLEnrollmentDoubleFailure(t *testing.T) {
	r := &fakeRunner{reply: fixed(amNoHandler, nil)}
	err := New(r, "S").OpenURL(context.Background(), enrollURL)
	if err == nil {
		t.Fatal("expected error when both intents fail")
	}
	if len(r.calls) != 2 {
		t.Errorf("calls = %d, want 2 (package form, then plain)", len(r.calls))
	}
	for _, want := range []string{"com.google.android.gms", "plain intent", "unable to resolve"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestOpenURLEnrollmentAdbErrorIsNotRetried(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").OpenURL(context.Background(), enrollURL); err == nil {
		t.Fatal("expected error when adb fails")
	}
	if len(r.calls) != 1 {
		t.Errorf("calls = %d, want 1: an adb failure must not start a second attempt", len(r.calls))
	}
}

func TestOpenURLEnrollmentInjectionStaysOneArgument(t *testing.T) {
	const u = "https://enterprise.google.com/android/enroll?et='; rm -rf /sdcard; '"
	r := &fakeRunner{reply: noHandlerForPackage}
	if err := New(r, "S").OpenURL(context.Background(), u); err != nil {
		t.Fatalf("OpenURL: %v", err)
	}
	expectCallArgs(t, r,
		[]string{"shell", "am", "start", "-a", "android.intent.action.VIEW",
			"-c", "android.intent.category.BROWSABLE", "-p", "com.google.android.gms",
			"-d", shellQuote(u)},
		[]string{"shell", "am", "start", "-a", "android.intent.action.VIEW",
			"-d", shellQuote(u)},
	)
}

func TestOpenURLNonEnrollmentUsesPlainIntentOnly(t *testing.T) {
	for _, u := range []string{
		"https://enterprise.google.com/other/page",
		"http://enterprise.google.com/android/enroll?et=x",
		"https://enterprise.google.com.evil.example/android/enroll?et=x",
	} {
		r := &fakeRunner{reply: noHandlerForPackage}
		// The plain intent is answered with a start, so one call is enough.
		if err := New(r, "S").OpenURL(context.Background(), u); err != nil {
			t.Fatalf("OpenURL(%q): %v", u, err)
		}
		expectOneCall(t, r, "shell", "am", "start",
			"-a", "android.intent.action.VIEW", "-d", shellQuote(u))
	}
}

func TestInfoPackageListErrorIsIgnored(t *testing.T) {
	r := &fakeRunner{reply: func(_ context.Context, args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "shell getprop":
			return "[ro.product.model]: [Pixel 8]\n[sys.boot_completed]: [1]\n", nil
		case "shell pm list packages com.google.android.gms":
			return "", errors.New("device offline")
		case "shell dpm list-owners":
			return "Device owner: com.example.mdm\n", nil
		}
		return "", fmt.Errorf("unexpected args %q", args)
	}}
	info, err := New(r, "S").Info(context.Background())
	if err != nil {
		t.Fatalf("a pm error must not fail Info: %v", err)
	}
	if info.GMS {
		t.Error("GMS = true, want false when the package listing fails")
	}
	if info.Model != "Pixel 8" || !info.BootCompleted {
		t.Errorf("getprop fields lost: %+v", info)
	}
	if len(info.Owners) != 1 {
		t.Errorf("Owners = %q, want the dpm line", info.Owners)
	}
}
