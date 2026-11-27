package adbctl

import (
	"reflect"
	"strings"
	"testing"
)

// Fixtures below are shaped like the captures of 2026-11-25 (API 36 Play
// image, Pixel 8, 1080x2400). The text values are the measured node texts.

// dumpWorkProfile is a `uiautomator dump` of the "Set up your work profile"
// pane. "Accept &amp; continue" is how the dump escapes the ampersand. The long
// text has a &#10; line break.
const dumpWorkProfile = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy index="0" class="android.widget.FrameLayout" package="com.google.android.gms" bounds="[0,0][1080,2400]">
  <node index="0" text="" resource-id="" class="android.widget.FrameLayout" package="com.google.android.gms" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[0,0][1080,2400]">
    <node index="0" text="Your work apps&#10;Accept &amp; continue to see them" resource-id="com.google.android.gms:id/title" class="android.widget.TextView" package="com.google.android.gms" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[72,400][1008,620]" />
    <node index="1" text="Accept &amp; continue" resource-id="com.google.android.gms:id/accept" class="android.widget.Button" package="com.google.android.gms" content-desc="" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[72,2100][1008,2280]" />
  </node>
</hierarchy>`

// dumpNext is a `uiautomator dump` of the first pane, with a Next button.
const dumpNext = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy index="0" class="android.widget.FrameLayout" package="com.google.android.gms" bounds="[0,0][1080,2400]">
  <node index="0" text="Set up your work profile" resource-id="" class="android.widget.TextView" package="com.google.android.gms" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[72,300][1008,420]" />
  <node index="1" text="Next" resource-id="" class="android.widget.Button" package="com.google.android.gms" content-desc="" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" bounds="[600,2100][1008,2280]" />
</hierarchy>`

// dumpQuoted has a quoted content-desc with a > inside and an unescaped
// apostrophe entity, to check that the tag pattern steps over quoted text.
const dumpQuoted = `<hierarchy><node index="0" text="Don&#39;t skip &quot;yet&quot; &lt;b&gt;" content-desc="a &gt; b" clickable="true" bounds="[10,20][30,60]" /></hierarchy>`

// nullRootDump is what uiautomator leaves behind when a WebView pane is up.
const nullRootDump = "ERROR: null root node returned by UiTestAutomationBridge."

// topActivityMinuteMaid is the `dumpsys activity activities` line for the
// GMS sign-in pane, which runs in user 10.
const topActivityMinuteMaid = `    topResumedActivity=ActivityRecord{231720349 u10 com.google.android.gms/.auth.uiflows.minutemaid.MinuteMaidActivity t8}`

// logcatWithPolicyFailure has a failed STEP_PULL_AND_APPLY_POLICIES and a
// successful STEP_ENROLLMENT. Enrollment still succeeded on 2026-11-25.
const logcatWithPolicyFailure = `11-25 10:14:01.902  4411  4411 I Setup: SetupStep: STEP_PULL_AND_APPLY_POLICIES, status: FAILURE
11-25 10:14:02.118  4411  4411 I Setup: SetupStep: STEP_ENROLLMENT, status: SUCCESS`

// The dpm list-owners output of a BYOD enrollment, as on 2026-11-25.
const ownersBYODEnrolled = "2 owners:\n" +
	"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner\n" +
	"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ManagedProfileOwner(parentUserId=0)"

