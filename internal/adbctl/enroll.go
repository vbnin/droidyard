package adbctl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrSignInRequired is returned when the tenant asks for a managed Google
// account sign-in that the engine does not skip. The device is left as it is.
var ErrSignInRequired = errors.New("this tenant needs a managed Google account sign-in; finish it on the device")

// ErrAdpError is returned when Android Device Policy shows its own error screen
// during enrollment, most often "No network connection". Enroll stops at once.
var ErrAdpError = errors.New("Android Device Policy stopped on an error screen (often 'No network connection'); turn on IPv4 relay in the device's Enrollment window and try again")

// ErrAdpFullyManaged is returned when Android Device Policy is the device owner.
// That is a fully managed device, and enrollment here is for work profiles.
// Enroll stops before any tap or force-stop.
var ErrAdpFullyManaged = errors.New("this device is fully managed by Android Device Policy; enrollment here is for work profiles")

// ErrScreenLayout is returned when no measured tap layout fits the screen size
// and density. Enroll stops before any tap or force-stop.
var ErrScreenLayout = errors.New("no tap layout is known for this screen size; use a supported hardware profile (Pixel 4, 6, 8, Medium Phone, Small Phone, Tablet, Pixel Tablet) or finish the setup on the device")

// ErrChecklistIncomplete is returned when enrollment succeeded but the work
// checklist after it did not finish in time. The work profile is set up; the
// rest of the checklist is left to the user.
var ErrChecklistIncomplete = errors.New("enrolled, but the work checklist did not finish; finish it on the device")

// EnrollOptions sets the pace and the limits of Enroll. Zero values mean the
// defaults: a poll every 2 s, a 10 minute limit for enrollment and a 5 minute
// limit for the work checklist that follows it.
type EnrollOptions struct {
	Poll             time.Duration
	Timeout          time.Duration
	ChecklistTimeout time.Duration
}

const (
	defaultEnrollPoll       = 2 * time.Second
	defaultEnrollTimeout    = 10 * time.Minute
	defaultChecklistTimeout = 5 * time.Minute
	enrollCommandTimeout    = 30 * time.Second
	enrollTopCommand        = "dumpsys activity activities | grep -m1 topResumedActivity"
	enrollDumpPath          = "/sdcard/dy-ui.xml"
	companionPackage        = "com.jamf.companion"
	companionPrefix         = companionPackage + "/"
	permissionControllerPkg = "com.google.android.permissioncontroller/"
	checklistGuidedActivity = adpPackage + "/.ui.v2.setupexperience.GuidedSetupActivity"
	checklistAwaitActivity  = adpPackage + "/.ui.stepper.AwaitAppsInstallActivity"
	checklistGrantSuffix    = "GrantPermissionsActivity"
	checklistManageSuffix   = "ManagePermissionsActivity"
	// enrollSignInPolls is how many polls the sign-in pane may stay on top
	// after the confirm tap before Enroll gives up.
	enrollSignInPolls = 3
	// enrollCleanCommand clears the Android Device Policy task left by a previous
	// attempt and goes to the home screen. Its result is ignored.
	enrollCleanCommand = "am force-stop com.google.android.apps.work.clouddpc; input keyevent KEYCODE_HOME"
	// enrollLauncherPolls is how many polls in a row the home screen may be on
	// top after the link was opened before the link is opened again. Play
	// services can restart itself during its download step and drop the flow to
	// the launcher.
	enrollLauncherPolls = 3
	// enrollMaxReopens caps how many times one Enroll run opens the link again.
	enrollMaxReopens = 3
	// enrollLauncherName is part of the home screen's activity name, for example
	// com.google.android.apps.nexuslauncher/.NexusLauncherActivity.
	enrollLauncherName = "Launcher"
	// enrollRetryMax caps the Retry taps in one Enroll run. Play services shows
	// "Something went wrong" right after boot, and Retry resumes the flow.
	enrollRetryMax = 5
	// enrollErrorText and enrollRetryText are the message and the button of that
	// Play services error pane.
	enrollErrorText = "Something went wrong"
	enrollRetryText = "Retry"
	// enrollAdbAttempts is how many times enrollExec runs one command when adb
	// drops the device for a moment ("device not found" and similar).
	enrollAdbAttempts = 5
)

