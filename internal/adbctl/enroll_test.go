package adbctl

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The link and token are fake. The token must never appear in a report or an
// error.
const (
	enrollTestToken = "TESTTOKEN12345678"
	enrollTestLink  = "https://enterprise.google.com/android/enroll?et=" + enrollTestToken
)

// enrollTopLauncher is a `dumpsys activity activities` line for the home
// screen, with no sign-in pane on top.
const enrollTopLauncher = `    topResumedActivity=ActivityRecord{77112233 u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity t2}`

// topActivityGMSSetup is the Play services screen that shows the "Set up your
// work profile" pane, and so the Accept button after Next.
const topActivityGMSSetup = `    topResumedActivity=ActivityRecord{77112238 u10 com.google.android.gms/.setup.WorkProfileSetupActivity t8}`

// enrollLogcatSuccess has the real logcat line shape from 2026-11-25. The
// PULL_AND_APPLY_POLICIES failure must not count as a failed enrollment.
const enrollLogcatSuccess = `11-25 22:32:38.901  5188 10499 I clouddpc: [RemoteLoggerImpl.kt:onSuccess:623] SetupStep: STEP_PULL_AND_APPLY_POLICIES, status: FAILURE
11-25 22:32:39.386  5188 10512 I clouddpc: [RemoteLoggerImpl.kt:onSuccess:623] SetupStep: STEP_ENROLLMENT, status: SUCCESS`

// enrollLogcatFailure is the real line shape for a failed enrollment step.
const enrollLogcatFailure = `11-25 22:32:39.386  5188 10512 I clouddpc: [RemoteLoggerImpl.kt:onFailure:631] SetupStep: STEP_ENROLLMENT, status: FAILURE`

// Node centres on the 1080x2400 screen, from dumpNext and dumpWorkProfile.
const (
	enrollNextX, enrollNextY     = 804, 2190 // Next, bounds [600,2100][1008,2280]
	enrollAcceptX, enrollAcceptY = 540, 2190 // Accept & continue, bounds [72,2100][1008,2280]
)

// enrollFake answers the adb calls the engine makes. The fields hold what the
// device shows now. onTap is called after each tap and may change them.
type enrollFake struct {
	owners  string
	size    string
	density string // `wm density` output
	logcat  string
	top     string
	dump    string
	block   string // a command whose text contains this blocks until ctx ends
	cancel  func()
	onTap   func(f *enrollFake, x, y int)

	// Work checklist. ck is -1 until enrollment succeeds, then the step: 0 Install,
	// 1 Done, 2 Set up, 3 While using the app, 4 Allow all, 5 Back, 6 finished.
	// frozen makes the checklist ignore taps, so it never finishes.
	ck             int
	frozen         bool
	ignoreInstall  int // Install taps on the guided screen that do nothing before one works
	ignoreDone     int // Done taps on the apps screen that do nothing before one works
	grantErr       bool
	enrolledOwners string // owners after enrollment; "" means ownersBYODEnrolled
	signTaps       int    // taps made on the sign-in pane

	// topSeq, when set, gives the top activity of the next dumpsys reads, one per
	// read; the last value stays on top after it runs out. cancel, if set, runs
	// when the last value is read, which stops the run at once.
	topSeq []string
	// opens counts the `am start` calls that open the link. onOpen runs on each
	// one, and reopenErr makes every open after the first fail with an error that
	// quotes the link.
	opens     int
	onOpen    func(f *enrollFake)
	reopenErr bool

	calls  []string
	taps   [][2]int
	grants []string
	keys   []string
}

// checklistTap moves the fake through the work checklist for one tap. It does
// nothing before enrollment succeeds or after the checklist ends.
func (f *enrollFake) checklistTap() {
	if f.frozen {
		return
	}
	switch f.ck {
	case 0:
		if f.ignoreInstall > 0 {
			f.ignoreInstall--
			return
		}
		f.top, f.ck = topActivityAwaitApps, 1
	case 1:
		if f.ignoreDone > 0 {
			f.ignoreDone--
			return
		}
		f.top, f.ck = topActivityGuided, 2
	case 2:
		f.top, f.ck = topActivityGrant, 3
	case 3:
		f.top, f.ck = topActivityManage, 4
	case 4:
		f.ck = 5
	}
}

// finishEnrollment sets the device state after STEP_ENROLLMENT succeeds: the
// work profile exists, and the work checklist opens on top.
func (f *enrollFake) finishEnrollment() {
	f.owners = ownersBYODEnrolled
	if f.enrolledOwners != "" {
		f.owners = f.enrolledOwners
	}
	f.logcat = enrollLogcatSuccess
	f.top = topActivityGuided
	f.dump = ""
	f.ck = 0
}