func TestParseUINodesRealShape(t *testing.T) {
	nodes := parseUINodes(dumpWorkProfile)
	want := []uiNode{
		{Text: "Your work apps\nAccept & continue to see them", X1: 72, Y1: 400, X2: 1008, Y2: 620},
		{Text: "Accept & continue", Clickable: true, X1: 72, Y1: 2100, X2: 1008, Y2: 2280},
	}
	// The root and the wrapper node have empty text and no bounds of interest
	// here; compare only the two text nodes.
	var got []uiNode
	for _, n := range nodes {
		if n.Text != "" {
			got = append(got, n)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseUINodes = %+v\nwant %+v", got, want)
	}
}

func TestParseUINodesUnescapesEntities(t *testing.T) {
	nodes := parseUINodes(dumpQuoted)
	if len(nodes) != 1 {
		t.Fatalf("got %d nodes, want 1: %+v", len(nodes), nodes)
	}
	n := nodes[0]
	if n.Text != "Don't skip \"yet\" <b>" {
		t.Errorf("Text = %q", n.Text)
	}
	if n.Desc != "a > b" {
		t.Errorf("Desc = %q", n.Desc)
	}
	if !n.Clickable || n.X1 != 10 || n.Y1 != 20 || n.X2 != 30 || n.Y2 != 60 {
		t.Errorf("node = %+v", n)
	}
}

func TestParseUINodesEmptyAndTruncated(t *testing.T) {
	if got := parseUINodes(""); len(got) != 0 {
		t.Errorf("empty input: got %d nodes", len(got))
	}
	if got := parseUINodes(nullRootDump); len(got) != 0 {
		t.Errorf("null root: got %d nodes", len(got))
	}
	// A dump cut off in the middle keeps the nodes read before the cut.
	cut := dumpNext[:strings.Index(dumpNext, `<node index="1"`)+40]
	got := parseUINodes(cut)
	if len(got) != 1 || got[0].Text != "Set up your work profile" {
		t.Errorf("truncated dump: got %+v", got)
	}
}

func TestFindByText(t *testing.T) {
	nodes := parseUINodes(dumpWorkProfile + dumpNext)
	if n, ok := findByText(nodes, "Accept & continue"); !ok || n.X2 != 1008 {
		t.Errorf("Accept & continue: got %+v, %v", n, ok)
	}
	if n, ok := findByText(nodes, "Next"); !ok || !n.Clickable {
		t.Errorf("Next: got %+v, %v", n, ok)
	}
	// The escaped form is not the text, and matching is exact: no case folding,
	// no trimming, no prefix match.
	for _, text := range []string{"Accept &amp; continue", "accept & continue", "Next ", "Nex"} {
		if _, ok := findByText(nodes, text); ok {
			t.Errorf("findByText(%q) found a node, want none", text)
		}
	}
}

func TestCenter(t *testing.T) {
	n := uiNode{X1: 0, Y1: 2100, X2: 1080, Y2: 2400}
	if x, y := n.Center(); x != 540 || y != 2250 {
		t.Errorf("Center = (%d,%d), want (540,2250)", x, y)
	}
	odd := uiNode{X1: 72, Y1: 2100, X2: 1008, Y2: 2281}
	if x, y := odd.Center(); x != 540 || y != 2190 {
		t.Errorf("Center of odd bounds = (%d,%d), want (540,2190)", x, y)
	}
}

func TestParseTopActivity(t *testing.T) {
	cases := []struct {
		name    string
		dumpsys string
		want    string
	}{
		{"minutemaid", topActivityMinuteMaid, "com.google.android.gms/.auth.uiflows.minutemaid.MinuteMaidActivity"},
		{"no closing brace before newline", "  topResumedActivity=ActivityRecord{1 u0 com.android.settings/.Settings\n", "com.android.settings/.Settings"},
		{"ADP setup", "topResumedActivity=ActivityRecord{77 u10 com.google.android.apps.work.clouddpc/.ProvisioningOrchestratorActivity t9}", "com.google.android.apps.work.clouddpc/.ProvisioningOrchestratorActivity"},
		{"absent", "mFocusedApp=ActivityRecord{5 u0 com.example/.Main t3}", ""},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseTopActivity(tc.dumpsys); got != tc.want {
				t.Errorf("parseTopActivity = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseScreenSize(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		w, h    int
		wantErr bool
	}{
		{"physical only", "Physical size: 1080x2400\n", 1080, 2400, false},
		{"override wins", "Physical size: 1080x2400\nOverride size: 1080x2000\n", 1080, 2000, false},
		{"override listed first", "Override size: 720x1600\nPhysical size: 1080x2400\n", 720, 1600, false},
		{"no size", "", 0, 0, true},
		{"garbage", "error: device offline\n", 0, 0, true},
		{"zero size", "Physical size: 0x2400\n", 0, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, h, err := parseScreenSize(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Errorf("parseScreenSize = %dx%d, want error", w, h)
				}
				return
			}
			if err != nil || w != tc.w || h != tc.h {
				t.Errorf("parseScreenSize = %dx%d, %v; want %dx%d", w, h, err, tc.w, tc.h)
			}
		})
	}
}

func TestParseScreenDensity(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		dpi     int
		wantErr bool
	}{
		{"physical only", "Physical density: 420\n", 420, false},
		{"override wins", "Physical density: 420\nOverride density: 320\n", 320, false},
		{"override listed first", "Override density: 480\nPhysical density: 420\n", 480, false},
		{"no density", "", 0, true},
		{"garbage", "error: device offline\n", 0, true},
		{"zero density", "Physical density: 0\n", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dpi, err := parseScreenDensity(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Errorf("parseScreenDensity = %d, want error", dpi)
				}
				return
			}
			if err != nil || dpi != tc.dpi {
				t.Errorf("parseScreenDensity = %d, %v; want %d", dpi, err, tc.dpi)
			}
		})
	}
}

