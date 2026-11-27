package adbctl

import (
	"fmt"
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Helpers for the enrollment engine. They are pure functions: they read the
// text that adb prints and do no I/O.

// androidBaseDpi is the density at which one dp is one pixel.
const androidBaseDpi = 160

// layoutDpTolerance is how far a screen's size in dp may differ from a measured
// layout's size and still use that layout: 2 percent on each axis.
const layoutDpTolerance = 0.02

// adpPackage is the Android Device Policy package that enrolls a BYOD work
// profile.
const adpPackage = "com.google.android.apps.work.clouddpc"

// uiNode is one <node> of a `uiautomator dump`. Text and Desc are unescaped.
// Bounds are the screen pixels X1,Y1 (top left) and X2,Y2 (bottom right).
type uiNode struct {
	Text      string
	Desc      string
	Clickable bool
	X1, Y1    int
	X2, Y2    int
}

// nodeTagPattern matches one "<node ...>" tag. A quoted attribute value may
// hold ">", so the pattern steps over quoted strings.
var nodeTagPattern = regexp.MustCompile(`<node\s((?:"[^"]*"|[^">])*)>`)

// attrPattern matches one name="value" pair inside a node tag.
var attrPattern = regexp.MustCompile(`([a-zA-Z-]+)="([^"]*)"`)

// boundsPattern matches the bounds attribute, for example [0,2100][1080,2400].
var boundsPattern = regexp.MustCompile(`\[(\d+),(\d+)\]\[(\d+),(\d+)\]`)

// parseUINodes reads the <node> tags of a uiautomator dump. Entities such as
// &amp;, &#10; and &quot; are unescaped in text and content-desc. A node with
// no readable bounds keeps zero bounds. A truncated dump returns the nodes read
// before the cut, and "null root node" gives no nodes.
func parseUINodes(xml string) []uiNode {
	var nodes []uiNode
	for _, tag := range nodeTagPattern.FindAllStringSubmatch(xml, -1) {
		var n uiNode
		for _, a := range attrPattern.FindAllStringSubmatch(tag[1], -1) {
			switch a[1] {
			case "text":
				n.Text = html.UnescapeString(a[2])
			case "content-desc":
				n.Desc = html.UnescapeString(a[2])
			case "clickable":
				n.Clickable = a[2] == "true"
			case "bounds":
				if b := boundsPattern.FindStringSubmatch(a[2]); b != nil {
					n.X1, _ = strconv.Atoi(b[1])
					n.Y1, _ = strconv.Atoi(b[2])
					n.X2, _ = strconv.Atoi(b[3])
					n.Y2, _ = strconv.Atoi(b[4])
				}
			}
		}
		nodes = append(nodes, n)
	}
	return nodes
}

// findByText returns the first node whose unescaped text is exactly text. It
// does not trim or ignore case.
func findByText(nodes []uiNode, text string) (uiNode, bool) {
	for _, n := range nodes {
		if n.Text == text {
			return n, true
		}
	}
	return uiNode{}, false
}

// Center returns the middle of the node's bounds, in screen pixels.
func (n uiNode) Center() (x, y int) {
	return (n.X1 + n.X2) / 2, (n.Y1 + n.Y2) / 2
}

// topActivityPattern matches the component of the top resumed activity in
// `dumpsys activity activities`. For example:
// topResumedActivity=ActivityRecord{231720349 u10 com.google.android.gms/.auth.uiflows.minutemaid.MinuteMaidActivity t8}
var topActivityPattern = regexp.MustCompile(`topResumedActivity=ActivityRecord\{[^}\n]*?\su\d+\s([^\s}]+)`)

// parseTopActivity returns the component of the top resumed activity, for
// example "com.google.android.gms/.auth.uiflows.minutemaid.MinuteMaidActivity".
// It returns "" when the line is absent.
func parseTopActivity(dumpsys string) string {
	m := topActivityPattern.FindStringSubmatch(dumpsys)
	if m == nil {
		return ""
	}
	return m[1]
}

// sizePattern matches "Physical size: 1080x2400" or "Override size: 1080x2000".
var sizePattern = regexp.MustCompile(`(Physical|Override) size:\s*(\d+)x(\d+)`)

// parseScreenSize reads `wm size` output. An "Override size" line wins over
// "Physical size" when both are present. It returns an error when neither line
// is found or the size is not positive.
func parseScreenSize(wmSize string) (w, h int, err error) {
	var physical, override []string
	for _, m := range sizePattern.FindAllStringSubmatch(wmSize, -1) {
		if m[1] == "Override" {
			override = m
		} else {
			physical = m
		}
	}
	m := override
	if m == nil {
		m = physical
	}
	if m == nil {
		return 0, 0, fmt.Errorf("wm size: no screen size found")
	}
	w, _ = strconv.Atoi(m[2])
	h, _ = strconv.Atoi(m[3])
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("wm size: bad screen size %dx%d", w, h)
	}
	return w, h, nil
}

// densityPattern matches "Physical density: 420" or "Override density: 320".
var densityPattern = regexp.MustCompile(`(Physical|Override) density:\s*(\d+)`)