// enrollRetryDelay is the wait between two enrollExec attempts. Tests set it to
// a few milliseconds.
var enrollRetryDelay = 2 * time.Second

// point is a tap position in device pixels, as adb input tap takes it.
type point struct{ X, Y int }

// enrollLayout holds the blind tap positions for one screen size and density.
// W and H are device pixels; Dpi is the density from `wm density`. The points
// are measured in docs/dev/notes/enroll-layouts.md.
type enrollLayout struct {
	W, H, Dpi                                    int
	SignInSkip, SignInConfirm                    point
	Install, Done, SetUp, PermWhile, PermAllTime point
}

// enrollLayouts are the measured layouts, one per hardware profile. Pixel 6 and
// Pixel 8 share a row. Screens that are not listed are matched by layoutFor.
var enrollLayouts = []enrollLayout{
	{W: 1080, H: 2400, Dpi: 420,
		SignInSkip: point{99, 2234}, SignInConfirm: point{885, 1538},
		Install: point{197, 989}, Done: point{909, 2239}, SetUp: point{197, 1378},
		PermWhile: point{538, 1475}, PermAllTime: point{323, 1234}},
	{W: 1080, H: 2340, Dpi: 420, // medium_phone
		SignInSkip: point{94, 2179}, SignInConfirm: point{890, 1475},
		Install: point{194, 924}, Done: point{909, 2182}, SetUp: point{199, 1326},
		PermWhile: point{538, 1413}, PermAllTime: point{328, 1166}},
	{W: 1080, H: 2280, Dpi: 440, // pixel_4
		SignInSkip: point{101, 2115}, SignInConfirm: point{879, 1483},
		Install: point{206, 972}, Done: point{898, 2115}, SetUp: point{208, 1389},
		PermWhile: point{538, 1389}, PermAllTime: point{387, 1225}},
	{W: 720, H: 1280, Dpi: 320, // small_phone
		SignInSkip: point{74, 1160}, SignInConfirm: point{570, 910},
		Install: point{150, 792}, Done: point{590, 1158}, SetUp: point{154, 1134},
		PermWhile: point{358, 848}, PermAllTime: point{268, 976}},
	{W: 1920, H: 1200, Dpi: 240, // tablet, landscape
		SignInSkip: point{535, 600}, SignInConfirm: point{1284, 777},
		Install: point{1095, 513}, Done: point{1330, 960}, SetUp: point{1095, 772},
		PermWhile: point{958, 714}, PermAllTime: point{178, 673}},
	{W: 2560, H: 1600, Dpi: 320, // pixel_tablet, landscape
		SignInSkip: point{712, 798}, SignInConfirm: point{1714, 1034},
		Install: point{1456, 684}, Done: point{1766, 1276}, SetUp: point{1462, 1024},
		PermWhile: point{1280, 974}, PermAllTime: point{238, 888}},
}

// companionPermissions are granted to Jamf Companion before its Set up tap.
// Each grant is run once per attempt, and an error from it is ignored.
var companionPermissions = []string{
	"android.permission.ACCESS_FINE_LOCATION",
	"android.permission.ACCESS_COARSE_LOCATION",
	"android.permission.ACCESS_BACKGROUND_LOCATION",
	"android.permission.POST_NOTIFICATIONS",
}

// Phases of the work checklist. They only move forward: Install is tapped in
// checklistInstall, and the apps screen moves the run to checklistSetUp, which
// never goes back.
const (
	checklistInstall = iota
	checklistSetUp
)

// maxInstallTaps caps the Install taps on the guided screen. The screen may
// ignore a tap, so Install is tapped again on each poll while it stays on top.
const maxInstallTaps = 10

// checklistState tracks the work checklist between polls.
type checklistState struct {
	phase       int
	installTaps int  // Install taps made in checklistInstall, at most maxInstallTaps
	granted     bool // the Jamf Companion grants ran for this attempt
}

// enrollReport sends each step to report once, in order. last is the most
// recent step, which a timeout error names.
type enrollReport struct {
	report func(string)
	seen   map[string]bool
	last   string
}