// knownLayout returns the measured row for a w x h screen at dpi. It fails the
// test when the table has no such row.
func knownLayout(t *testing.T, w, h, dpi int) enrollLayout {
	t.Helper()
	for _, l := range enrollLayouts {
		if l.W == w && l.H == h && l.Dpi == dpi {
			return l
		}
	}
	t.Fatalf("no measured layout for %dx%d at %d dpi", w, h, dpi)
	return enrollLayout{}
}

// layoutPoints lists the seven taps of a layout in the order of the table.
func layoutPoints(l enrollLayout) []point {
	return []point{l.SignInSkip, l.SignInConfirm, l.Install, l.Done, l.SetUp, l.PermWhile, l.PermAllTime}
}

func TestScaleCoordRoundsHalvesUp(t *testing.T) {
	cases := []struct {
		name              string
		v, from, to, want int
	}{
		{"half of an even axis", 99, 1080, 540, 50},
		{"half of an odd value rounds up", 885, 1080, 540, 443},
		{"full axis is unchanged", 2234, 2400, 2400, 2234},
		{"double", 323, 1080, 2160, 646},
		{"three quarters", 712, 2560, 1920, 534},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scaleCoord(tc.v, tc.from, tc.to); got != tc.want {
				t.Errorf("scaleCoord(%d, %d, %d) = %d, want %d", tc.v, tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestLayoutForExactMatchUsesTheRowAsMeasured(t *testing.T) {
	for _, l := range enrollLayouts {
		got, ok := layoutFor(l.W, l.H, l.Dpi)
		if !ok || got != l {
			t.Errorf("layoutFor(%dx%d@%d) = %+v, %v; want the measured row", l.W, l.H, l.Dpi, got, ok)
		}
	}
}

func TestLayoutForEqualDpScalesExactlyByPixels(t *testing.T) {
	// 2160x4800 at 840 dpi is 411x914 dp, the Pixel 6 size, at twice the pixels.
	got, ok := layoutFor(2160, 4800, 840)
	if !ok {
		t.Fatal("layoutFor(2160x4800@840) not found, want the Pixel 6 layout scaled")
	}
	if got.W != 2160 || got.H != 4800 || got.Dpi != 840 {
		t.Errorf("layout size = %dx%d@%d, want 2160x4800@840", got.W, got.H, got.Dpi)
	}
	base := knownLayout(t, 1080, 2400, 420)
	gotPts, basePts := layoutPoints(got), layoutPoints(base)
	for i := range basePts {
		want := point{basePts[i].X * 2, basePts[i].Y * 2}
		if gotPts[i] != want {
			t.Errorf("point %d = %v, want %v (exactly twice the Pixel 6 point)", i, gotPts[i], want)
		}
	}
}

func TestLayoutForScaledPixelTabletMatchesTablet(t *testing.T) {
	// Pixel Tablet is 2560x1600 at 320 dpi, Tablet is 1920x1200 at 240 dpi. Both are
	// 1280x800 dp, so scaling the Pixel Tablet row by 0.75 should land near the
	// Tablet row. The two rows were measured separately, and OCR centres differ by
	// up to about 20 px, so the check allows 25 px per axis. Buttons are 60 to 100 px
	// tall, so a tap that lands within 25 px still hits the button.
	const tol = 25
	scaled := scaleLayout(knownLayout(t, 2560, 1600, 320), 1920, 1200, 240)
	tablet := knownLayout(t, 1920, 1200, 240)
	gotPts, wantPts := layoutPoints(scaled), layoutPoints(tablet)
	for i := range wantPts {
		dx := gotPts[i].X - wantPts[i].X
		dy := gotPts[i].Y - wantPts[i].Y
		if dx < -tol || dx > tol || dy < -tol || dy > tol {
			t.Errorf("point %d = %v, want within %d px of %v", i, gotPts[i], tol, wantPts[i])
		}
	}
}

func TestLayoutForUnknownSizeIsNotFound(t *testing.T) {
	cases := []struct {
		name      string
		w, h, dpi int
	}{
		{"square at 300 dpi", 1000, 1000, 300},
		{"phone size at a wrong density", 1080, 2400, 300},
		{"no density", 1080, 2400, 0},
		{"no size", 0, 0, 420},
		{"just outside the 2 percent band", 1080, 2280, 420},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := layoutFor(tc.w, tc.h, tc.dpi); ok {
				t.Errorf("layoutFor(%dx%d@%d) = %+v, want not found", tc.w, tc.h, tc.dpi, got)
			}
		})
	}
}

func TestLayoutForInsideTolerancePicksLayoutAndScalesIt(t *testing.T) {
	// 1080x2350 at 420 dpi is 895 dp high: 0.4 percent from Medium Phone and about
	// 2.1 percent from Pixel 6, so Medium Phone is used.
	got, ok := layoutFor(1080, 2350, 420)
	if !ok {
		t.Fatal("layoutFor(1080x2350@420) not found")
	}
	if got.W != 1080 || got.H != 2350 || got.Dpi != 420 {
		t.Errorf("layout size = %dx%d@%d, want 1080x2350@420", got.W, got.H, got.Dpi)
	}
	want := scaleLayout(knownLayout(t, 1080, 2340, 420), 1080, 2350, 420)
	if got != want {
		t.Errorf("layout = %+v, want the Medium Phone layout scaled: %+v", got, want)
	}
}

func TestAdpEnrolled(t *testing.T) {
	cases := []struct {
		name   string
		owners []Owner
		want   bool
	}{
		{"byod enrolled", ParseOwners(ownersBYODEnrolled), true},
		{"profile owner only", ParseOwners("User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner"), true},
		{"other profile owner", ParseOwners("User 10: admin=com.example.mdm/.Receiver,ProfileOwner"), false},
		{"device owner is not ADP", ParseOwners("User 0: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,DeviceOwner"), false},
		{"no owners", ParseOwners("no owners"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := adpEnrolled(tc.owners); got != tc.want {
				t.Errorf("adpEnrolled = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAdpDeviceOwner(t *testing.T) {
	cases := []struct {
		name   string
		owners []Owner
		want   bool
	}{
		{"ADP device owner", ParseOwners(ownersADPDeviceOwner), true},
		{"ADP profile owner only", ParseOwners("User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner"), false},
		{"other device owner", ParseOwners("User 0: admin=com.example.mdm/.Receiver,DeviceOwner"), false},
		{"no owners", ParseOwners("no owners"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := adpDeviceOwner(tc.owners); got != tc.want {
				t.Errorf("adpDeviceOwner = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsEnrollAcceptScreen(t *testing.T) {
	cases := []struct {
		activity string
		want     bool
	}{
		{"com.google.android.gms/.setup.WorkProfileSetupActivity", true},
		{"com.google.android.apps.work.clouddpc/.GuidedSetupActivity", true},
		{"com.android.chrome/org.chromium.chrome.browser.firstrun.FirstRunActivity", false},
		{"com.google.android.gmsx/.Activity", false},
		{"com.google.android.apps.work.clouddpcx/.Activity", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.activity, func(t *testing.T) {
			if got := isEnrollAcceptScreen(tc.activity); got != tc.want {
				t.Errorf("isEnrollAcceptScreen(%q) = %v, want %v", tc.activity, got, tc.want)
			}
		})
	}
}

func TestEnrollmentResult(t *testing.T) {
	cases := []struct {
		name    string
		logcat  string
		success bool
		failure bool
	}{
		{"success", "11-25 10:14:02.118  4411  4411 I Setup: SetupStep: STEP_ENROLLMENT, status: SUCCESS", true, false},
		{"failure", "11-25 10:14:02.118  4411  4411 I Setup: SetupStep: STEP_ENROLLMENT, status: FAILURE", false, true},
		{"policy failure but enrollment success", logcatWithPolicyFailure, true, false},
		{"other step name is ignored", "I Setup: SetupStep: STEP_ENROLLMENT_CHECK, status: SUCCESS\nI Setup: SetupStep: STEP_ENROLLMENT_CHECK, status: FAILURE", false, false},
		{"empty", "", false, false},
		{"unrelated lines", "I Setup: something else, status: SUCCESS", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, f := enrollmentResult(tc.logcat)
			if s != tc.success || f != tc.failure {
				t.Errorf("enrollmentResult = (%v,%v), want (%v,%v)", s, f, tc.success, tc.failure)
			}
		})
	}
}