// parseScreenDensity reads `wm density` output, in dpi. An "Override density"
// line wins over "Physical density" when both are present. It returns an error
// when neither line is found or the density is not positive.
func parseScreenDensity(wmDensity string) (int, error) {
	var physical, override []string
	for _, m := range densityPattern.FindAllStringSubmatch(wmDensity, -1) {
		if m[1] == "Override" {
			override = m
		} else {
			physical = m
		}
	}
	m := override
	if m == nil {
		m = physical
	}
	if m == nil {
		return 0, fmt.Errorf("wm density: no density found")
	}
	dpi, _ := strconv.Atoi(m[2])
	if dpi <= 0 {
		return 0, fmt.Errorf("wm density: bad density %d", dpi)
	}
	return dpi, nil
}

// layoutFor returns the blind tap layout for a w x h screen at dpi. A layout with
// the same size and density is used as measured. Otherwise the first layout whose
// size in dp is within layoutDpTolerance on both axes is scaled to w x h. ok is
// false when no layout fits.
func layoutFor(w, h, dpi int) (enrollLayout, bool) {
	if w <= 0 || h <= 0 || dpi <= 0 {
		return enrollLayout{}, false
	}
	for _, l := range enrollLayouts {
		if l.W == w && l.H == h && l.Dpi == dpi {
			return l, true
		}
	}
	dpW, dpH := dpSize(w, h, dpi)
	for _, l := range enrollLayouts {
		kw, kh := dpSize(l.W, l.H, l.Dpi)
		if withinDpTolerance(dpW, kw) && withinDpTolerance(dpH, kh) {
			return scaleLayout(l, w, h, dpi), true
		}
	}
	return enrollLayout{}, false
}

// dpSize returns the width and height of a w x h screen at dpi, in dp.
func dpSize(w, h, dpi int) (float64, float64) {
	return float64(w) * androidBaseDpi / float64(dpi), float64(h) * androidBaseDpi / float64(dpi)
}

// withinDpTolerance reports whether got is within layoutDpTolerance of want.
func withinDpTolerance(got, want float64) bool {
	return math.Abs(got-want) <= layoutDpTolerance*want
}

// scaleLayout returns base moved to a w x h screen at dpi. Each point is scaled
// by w/base.W and h/base.H, rounded to the nearest pixel.
func scaleLayout(base enrollLayout, w, h, dpi int) enrollLayout {
	sc := func(p point) point {
		return point{scaleCoord(p.X, base.W, w), scaleCoord(p.Y, base.H, h)}
	}
	return enrollLayout{
		W: w, H: h, Dpi: dpi,
		SignInSkip: sc(base.SignInSkip), SignInConfirm: sc(base.SignInConfirm),
		Install: sc(base.Install), Done: sc(base.Done), SetUp: sc(base.SetUp),
		PermWhile: sc(base.PermWhile), PermAllTime: sc(base.PermAllTime),
	}
}

// scaleCoord maps v on an axis of length from to the same place on an axis of
// length to, rounded to the nearest pixel (halves round up). from is even for
// every measured screen.
func scaleCoord(v, from, to int) int {
	return (v*to + from/2) / from
}

// adpEnrolled reports whether Android Device Policy is the profile owner or
// managed profile owner in owners. A device owner entry does not count.
func adpEnrolled(owners []Owner) bool {
	for _, o := range owners {
		if ownerPackage(o.Component) != adpPackage {
			continue
		}
		if o.Kind == kindProfileOwner || o.Kind == kindManagedProfileOwner {
			return true
		}
	}
	return false
}

// adpDeviceOwner reports whether Android Device Policy is the device owner in
// owners. That is a fully managed device, which Enroll does not handle.
func adpDeviceOwner(owners []Owner) bool {
	for _, o := range owners {
		if ownerPackage(o.Component) == adpPackage && o.Kind == kindDeviceOwner {
			return true
		}
	}
	return false
}

// isEnrollAcceptScreen reports whether the top activity belongs to Google Play
// services or Android Device Policy. Their screens hold the "Accept & continue"
// button of the work profile setup. Chrome's first-run page has the same text,
// so that button is tapped on these screens only.
func isEnrollAcceptScreen(activity string) bool {
	return strings.HasPrefix(activity, "com.google.android.gms/") ||
		strings.HasPrefix(activity, adpPackage+"/")
}

// enrollResultPattern matches the enrollment step result in logcat. The step
// name must end right after STEP_ENROLLMENT, so STEP_ENROLLMENT_OTHER and
// STEP_PULL_AND_APPLY_POLICIES do not match.
var enrollResultPattern = regexp.MustCompile(`SetupStep: STEP_ENROLLMENT, status: (SUCCESS|FAILURE)\b`)

// enrollmentResult reads logcat output for the STEP_ENROLLMENT result. success
// is true when a SUCCESS line is present, failure when a FAILURE line is
// present. Other steps, such as a failed STEP_PULL_AND_APPLY_POLICIES, are
// ignored.
func enrollmentResult(logcat string) (success, failure bool) {
	for _, m := range enrollResultPattern.FindAllStringSubmatch(logcat, -1) {
		if m[1] == "SUCCESS" {
			success = true
		} else {
			failure = true
		}
	}
	return success, failure
}