func (r *enrollReport) step(s string) {
	r.last = s
	if !r.seen[s] {
		r.seen[s] = true
		r.report(s)
	}
}

// Phases of the sign-in skip. The skip tap comes first, then the confirm tap.
const (
	signInNone = iota
	signInSkipTapped
	signInConfirmed
)

// enrollSignIn tracks the sign-in pane between polls. retried is set once the
// skip and confirm sequence has been run a second time.
type enrollSignIn struct {
	phase      int
	stillPolls int
	retried    bool
}

// Enroll drives the Google Play enrollment link on the device until Android
// Device Policy reports that the work profile is set up. Each poll reads the
// owners and the logcat, then the top activity, then the uiautomator dump. The
// sign-in pane is a WebView that uiautomator cannot read, so it is handled with
// reference taps. If that pane stays on top, the skip and confirm are run once
// more before ErrSignInRequired. Before the link is opened, Android Device
// Policy is force-stopped and HOME is sent (enrollCleanCommand), so an error
// screen left by a previous attempt is not on top at once. report gets each
// step once, in order. The link is never passed to report, and it is redacted
// from any error from opening it. A screen that is not phone shaped stops the run
// before any tap (ErrScreenLayout). If the home screen is on top for
// enrollLauncherPolls polls in a row after the link was opened, Play services has
// restarted, so the link is opened again, at most enrollMaxReopens times. Once
// enrollment succeeds, enrollChecklist runs the work checklist, and Enroll
// returns nil when Jamf Companion is set up.
func (c *Client) Enroll(ctx context.Context, link string, report func(step string), o EnrollOptions) error {
	if report == nil {
		report = func(string) {}
	}
	poll := o.Poll
	if poll <= 0 {
		poll = defaultEnrollPoll
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = defaultEnrollTimeout
	}
	checklistTimeout := o.ChecklistTimeout
	if checklistTimeout <= 0 {
		checklistTimeout = defaultChecklistTimeout
	}

	owners, err := c.enrollOwners(ctx)
	if err != nil {
		return err
	}
	if adpEnrolled(owners) {
		return errors.New("already enrolled: Android Device Policy already manages this device's work profile")
	}
	if adpDeviceOwner(owners) {
		return ErrAdpFullyManaged
	}
	size, err := c.enrollExec(ctx, "wm size")
	if err != nil {
		return err
	}
	w, h, err := parseScreenSize(size)
	if err != nil {
		return err
	}
	density, err := c.enrollExec(ctx, "wm density")
	if err != nil {
		return err
	}
	dpi, err := parseScreenDensity(density)
	if err != nil {
		return err
	}
	lay, ok := layoutFor(w, h, dpi)
	if !ok {
		return fmt.Errorf("%w (screen %dx%d at %d dpi)", ErrScreenLayout, w, h, dpi)
	}
	if _, err := c.enrollExec(ctx, "logcat -c"); err != nil {
		return err
	}
	// A failure here is not an error: the app may be absent, or already stopped.
	_, _ = c.Exec(ctx, enrollCleanCommand, enrollCommandTimeout)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("adbctl: enroll: %w", err)
	}
	if err := c.openEnrollLink(ctx, link); err != nil {
		return err
	}

	rep := &enrollReport{report: report, seen: map[string]bool{}}
	rep.step("Opened the enrollment link")

	deadline := time.Now().Add(timeout)
	var signIn enrollSignIn
	launcherPolls, reopens := 0, 0
	retries := 0
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("adbctl: enroll: %w", err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("enrollment did not finish in %s; last step: %s", timeout, rep.last)
		}

		owners, err := c.enrollOwners(ctx)
		if err != nil {
			return err
		}
		// Only the STEP_ENROLLMENT lines are read, so the output stays small.
		result, err := c.enrollExec(ctx, "logcat -d | grep -F STEP_ENROLLMENT")
		if err != nil {
			return err
		}
		success, failure := enrollmentResult(result)
		if success && adpEnrolled(owners) {
			rep.step("Enrolled")
			user, _ := adpProfileUser(owners) // adpEnrolled guarantees an owner
			return c.enrollChecklist(ctx, lay, user, rep, poll, checklistTimeout)
		}
		if failure {
			return errors.New("Android Device Policy reported that enrollment failed (STEP_ENROLLMENT)")
		}

		// grep -m1 keeps the one line that parseTopActivity reads.
		top, err := c.enrollExec(ctx, enrollTopCommand)
		if err != nil {
			return err
		}
		activity := parseTopActivity(top)
		if isADPErrorScreen(activity) {
			return ErrAdpError
		}
		// Only consecutive home screen polls count. Any other activity resets them.
		if strings.Contains(activity, enrollLauncherName) {
			launcherPolls++
			if launcherPolls >= enrollLauncherPolls && reopens < enrollMaxReopens {
				if err := c.openEnrollLink(ctx, link); err != nil {
					return err
				}
				reopens++
				launcherPolls = 0
				rep.step("Opened the enrollment link again (Play services restarted)")
			}
		} else {
			launcherPolls = 0
		}
		if strings.Contains(activity, "MinuteMaidActivity") {
			switch signIn.phase {
			case signInNone:
				if err := c.Tap(ctx, lay.SignInSkip.X, lay.SignInSkip.Y); err != nil {
					return fmt.Errorf("adbctl: enroll: tap Skip: %w", err)
				}
				signIn.phase = signInSkipTapped
			case signInSkipTapped:
				if err := c.Tap(ctx, lay.SignInConfirm.X, lay.SignInConfirm.Y); err != nil {
					return fmt.Errorf("adbctl: enroll: tap Skip confirm: %w", err)
				}
				signIn.phase = signInConfirmed
				rep.step("Skipped the account sign-in")
			case signInConfirmed:
				signIn.stillPolls++
				if signIn.stillPolls >= enrollSignInPolls {
					if signIn.retried {
						return ErrSignInRequired
					}
					// Run the skip and confirm sequence once more from the start.
					signIn.retried = true
					signIn.phase = signInNone
					signIn.stillPolls = 0
				}
			}
		} else {
			signIn.stillPolls = 0
			if err := c.enrollPanes(ctx, activity, rep.step, &retries); err != nil {
				return err
			}
		}

		if err := enrollSleep(ctx, poll); err != nil {
			return fmt.Errorf("adbctl: enroll: %w", err)
		}
	}
}