// Run answers the fake device. Exec wraps each command in a subshell that
// echoes an exit marker, so the command is matched by a substring.
func (f *enrollFake) Run(ctx context.Context, serial string, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if len(args) == 5 && args[0] == "shell" && args[1] == "input" && args[2] == "tap" {
		x, _ := strconv.Atoi(args[3])
		y, _ := strconv.Atoi(args[4])
		f.taps = append(f.taps, [2]int{x, y})
		f.checklistTap()
		if f.onTap != nil {
			f.onTap(f, x, y)
		}
		return "", nil
	}
	if len(args) == 4 && args[0] == "shell" && args[1] == "input" && args[2] == "keyevent" {
		f.keys = append(f.keys, args[3])
		if f.ck == 5 && args[3] == "KEYCODE_BACK" {
			f.top, f.ck = topActivityCompanion, 6
		}
		return "", nil
	}
	if len(args) >= 2 && args[0] == "shell" && args[1] == "am" {
		f.opens++
		if f.onOpen != nil {
			f.onOpen(f)
		}
		if f.reopenErr && f.opens > 1 {
			return "", errors.New("am refused: " + strings.Join(args, " "))
		}
		return "Starting: Intent { act=android.intent.action.VIEW }", nil
	}
	if len(args) != 2 || args[0] != "shell" {
		return "", errors.New("unexpected args: " + strings.Join(args, " "))
	}
	cmd, ok := enrollInner(args[1])
	if !ok {
		return "", errors.New("unexpected shell argument: " + args[1])
	}
	if f.block != "" && strings.Contains(cmd, f.block) {
		if f.cancel != nil {
			f.cancel()
		}
		<-ctx.Done()
		return "", ctx.Err()
	}
	var out string
	switch cmd {
	case "dpm list-owners":
		out = f.owners
	case "wm size":
		out = f.size
	case "wm density":
		out = f.density
	case "logcat -c", enrollCleanCommand:
		out = ""
	case "logcat -d | grep -F STEP_ENROLLMENT":
		out = grepFixed(f.logcat, "STEP_ENROLLMENT", 0)
	case "dumpsys activity activities | grep -m1 topResumedActivity":
		if len(f.topSeq) > 0 {
			f.top, f.topSeq = f.topSeq[0], f.topSeq[1:]
			if len(f.topSeq) == 0 && f.cancel != nil {
				f.cancel()
			}
		}
		out = grepFixed(f.top, "topResumedActivity", 1)
	case "rm -f /sdcard/dy-ui.xml; uiautomator dump /sdcard/dy-ui.xml; cat /sdcard/dy-ui.xml":
		out = f.dump
	default:
		if !strings.HasPrefix(cmd, "pm grant ") {
			return "", errors.New("unexpected command: " + cmd)
		}
		f.grants = append(f.grants, cmd)
		if f.grantErr {
			return "", errors.New("exit status 1: permission refused")
		}
	}
	return out + "\n__DY_EXIT__0\n", nil
}

// enrollInner returns the command inside the subshell wrapper that Exec builds
// around every command: "(\n<command>\n)\necho __DY_EXIT__$?".
func enrollInner(arg string) (string, bool) {
	const head, tail = "(\n", "\n)\necho __DY_EXIT__$?"
	if !strings.HasPrefix(arg, head) || !strings.HasSuffix(arg, tail) {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(arg, head), tail), true
}

// grepFixed emulates grep -F: it keeps the lines that contain s, and at most
// max of them when max is above zero (grep -m).
func grepFixed(text, s string, max int) string {
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, s) {
			keep = append(keep, line)
			if max > 0 && len(keep) == max {
				break
			}
		}
	}
	return strings.Join(keep, "\n")
}

// newEnrollFake starts at the first pane, with the Next button, on a 1080x2400
// screen at 420 dpi (the Pixel 6 layout).
func newEnrollFake() *enrollFake {
	return &enrollFake{
		owners:  ownersNone,
		size:    "Physical size: 1080x2400",
		density: "Physical density: 420",
		top:     enrollTopLauncher,
		dump:    dumpNext,
		ck:      -1,
	}
}

// happyPath moves the fake through the real panes on a 1080x2400 screen.
func happyPath() *enrollFake {
	return happyPathAt("Physical size: 1080x2400")
}

// happyPathAt moves the fake through the real panes: Next, Accept, the sign-in
// pane, then the work checklist. The Next and Accept taps are node centres, so
// they are the same at any size. The sign-in pane takes two taps, Skip and then
// confirm, whatever their coordinates.
func happyPathAt(size string) *enrollFake {
	f := newEnrollFake()
	f.size = size
	f.onTap = func(f *enrollFake, x, y int) {
		switch {
		case x == enrollNextX && y == enrollNextY:
			f.dump = dumpWorkProfile
			f.top = topActivityGMSSetup
		case x == enrollAcceptX && y == enrollAcceptY:
			f.dump = ""
			f.top = topActivityMinuteMaid
		case f.top == topActivityMinuteMaid:
			f.signTaps++
			if f.signTaps == 2 {
				f.finishEnrollment()
			}
		}
	}
	return f
}

// signInForever keeps the sign-in pane on top whatever the device does.
func signInForever(size string) *enrollFake {
	f := newEnrollFake()
	f.size = size
	f.top = topActivityMinuteMaid
	return f
}

// runEnroll calls Enroll with tiny pacing and returns the reports and the error.
func runEnroll(t *testing.T, f *enrollFake, ctx context.Context, timeout time.Duration) ([]string, error) {
	t.Helper()
	return runEnrollOpts(t, f, ctx, EnrollOptions{Timeout: timeout})
}

// runEnrollOpts is runEnroll with the options set by the caller. The poll is
// always 1 ms, and the checklist limit is 5 s unless the caller sets one.
func runEnrollOpts(t *testing.T, f *enrollFake, ctx context.Context, o EnrollOptions) ([]string, error) {
	t.Helper()
	var reports []string
	o.Poll = time.Millisecond
	if o.ChecklistTimeout == 0 {
		o.ChecklistTimeout = 5 * time.Second
	}
	err := New(f, "S").Enroll(ctx, enrollTestLink, func(s string) {
		reports = append(reports, s)
	}, o)
	return reports, err
}

// expectNoToken fails if the token shows up in a report or in the error.
func expectNoToken(t *testing.T, reports []string, err error) {
	t.Helper()
	for _, r := range reports {
		if strings.Contains(r, enrollTestToken) {
			t.Errorf("report %q contains the token", r)
		}
	}
	if err != nil && strings.Contains(err.Error(), enrollTestToken) {
		t.Errorf("error %q contains the token", err)
	}
}