// enrollChecklist runs the work checklist after enrollment succeeded. It polls
// the top activity at the same pace and returns nil once Jamf Companion is on
// top. The limit counts from the moment enrollment succeeded. A timeout returns
// ErrChecklistIncomplete with the last step, and the work profile stays set up.
func (c *Client) enrollChecklist(ctx context.Context, lay enrollLayout, user int, rep *enrollReport, poll, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	var cl checklistState
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("adbctl: enroll: %w", err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w (last step: %s)", ErrChecklistIncomplete, rep.last)
		}
		top, err := c.enrollExec(ctx, enrollTopCommand)
		if err != nil {
			return err
		}
		done, err := c.checklistStep(ctx, parseTopActivity(top), user, lay, &cl, rep)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if err := enrollSleep(ctx, poll); err != nil {
			return fmt.Errorf("adbctl: enroll: %w", err)
		}
	}
}

// checklistStep acts on one top activity of the work checklist. It returns true
// when Jamf Companion is set up. The screens are the clouddpc guided setup and
// apps install, the two permission dialogs, and then Jamf Companion. Phases
// only move forward. On the guided screen in checklistInstall, Install is
// tapped on each poll while the screen stays on top, up to maxInstallTaps. On
// the apps screen, Done is tapped on each poll while it stays on top, in any
// phase, because a tap can be missed. The first Done tap moves the phase on.
func (c *Client) checklistStep(ctx context.Context, activity string, user int, lay enrollLayout, cl *checklistState, rep *enrollReport) (bool, error) {
	switch {
	case strings.HasPrefix(activity, companionPrefix):
		rep.step("Jamf Companion is set up")
		return true, nil

	case activity == checklistGuidedActivity:
		if cl.phase == checklistInstall {
			if cl.installTaps >= maxInstallTaps {
				return false, nil
			}
			if err := c.Tap(ctx, lay.Install.X, lay.Install.Y); err != nil {
				return false, fmt.Errorf("adbctl: enroll: tap Install: %w", err)
			}
			if cl.installTaps == 0 {
				rep.step("Work checklist: Install")
			}
			cl.installTaps++
			return false, nil
		}
		if !cl.granted {
			if err := c.grantCompanionPermissions(ctx, user); err != nil {
				return false, err
			}
			cl.granted = true
			rep.step("Granted Jamf Companion permissions")
		}
		if err := c.Tap(ctx, lay.SetUp.X, lay.SetUp.Y); err != nil {
			return false, fmt.Errorf("adbctl: enroll: tap Set up: %w", err)
		}
		rep.step("Jamf Companion: Set up")
		return false, nil

	case activity == checklistAwaitActivity:
		if err := c.Tap(ctx, lay.Done.X, lay.Done.Y); err != nil {
			return false, fmt.Errorf("adbctl: enroll: tap Done: %w", err)
		}
		if cl.phase == checklistInstall {
			cl.phase = checklistSetUp
			rep.step("Installed the work apps")
		}
		return false, nil

	case isPermissionDialog(activity, checklistGrantSuffix):
		if err := c.Tap(ctx, lay.PermWhile.X, lay.PermWhile.Y); err != nil {
			return false, fmt.Errorf("adbctl: enroll: tap While using the app: %w", err)
		}
		return false, nil

	case isPermissionDialog(activity, checklistManageSuffix):
		if err := c.Tap(ctx, lay.PermAllTime.X, lay.PermAllTime.Y); err != nil {
			return false, fmt.Errorf("adbctl: enroll: tap Allow all the time: %w", err)
		}
		if err := c.Key(ctx, "KEYCODE_BACK"); err != nil {
			return false, fmt.Errorf("adbctl: enroll: back from permissions: %w", err)
		}
		return false, nil
	}
	return false, nil
}

// grantCompanionPermissions runs pm grant for each Jamf Companion permission,
// for the given user. An error from one grant is ignored, because the grant may
// be refused or already given. Only a cancelled context stops it.
func (c *Client) grantCompanionPermissions(ctx context.Context, user int) error {
	for _, perm := range companionPermissions {
		cmd := fmt.Sprintf("pm grant --user %d %s %s", user, companionPackage, perm)
		_, _ = c.Exec(ctx, cmd, enrollCommandTimeout)
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("adbctl: enroll: %w", err)
		}
	}
	return nil
}

// isPermissionDialog reports whether activity is a permission dialog of the
// permission controller whose class name ends with suffix.
func isPermissionDialog(activity, suffix string) bool {
	return strings.HasPrefix(activity, permissionControllerPkg) && strings.HasSuffix(activity, suffix)
}

// adpProfileUser returns the user of the Android Device Policy profile owner or
// managed profile owner. ok is false when there is none.
func adpProfileUser(owners []Owner) (user int, ok bool) {
	for _, o := range owners {
		if ownerPackage(o.Component) != adpPackage {
			continue
		}
		if o.Kind == kindProfileOwner || o.Kind == kindManagedProfileOwner {
			return o.User, true
		}
	}
	return 0, false
}

// isADPInfoPane reports whether the top activity is Android Device Policy's
// "Data in your work profile is visible to your IT admin" pane. That pane is
// ProvisioningActivity; ProvisioningOrchestratorActivity does not match.
func isADPInfoPane(activity string) bool {
	return strings.HasSuffix(activity, ".provisioning.ProvisioningActivity")
}

// isADPErrorScreen reports whether the top activity is the error screen of the
// Android Device Policy (clouddpc) preprovisioning flow. Other clouddpc screens
// are normal steps and do not count.
func isADPErrorScreen(activity string) bool {
	return strings.Contains(activity, "clouddpc") && strings.HasSuffix(activity, "ErrorActivity")
}