func TestEnrollHappyPathThroughAllPanes(t *testing.T) {
	f := happyPath()
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	wantReports := append([]string{
		"Opened the enrollment link",
		"Set up your work profile: Next",
		"Accepted the work profile terms",
		"Skipped the account sign-in",
		"Enrolled",
	}, checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	// Taps at 1080x2400: Next, Accept, then the reference skip and confirm, then the checklist.
	wantTaps := append([][2]int{{enrollNextX, enrollNextY}, {enrollAcceptX, enrollAcceptY}, {99, 2234}, {885, 1538}}, checklistTapsRef...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v, want %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollOpensTheLinkOnce(t *testing.T) {
	f := happyPath()
	if _, err := runEnroll(t, f, context.Background(), 5*time.Second); err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	opened := 0
	for _, c := range f.calls {
		if strings.Contains(c, "enterprise.google.com") {
			opened++
		}
	}
	if opened == 0 {
		t.Error("the enrollment link was never opened")
	}
}

func TestEnrollSignInRequiredLeavesDeviceAlone(t *testing.T) {
	f := signInForever("Physical size: 1080x2400")
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if !errors.Is(err, ErrSignInRequired) {
		t.Fatalf("err = %v, want ErrSignInRequired", err)
	}
	wantReports := []string{"Opened the enrollment link", "Skipped the account sign-in"}
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	// The skip and confirm run twice, then the engine stops. Nothing else is touched.
	wantTaps := [][2]int{{99, 2234}, {885, 1538}, {99, 2234}, {885, 1538}}
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v, want %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollSignInSecondSequenceSucceeds(t *testing.T) {
	f := signInForever("Physical size: 1080x2400")
	confirms := 0
	f.onTap = func(f *enrollFake, x, y int) {
		if x == 885 && y == 1538 { // the Pixel 6 sign-in confirm
			confirms++
			// The first confirm does nothing. The second one gets through.
			if confirms == 2 {
				f.finishEnrollment()
			}
		}
	}
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	wantReports := append([]string{"Opened the enrollment link", "Skipped the account sign-in", "Enrolled"}, checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	wantTaps := append([][2]int{{99, 2234}, {885, 1538}, {99, 2234}, {885, 1538}}, checklistTapsRef...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v, want %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollScalesSignInTapsToSmallerScreen(t *testing.T) {
	f := signInForever("Physical size: 540x1200")
	f.density = "Physical density: 210" // 411x914 dp, the Pixel 6 size, at half the pixels
	if _, err := runEnroll(t, f, context.Background(), 5*time.Second); !errors.Is(err, ErrSignInRequired) {
		t.Fatalf("err = %v, want ErrSignInRequired", err)
	}
	// The Pixel 6 taps (99,2234) and (885,1538) halved and rounded.
	wantTaps := [][2]int{{50, 1117}, {443, 769}, {50, 1117}, {443, 769}}
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v, want %v", f.taps, wantTaps)
	}
}

func TestEnrollAlreadyEnrolledStopsBeforeAnyTap(t *testing.T) {
	f := newEnrollFake()
	f.owners = ownersBYODEnrolled
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "already enrolled") {
		t.Fatalf("err = %v, want an already enrolled error", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none", f.taps)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "enterprise.google.com") {
			t.Errorf("the link was opened on an enrolled device: %q", c)
		}
	}
	if len(reports) != 0 {
		t.Errorf("reports = %q, want none", reports)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollFailureLogStopsWithError(t *testing.T) {
	f := newEnrollFake()
	f.logcat = enrollLogcatFailure
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	want := "Android Device Policy reported that enrollment failed (STEP_ENROLLMENT)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollTimesOutWithLastStep(t *testing.T) {
	f := newEnrollFake()
	// Not the home screen: a home screen that stays on top re-opens the link
	// (see TestEnrollLauncherReopensStopAtThree).
	f.top = topActivityGMSSetup
	f.dump = "" // no nodes: the engine keeps polling until the limit
	_, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
	want := "enrollment did not finish in 30ms; last step: Opened the enrollment link"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	expectNoToken(t, nil, err)
}

func TestEnrollContextCancelStopsRun(t *testing.T) {
	f := newEnrollFake()
	ctx, cancel := context.WithCancel(context.Background())
	f.block = "dumpsys activity activities"
	f.cancel = cancel
	_, err := runEnroll(t, f, ctx, 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	expectNoToken(t, nil, err)
}

// Top activities of Android Device Policy (clouddpc). Only the error screen
// stops the run; the others are normal steps.
const (
	topActivityADPError        = `    topResumedActivity=ActivityRecord{77112233 u10 com.google.android.apps.work.clouddpc/.ui.preprovisioning.ErrorActivity t9}`
	topActivityADPProvisioning = `    topResumedActivity=ActivityRecord{77112234 u10 com.google.android.apps.work.clouddpc/.ProvisioningOrchestratorActivity t9}`
	topActivityADPGuided       = `    topResumedActivity=ActivityRecord{77112235 u10 com.google.android.apps.work.clouddpc/.GuidedSetupActivity t9}`
	topActivityADPInfoPane     = `    topResumedActivity=ActivityRecord{77112236 u10 com.google.android.apps.work.clouddpc/.base.managedprovisioning.provisioning.ProvisioningActivity t9}`
)

// dumpProvisioningInfo is a `uiautomator dump` of the "Data in your work profile
// is visible to your IT admin" pane. It has a Next button and no "Set up your
// work profile" title, so only the activity tells it apart.
const dumpProvisioningInfo = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy index="0" class="android.widget.FrameLayout" package="com.google.android.apps.work.clouddpc" bounds="[0,0][1080,2400]">
  <node index="0" text="Data in your work profile is visible to your IT admin" resource-id="" class="android.widget.TextView" package="com.google.android.apps.work.clouddpc" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[72,300][1008,420]" />
  <node index="1" text="Next" resource-id="" class="android.widget.Button" package="com.google.android.apps.work.clouddpc" content-desc="" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[600,2100][1008,2280]" />
</hierarchy>`

func TestEnrollADPErrorScreenStopsAfterOnePoll(t *testing.T) {
	f := newEnrollFake()
	f.top = topActivityADPError
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if !errors.Is(err, ErrAdpError) {
		t.Fatalf("err = %v, want ErrAdpError", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none", f.taps)
	}
	polls := 0
	for _, c := range f.calls {
		if strings.Contains(c, "dumpsys activity activities") {
			polls++
		}
		if strings.Contains(c, "uiautomator") {
			t.Errorf("the uiautomator pane step ran on the error screen: %q", c)
		}
	}
	if polls != 1 {
		t.Errorf("top activity read %d times, want 1", polls)
	}
	expectNoToken(t, reports, err)
}

// Retry button centre on the 1080x2400 screen, from dumpRetryError.
const enrollRetryX, enrollRetryY = 804, 1990

// dumpRetryError is a `uiautomator dump` of the Play services error pane that
// shows up right after boot: the title, "Something went wrong" and a Retry
// button, and no Next.
const dumpRetryError = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy index="0" class="android.widget.FrameLayout" package="com.google.android.gms" bounds="[0,0][1080,2400]">
  <node index="0" text="Set up your work profile" resource-id="" class="android.widget.TextView" package="com.google.android.gms" content-desc="" clickable="false" enabled="true" bounds="[72,300][1008,420]" />
  <node index="1" text="Something went wrong" resource-id="" class="android.widget.TextView" package="com.google.android.gms" content-desc="" clickable="false" enabled="true" bounds="[72,900][1008,1000]" />
  <node index="2" text="Retry" resource-id="" class="android.widget.Button" package="com.google.android.gms" content-desc="" clickable="true" enabled="true" bounds="[600,1900][1008,2080]" />
</hierarchy>`

// dumpRetryOnly has a Retry button but no "Something went wrong" text, so it
// must not be tapped.
const dumpRetryOnly = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy index="0" class="android.widget.FrameLayout" package="com.google.android.gms" bounds="[0,0][1080,2400]">
  <node index="0" text="Set up your work profile" resource-id="" class="android.widget.TextView" package="com.google.android.gms" content-desc="" clickable="false" enabled="true" bounds="[72,300][1008,420]" />
  <node index="1" text="Retry" resource-id="" class="android.widget.Button" package="com.google.android.gms" content-desc="" clickable="true" enabled="true" bounds="[600,1900][1008,2080]" />
</hierarchy>`

func TestEnrollRetryTappedOnErrorPaneThenFlowSucceeds(t *testing.T) {
	f := happyPath()
	f.top = topActivityGMSSetup
	f.dump = dumpRetryError
	happy := f.onTap
	f.onTap = func(f *enrollFake, x, y int) {
		if x == enrollRetryX && y == enrollRetryY {
			// Retry resumes the flow: the work profile pane comes back.
			f.dump = dumpWorkProfile
			return
		}
		happy(f, x, y)
	}
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	wantReports := append([]string{
		"Opened the enrollment link",
		"Tapped Retry after an error screen",
		"Accepted the work profile terms",
		"Skipped the account sign-in",
		"Enrolled",
	}, checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	wantTaps := append([][2]int{{enrollRetryX, enrollRetryY}, {enrollAcceptX, enrollAcceptY}, {99, 2234}, {885, 1538}}, checklistTapsRef...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v, want %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollRetryNotTappedWithoutErrorMessage(t *testing.T) {
	f := newEnrollFake()
	f.top = topActivityGMSSetup
	f.dump = dumpRetryOnly
	reports, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "enrollment did not finish") {
		t.Fatalf("err = %v, want the timeout error", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none without the error message", f.taps)
	}
	wantReports := []string{"Opened the enrollment link"}
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollRetryTapsAtMostFiveTimes(t *testing.T) {
	f := newEnrollFake()
	f.top = topActivityGMSSetup
	f.dump = dumpRetryError // the error pane never goes away
	reports, err := runEnroll(t, f, context.Background(), 200*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "enrollment did not finish") {
		t.Fatalf("err = %v, want the timeout error", err)
	}
	if len(f.taps) != enrollRetryMax {
		t.Fatalf("taps = %d, want exactly %d Retry taps", len(f.taps), enrollRetryMax)
	}
	for _, tap := range f.taps {
		if tap != [2]int{enrollRetryX, enrollRetryY} {
			t.Errorf("tap %v, want only Retry at %d,%d", tap, enrollRetryX, enrollRetryY)
		}
	}
	// The run keeps polling after the cap, so the pane is read again on each poll.
	dumps := 0
	for _, c := range f.calls {
		if strings.Contains(c, "uiautomator dump") {
			dumps++
		}
	}
	if dumps <= enrollRetryMax+1 {
		t.Errorf("uiautomator dump read %d times, want more than %d", dumps, enrollRetryMax+1)
	}
	wantReports := []string{"Opened the enrollment link", "Tapped Retry after an error screen"}
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollOtherClouddpcScreensDoNotStopAsError(t *testing.T) {
	cases := []struct {
		name string
		top  string
	}{
		{"ProvisioningOrchestratorActivity", topActivityADPProvisioning},
		{"GuidedSetupActivity", topActivityADPGuided},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newEnrollFake()
			f.top = tc.top
			f.dump = "" // nothing to tap: the run ends at the limit instead
			_, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
			if errors.Is(err, ErrAdpError) {
				t.Fatalf("err = %v, want no ErrAdpError", err)
			}
			if err == nil || !strings.Contains(err.Error(), "enrollment did not finish") {
				t.Fatalf("err = %v, want the timeout error", err)
			}
		})
	}
}

func TestEnrollInfoPaneTapsNextOncePerPoll(t *testing.T) {
	f := newEnrollFake()
	f.top = topActivityADPInfoPane
	f.dump = dumpProvisioningInfo
	// The pane stays up after the first two taps. The third tap moves on to
	// the enrolled state, so the three Next taps come before the checklist.
	f.onTap = func(f *enrollFake, x, y int) {
		if len(f.taps) == 3 {
			f.finishEnrollment()
		}
	}
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	wantReports := append([]string{"Opened the enrollment link", "Work profile info: Next", "Enrolled"}, checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	wantTaps := append([][2]int{{enrollNextX, enrollNextY}, {enrollNextX, enrollNextY}, {enrollNextX, enrollNextY}}, checklistTapsRef...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v, want %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollOrchestratorWithNextIsNotTapped(t *testing.T) {
	f := newEnrollFake()
	f.top = topActivityADPProvisioning
	f.dump = dumpProvisioningInfo
	reports, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "enrollment did not finish") {
		t.Fatalf("err = %v, want the timeout error", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none on ProvisioningOrchestratorActivity", f.taps)
	}
	wantReports := []string{"Opened the enrollment link"}
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollClearsADPBeforeOpeningLink(t *testing.T) {
	f := happyPath()
	if _, err := runEnroll(t, f, context.Background(), 5*time.Second); err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	clean, cleans, open := -1, 0, -1
	for i, c := range f.calls {
		if strings.Contains(c, enrollCleanCommand) {
			cleans++
			if clean < 0 {
				clean = i
			}
		}
		if open < 0 && strings.Contains(c, "enterprise.google.com") {
			open = i
		}
	}
	if cleans != 1 {
		t.Fatalf("clean-up command ran %d times, want 1", cleans)
	}
	if open < 0 {
		t.Fatal("the enrollment link was never opened")
	}
	if clean > open {
		t.Errorf("clean-up ran at call %d, after the link was opened at call %d", clean, open)
	}
}

func TestEnrollRejectsUnknownScreenSize(t *testing.T) {
	f := newEnrollFake()
	f.size = "no size here"
	_, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err == nil {
		t.Fatal("err = nil, want a screen size error")
	}
	for _, c := range f.calls {
		if strings.Contains(c, "enterprise.google.com") {
			t.Errorf("the link was opened without a screen size: %q", c)
		}
	}
}

// dumpChromeFirstRun is a `uiautomator dump` of Chrome's first-run page. Its
// terms button has the same text as the work profile Accept button.
const dumpChromeFirstRun = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy index="0" class="android.widget.FrameLayout" package="com.android.chrome" bounds="[0,0][1080,2400]">
  <node index="0" text="Accept &amp; continue" resource-id="com.android.chrome:id/terms_accept" class="android.widget.Button" package="com.android.chrome" content-desc="" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[72,2100][1008,2280]" />
</hierarchy>`

// topActivityChromeFirstRun is the top activity of Chrome's first-run page.
const topActivityChromeFirstRun = `    topResumedActivity=ActivityRecord{77112239 u0 com.android.chrome/org.chromium.chrome.browser.firstrun.FirstRunActivity t2}`

// ownersADPDeviceOwner is the dpm list-owners output of a fully managed device,
// where Android Device Policy is the device owner.
const ownersADPDeviceOwner = "1 owners:\nUser 0: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,DeviceOwner"

func TestEnrollAcceptIsNotTappedOnChromeFirstRun(t *testing.T) {
	f := newEnrollFake()
	f.top = topActivityChromeFirstRun
	f.dump = dumpChromeFirstRun
	reports, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "enrollment did not finish") {
		t.Fatalf("err = %v, want the timeout error", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none on Chrome's first-run page", f.taps)
	}
	wantReports := []string{"Opened the enrollment link"}
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollAcceptIsTappedOnOwnScreens(t *testing.T) {
	cases := []struct {
		name string
		top  string
	}{
		{"Play services", topActivityGMSSetup},
		{"Android Device Policy", topActivityADPGuided},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newEnrollFake()
			f.top = tc.top
			f.dump = dumpWorkProfile
			reports, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
			if err == nil || !strings.Contains(err.Error(), "enrollment did not finish") {
				t.Fatalf("err = %v, want the timeout error", err)
			}
			if len(f.taps) == 0 {
				t.Fatal("Accept was not tapped on its own screen")
			}
			for _, tap := range f.taps {
				if tap != [2]int{enrollAcceptX, enrollAcceptY} {
					t.Errorf("tap %v, want only Accept at %d,%d", tap, enrollAcceptX, enrollAcceptY)
				}
			}
			expectNoToken(t, reports, err)
		})
	}
}

func TestEnrollFullyManagedDeviceStopsBeforeAnyTap(t *testing.T) {
	f := newEnrollFake()
	f.owners = ownersADPDeviceOwner
	reports, err := runEnroll(t, f, context.Background(), 30*time.Millisecond)
	if !errors.Is(err, ErrAdpFullyManaged) {
		t.Fatalf("err = %v, want ErrAdpFullyManaged", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none", f.taps)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "force-stop") || strings.Contains(c, "enterprise.google.com") {
			t.Errorf("the device was touched before the check: %q", c)
		}
	}
	if len(reports) != 0 {
		t.Errorf("reports = %q, want none", reports)
	}
	expectNoToken(t, reports, err)
}

// Work checklist screens. The clouddpc screens are named as the device reports
// them. The permission dialogs belong to the permission controller.
const (
	topActivityGuided    = `    topResumedActivity=ActivityRecord{77112240 u10 com.google.android.apps.work.clouddpc/.ui.v2.setupexperience.GuidedSetupActivity t9}`
	topActivityAwaitApps = `    topResumedActivity=ActivityRecord{77112241 u10 com.google.android.apps.work.clouddpc/.ui.stepper.AwaitAppsInstallActivity t9}`
	topActivityGrant     = `    topResumedActivity=ActivityRecord{77112242 u10 com.google.android.permissioncontroller/com.android.permissioncontroller.permission.ui.GrantPermissionsActivity t9}`
	topActivityManage    = `    topResumedActivity=ActivityRecord{77112243 u10 com.google.android.permissioncontroller/com.android.permissioncontroller.permission.ui.ManagePermissionsActivity t9}`
	topActivityCompanion = `    topResumedActivity=ActivityRecord{77112244 u10 com.jamf.companion/.MainActivity t9}`
)

// enrollReportsRef are the steps before the checklist, in the happy path.
var enrollReportsRef = []string{
	"Opened the enrollment link",
	"Set up your work profile: Next",
	"Accepted the work profile terms",
	"Skipped the account sign-in",
	"Enrolled",
}

// checklistReports are the checklist steps, in order.
var checklistReports = []string{
	"Work checklist: Install",
	"Installed the work apps",
	"Granted Jamf Companion permissions",
	"Jamf Companion: Set up",
	"Jamf Companion is set up",
}

// checklistTapsRef are the checklist taps on the 1080x2400 screen, in order:
// Install, Done, Set up, While using the app, Allow all the time.
var checklistTapsRef = [][2]int{{197, 989}, {909, 2239}, {197, 1378}, {538, 1475}, {323, 1234}}

// checklistTapsHalf are the same taps on a 540x1200 screen at 210 dpi. That
// screen has the Pixel 6 size in dp, so the taps are the Pixel 6 taps scaled by
// one half and rounded.
var checklistTapsHalf = [][2]int{{99, 495}, {455, 1120}, {99, 689}, {269, 738}, {162, 617}}

// callIndex returns the index of the first call that contains s, or -1.
func callIndex(calls []string, s string) int {
	for i, c := range calls {
		if strings.Contains(c, s) {
			return i
		}
	}
	return -1
}

func TestEnrollChecklistScalesTapsToSmallerScreen(t *testing.T) {
	f := happyPathAt("Physical size: 540x1200")
	f.density = "Physical density: 210"
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	wantReports := append(append([]string{}, enrollReportsRef...), checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	// Next and Accept are node centres, so they do not scale. The sign-in taps
	// and the checklist taps are the Pixel 6 taps halved.
	wantTaps := append([][2]int{{enrollNextX, enrollNextY}, {enrollAcceptX, enrollAcceptY}, {50, 1117}, {443, 769}}, checklistTapsHalf...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v\nwant %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollChecklistGrantsUserFromOwnersBeforeSetUp(t *testing.T) {
	f := happyPath()
	// The profile is user 11 here, so every grant must name user 11.
	f.enrolledOwners = strings.ReplaceAll(ownersBYODEnrolled, "User 10:", "User 11:")
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	var wantGrants []string
	for _, perm := range []string{
		"android.permission.ACCESS_FINE_LOCATION",
		"android.permission.ACCESS_COARSE_LOCATION",
		"android.permission.ACCESS_BACKGROUND_LOCATION",
		"android.permission.POST_NOTIFICATIONS",
	} {
		wantGrants = append(wantGrants, "pm grant --user 11 com.jamf.companion "+perm)
	}
	if !reflect.DeepEqual(f.grants, wantGrants) {
		t.Errorf("grants = %q\nwant %q", f.grants, wantGrants)
	}
	// The grants run after the apps screen (Done) and before Set up.
	done := callIndex(f.calls, "shell input tap 909 2239")
	grant := callIndex(f.calls, "pm grant")
	setUp := callIndex(f.calls, "shell input tap 197 1378")
	if done < 0 || grant <= done || setUp <= grant {
		t.Errorf("call order: Done at %d, first grant at %d, Set up at %d; want Done < grant < Set up", done, grant, setUp)
	}
	// Install is tapped once, in the first phase. The guided screen shows again
	// after the apps screen and must not be tapped for Install.
	installs := 0
	for _, tap := range f.taps {
		if tap == [2]int{197, 989} {
			installs++
		}
	}
	if installs != 1 {
		t.Errorf("Install was tapped %d times, want 1", installs)
	}
	// Back is pressed once, after Allow all the time.
	if !reflect.DeepEqual(f.keys, []string{"KEYCODE_BACK"}) {
		t.Errorf("keys = %q, want one KEYCODE_BACK", f.keys)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollChecklistIgnoresGrantErrors(t *testing.T) {
	f := happyPath()
	f.grantErr = true
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if len(f.grants) != 4 {
		t.Errorf("grants run = %d, want 4 even when each one fails", len(f.grants))
	}
	wantReports := append(append([]string{}, enrollReportsRef...), checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	wantTaps := append([][2]int{{enrollNextX, enrollNextY}, {enrollAcceptX, enrollAcceptY}, {99, 2234}, {885, 1538}}, checklistTapsRef...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v\nwant %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

func TestEnrollChecklistTimeoutIsErrChecklistIncomplete(t *testing.T) {
	f := happyPath()
	f.frozen = true // the checklist ignores every tap, so it never finishes
	reports, err := runEnrollOpts(t, f, context.Background(), EnrollOptions{
		Timeout:          5 * time.Second,
		ChecklistTimeout: 30 * time.Millisecond,
	})
	if !errors.Is(err, ErrChecklistIncomplete) {
		t.Fatalf("err = %v, want ErrChecklistIncomplete", err)
	}
	want := ErrChecklistIncomplete.Error() + " (last step: Work checklist: Install)"
	if err.Error() != want {
		t.Errorf("err = %q\nwant %q", err.Error(), want)
	}
	wantReports := append(append([]string{}, enrollReportsRef...), "Work checklist: Install")
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

// tapCount returns how many of the taps hit the point p.
func tapCount(taps [][2]int, p [2]int) int {
	n := 0
	for _, tap := range taps {
		if tap == p {
			n++
		}
	}
	return n
}

// The Install and Done taps on the 1080x2400 screen, from checklistTapsRef.
var (
	checklistInstallTap = checklistTapsRef[0]
	checklistDoneTap    = checklistTapsRef[1]
)

// TestEnrollChecklistDoneIsTappedUntilItWorks covers a Done tap the apps screen
// ignores. Done must be tapped again on each poll until the screen moves on.
func TestEnrollChecklistDoneIsTappedUntilItWorks(t *testing.T) {
	f := happyPath()
	f.ignoreDone = 3 // the first three Done taps do nothing
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if n := tapCount(f.taps, checklistDoneTap); n != 4 {
		t.Errorf("Done was tapped %d times, want 4 (three ignored, then one that works)", n)
	}
	wantReports := append(append([]string{}, enrollReportsRef...), checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

// TestEnrollChecklistInstallIsTappedUntilItWorks covers an Install tap the
// guided screen ignores. Install must be tapped again on each poll until the
// apps screen shows, and the step is reported once.
func TestEnrollChecklistInstallIsTappedUntilItWorks(t *testing.T) {
	f := happyPath()
	f.ignoreInstall = 2 // the first two Install taps do nothing
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if n := tapCount(f.taps, checklistInstallTap); n != 3 {
		t.Errorf("Install was tapped %d times, want 3 (two ignored, then one that works)", n)
	}
	wantReports := append(append([]string{}, enrollReportsRef...), checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

// TestEnrollChecklistInstallTapsAtMostMaxTimes covers an Install tap that never
// works. Install stops after maxInstallTaps taps, and the flow then times out
// with ErrChecklistIncomplete while polling without tapping.
func TestEnrollChecklistInstallTapsAtMostMaxTimes(t *testing.T) {
	f := happyPath()
	f.ignoreInstall = 1000 // Install never works
	// The limit is long enough for maxInstallTaps polls even on a slow run.
	reports, err := runEnrollOpts(t, f, context.Background(), EnrollOptions{
		Timeout:          5 * time.Second,
		ChecklistTimeout: 300 * time.Millisecond,
	})
	if !errors.Is(err, ErrChecklistIncomplete) {
		t.Fatalf("err = %v, want ErrChecklistIncomplete", err)
	}
	want := ErrChecklistIncomplete.Error() + " (last step: Work checklist: Install)"
	if err.Error() != want {
		t.Errorf("err = %q\nwant %q", err.Error(), want)
	}
	if n := tapCount(f.taps, checklistInstallTap); n != maxInstallTaps {
		t.Errorf("Install was tapped %d times, want %d", n, maxInstallTaps)
	}
	wantReports := append(append([]string{}, enrollReportsRef...), "Work checklist: Install")
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

// TestEnrollEachLayoutTapsItsOwnPoints runs the full flow on each measured
// layout and checks the taps against the numbers in docs/dev/notes/enroll-layouts.md.
// The order is skip, confirm, Install, Done, Set up, While using the app, Allow
// all the time. Pixel 6 and Pixel 8 share one row.
func TestEnrollEachLayoutTapsItsOwnPoints(t *testing.T) {
	rows := []struct {
		name      string
		w, h, dpi int
		taps      [7][2]int
	}{
		{"pixel_6 and pixel_8", 1080, 2400, 420, [7][2]int{{99, 2234}, {885, 1538}, {197, 989}, {909, 2239}, {197, 1378}, {538, 1475}, {323, 1234}}},
		{"medium_phone", 1080, 2340, 420, [7][2]int{{94, 2179}, {890, 1475}, {194, 924}, {909, 2182}, {199, 1326}, {538, 1413}, {328, 1166}}},
		{"pixel_4", 1080, 2280, 440, [7][2]int{{101, 2115}, {879, 1483}, {206, 972}, {898, 2115}, {208, 1389}, {538, 1389}, {387, 1225}}},
		{"small_phone", 720, 1280, 320, [7][2]int{{74, 1160}, {570, 910}, {150, 792}, {590, 1158}, {154, 1134}, {358, 848}, {268, 976}}},
		{"tablet", 1920, 1200, 240, [7][2]int{{535, 600}, {1284, 777}, {1095, 513}, {1330, 960}, {1095, 772}, {958, 714}, {178, 673}}},
		{"pixel_tablet", 2560, 1600, 320, [7][2]int{{712, 798}, {1714, 1034}, {1456, 684}, {1766, 1276}, {1462, 1024}, {1280, 974}, {238, 888}}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			f := happyPathAt(fmt.Sprintf("Physical size: %dx%d", row.w, row.h))
			f.density = fmt.Sprintf("Physical density: %d", row.dpi)
			reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
			if err != nil {
				t.Fatalf("Enroll: %v", err)
			}
			wantTaps := [][2]int{{enrollNextX, enrollNextY}, {enrollAcceptX, enrollAcceptY}}
			wantTaps = append(wantTaps, row.taps[:]...)
			if !reflect.DeepEqual(f.taps, wantTaps) {
				t.Errorf("taps = %v\nwant %v", f.taps, wantTaps)
			}
			expectNoToken(t, reports, err)
		})
	}
}

// TestEnrollUnknownLayoutStopsBeforeAnyTap uses a screen no layout fits: 1000x1000
// at 300 dpi is 533x533 dp. Enroll must stop in the preflight, with no tap, no
// force-stop and no link.
func TestEnrollUnknownLayoutStopsBeforeAnyTap(t *testing.T) {
	f := newEnrollFake()
	f.size = "Physical size: 1000x1000"
	f.density = "Physical density: 300"
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if !errors.Is(err, ErrScreenLayout) {
		t.Fatalf("err = %v, want ErrScreenLayout", err)
	}
	if !strings.Contains(err.Error(), "1000x1000 at 300 dpi") {
		t.Errorf("err = %q, want the size and density in the text", err)
	}
	if len(f.taps) != 0 {
		t.Errorf("taps = %v, want none", f.taps)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "input tap") || strings.Contains(c, "force-stop") ||
			strings.Contains(c, "logcat -c") || strings.Contains(c, "enterprise.google.com") {
			t.Errorf("the device was touched before the layout check: %q", c)
		}
	}
	if len(reports) != 0 {
		t.Errorf("reports = %q, want none", reports)
	}
	expectNoToken(t, reports, err)
}

// enrollReopenStep is the report for a re-open of the link after the home screen
// stayed on top.
const enrollReopenStep = "Opened the enrollment link again (Play services restarted)"

// reopenCount returns how many reports are the re-open step.
func reopenCount(reports []string) int {
	n := 0
	for _, r := range reports {
		if r == enrollReopenStep {
			n++
		}
	}
	return n
}

// TestEnrollLinkOpenedAgainAfterThreeLauncherPolls: the home screen stays on top
// after the first open. The third launcher poll opens the link again, and the
// flow then runs to Enrolled and the checklist.
func TestEnrollLinkOpenedAgainAfterThreeLauncherPolls(t *testing.T) {
	f := happyPath()
	f.dump = "" // the home screen has nothing to tap
	f.onOpen = func(f *enrollFake) {
		// The second open comes after Play services restarted and shows the
		// "Set up your work profile" pane with Next, as on the first open.
		if f.opens == 2 {
			f.top = topActivityGMSSetup
			f.dump = dumpNext
		}
	}
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	if f.opens != 2 {
		t.Errorf("link opened %d times, want 2", f.opens)
	}
	if n := reopenCount(reports); n != 1 {
		t.Errorf("re-open step reported %d times, want 1", n)
	}
	wantReports := append([]string{
		"Opened the enrollment link",
		enrollReopenStep,
		"Set up your work profile: Next",
		"Accepted the work profile terms",
		"Skipped the account sign-in",
		"Enrolled",
	}, checklistReports...)
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q\nwant %q", reports, wantReports)
	}
	wantTaps := append([][2]int{{enrollNextX, enrollNextY}, {enrollAcceptX, enrollAcceptY}, {99, 2234}, {885, 1538}}, checklistTapsRef...)
	if !reflect.DeepEqual(f.taps, wantTaps) {
		t.Errorf("taps = %v\nwant %v", f.taps, wantTaps)
	}
	expectNoToken(t, reports, err)
}

// TestEnrollTwoLauncherPollsDoNotReopen: two home screen polls, then another
// screen. The run ends when the sequence is read out, through its cancel.
func TestEnrollTwoLauncherPollsDoNotReopen(t *testing.T) {
	f := newEnrollFake()
	f.dump = ""
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.cancel = cancel
	f.topSeq = []string{enrollTopLauncher, enrollTopLauncher, topActivityGMSSetup}
	reports, err := runEnroll(t, f, ctx, 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if f.opens != 1 {
		t.Errorf("link opened %d times, want 1: two home screen polls must not re-open it", f.opens)
	}
	wantReports := []string{"Opened the enrollment link"}
	if !reflect.DeepEqual(reports, wantReports) {
		t.Errorf("reports = %q, want %q", reports, wantReports)
	}
	expectNoToken(t, reports, err)
}

// TestEnrollLauncherReopensStopAtThree: four episodes of three home screen
// polls, each followed by another screen. Three episodes re-open the link. The
// fourth is kept on polling.
func TestEnrollLauncherReopensStopAtThree(t *testing.T) {
	episode := []string{enrollTopLauncher, enrollTopLauncher, enrollTopLauncher, topActivityGMSSetup}
	var seq []string
	for i := 0; i < 4; i++ {
		seq = append(seq, episode...)
	}
	f := newEnrollFake()
	f.dump = ""
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.cancel = cancel
	f.topSeq = seq
	reports, err := runEnroll(t, f, ctx, 5*time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	// One open, then three re-opens. The fourth episode does not re-open.
	if f.opens != 4 {
		t.Errorf("link opened %d times, want 4 (once, then 3 re-opens)", f.opens)
	}
	if n := reopenCount(reports); n != 1 {
		t.Errorf("re-open step reported %d times, want 1", n)
	}
	expectNoToken(t, reports, err)
}

// TestEnrollReopenErrorHidesLink: the re-open fails. The error names the link
// as <link>, and the token is not in it.
func TestEnrollReopenErrorHidesLink(t *testing.T) {
	f := newEnrollFake()
	f.dump = ""
	f.reopenErr = true
	f.topSeq = []string{enrollTopLauncher, enrollTopLauncher, enrollTopLauncher}
	reports, err := runEnroll(t, f, context.Background(), 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "<link>") {
		t.Fatalf("err = %v, want the failed re-open with the link shown as <link>", err)
	}
	if f.opens != 2 {
		t.Errorf("link opened %d times, want 2", f.opens)
	}
	expectNoToken(t, reports, err)
}

// setEnrollRetryDelay sets enrollRetryDelay for one test and restores it.
func setEnrollRetryDelay(t *testing.T, d time.Duration) {
	t.Helper()
	old := enrollRetryDelay
	enrollRetryDelay = d
	t.Cleanup(func() { enrollRetryDelay = old })
}

// adbDroppedErr is the text adb gives when the device vanishes for a moment.
const adbDroppedErr = "adb: device emulator-5554 not found"

func TestEnrollExecRetriesDroppedDevice(t *testing.T) {
	setEnrollRetryDelay(t, 3*time.Millisecond)
	calls := 0
	r := &fakeRunner{reply: func(_ context.Context, args []string) (string, error) {
		calls++
		if calls <= 2 {
			return "", errors.New(adbDroppedErr)
		}
		return "1\n__DY_EXIT__0\n", nil
	}}
	c := New(r, "emulator-5554")

	out, err := c.enrollExec(context.Background(), "wm size")
	if err != nil {
		t.Fatalf("enrollExec: %v", err)
	}
	if strings.TrimSpace(out) != "1" {
		t.Errorf("output = %q, want 1", out)
	}
	if calls != 3 {
		t.Errorf("adb calls = %d, want 3 (two drops, then success)", calls)
	}
}

func TestEnrollExecGivesUpWhenDeviceStaysGone(t *testing.T) {
	setEnrollRetryDelay(t, 3*time.Millisecond)
	calls := 0
	r := &fakeRunner{reply: func(context.Context, []string) (string, error) {
		calls++
		return "", errors.New(adbDroppedErr)
	}}
	c := New(r, "emulator-5554")

	_, err := c.enrollExec(context.Background(), "wm size")
	if err == nil {
		t.Fatal("enrollExec returned no error, want the lost connection")
	}
	if !strings.HasPrefix(err.Error(), "adbctl: enroll: lost the adb connection to the device") {
		t.Errorf("err = %q, want the lost connection prefix", err)
	}
	if !strings.Contains(err.Error(), "wm size") || !strings.Contains(err.Error(), "not found") {
		t.Errorf("err = %q, want the command and the last adb error", err)
	}
	if calls != enrollAdbAttempts {
		t.Errorf("adb calls = %d, want %d", calls, enrollAdbAttempts)
	}
}

func TestEnrollExecOtherErrorIsNotRetried(t *testing.T) {
	setEnrollRetryDelay(t, 3*time.Millisecond)
	calls := 0
	r := &fakeRunner{reply: func(context.Context, []string) (string, error) {
		calls++
		return "", errors.New("adb: permission denied")
	}}
	c := New(r, "emulator-5554")

	_, err := c.enrollExec(context.Background(), "wm size")
	if err == nil {
		t.Fatal("enrollExec returned no error")
	}
	if strings.Contains(err.Error(), "lost the adb connection") {
		t.Errorf("err = %q, a non-retryable error must not say the connection was lost", err)
	}
	if calls != 1 {
		t.Errorf("adb calls = %d, want 1", calls)
	}
}