// enrollPanes reads the uiautomator dump and taps the one known button. It
// taps Retry on the Play services error pane ("Something went wrong"), at most
// enrollRetryMax times per run: retries counts those taps. It taps Next only
// when the work profile pane is showing, and the terms button only otherwise,
// because a tap changes the screen. A failed dump means no nodes, so the loop
// simply polls again. activity is the top activity from the same poll.
func (c *Client) enrollPanes(ctx context.Context, activity string, step func(string), retries *int) error {
	dump, err := c.Exec(ctx, "rm -f "+enrollDumpPath+"; uiautomator dump "+enrollDumpPath+"; cat "+enrollDumpPath, enrollCommandTimeout)
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("adbctl: enroll: %w", ctx.Err())
	}
	nodes := parseUINodes(dump.Output)

	// Retry is tapped only with the error message on the same screen. Past the
	// cap the pane is left alone and the loop keeps polling without a step.
	if _, failed := findByText(nodes, enrollErrorText); failed {
		if retry, ok := findByText(nodes, enrollRetryText); ok {
			if *retries >= enrollRetryMax {
				return nil
			}
			x, y := retry.Center()
			if err := c.Tap(ctx, x, y); err != nil {
				return fmt.Errorf("adbctl: enroll: tap Retry: %w", err)
			}
			*retries++
			step("Tapped Retry after an error screen")
			return nil
		}
	}

	next, hasNext := findByText(nodes, "Next")
	_, hasTitle := findByText(nodes, "Set up your work profile")
	if hasNext && hasTitle {
		x, y := next.Center()
		if err := c.Tap(ctx, x, y); err != nil {
			return fmt.Errorf("adbctl: enroll: tap Next: %w", err)
		}
		step("Set up your work profile: Next")
		return nil
	}
	if hasNext && isADPInfoPane(activity) {
		x, y := next.Center()
		if err := c.Tap(ctx, x, y); err != nil {
			return fmt.Errorf("adbctl: enroll: tap Next on the work profile info pane: %w", err)
		}
		step("Work profile info: Next")
		return nil
	}
	// Chrome's first-run page has the same button, so Accept is tapped only on
	// the Play services or Android Device Policy screens.
	if accept, ok := findByText(nodes, "Accept & continue"); ok && isEnrollAcceptScreen(activity) {
		x, y := accept.Center()
		if err := c.Tap(ctx, x, y); err != nil {
			return fmt.Errorf("adbctl: enroll: tap Accept: %w", err)
		}
		step("Accepted the work profile terms")
	}
	return nil
}

// openEnrollLink opens the enrollment link on the device. The link is redacted
// from the error, so a failed open never shows the token.
func (c *Client) openEnrollLink(ctx context.Context, link string) error {
	if err := c.OpenURL(ctx, link); err != nil {
		return fmt.Errorf("adbctl: open the enrollment link: %s", strings.ReplaceAll(err.Error(), link, "<link>"))
	}
	return nil
}

// enrollOwners reads `dpm list-owners` for the engine.
func (c *Client) enrollOwners(ctx context.Context) ([]Owner, error) {
	out, err := c.enrollExec(ctx, "dpm list-owners")
	if err != nil {
		return nil, err
	}
	return ParseOwners(out), nil
}

// enrollExec runs one shell command for the engine and returns its output.
// When adb drops the device for a moment, the same command is tried again,
// up to enrollAdbAttempts times in all. Other errors are returned at once.
// The error names the command, never a link or token.
func (c *Client) enrollExec(ctx context.Context, command string) (string, error) {
	var last error
	for attempt := 1; attempt <= enrollAdbAttempts; attempt++ {
		res, err := c.Exec(ctx, command, enrollCommandTimeout)
		if err == nil {
			return res.Output, nil
		}
		if !enrollAdbDropped(err) {
			return "", fmt.Errorf("adbctl: enroll: %s: %w", command, err)
		}
		last = err
		if attempt < enrollAdbAttempts {
			if serr := enrollSleep(ctx, enrollRetryDelay); serr != nil {
				return "", fmt.Errorf("adbctl: enroll: %s: %w", command, serr)
			}
		}
	}
	return "", fmt.Errorf("adbctl: enroll: lost the adb connection to the device after %d tries: %s: %w", enrollAdbAttempts, command, last)
}

// enrollAdbDropped reports whether err is adb saying the device is gone for a
// moment, as opposed to a failed command.
func enrollAdbDropped(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "device offline") ||
		strings.Contains(msg, "no devices/emulators found")
}

// enrollSleep waits for d, or returns early with the context error.
func enrollSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
