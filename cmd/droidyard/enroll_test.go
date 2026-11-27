package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// testEnrollToken is a fake token. It must never appear in any output.
const (
	testEnrollToken = "TESTTOKEN12345678"
	testEnrollLink  = "https://enterprise.google.com/android/enroll?et=TESTTOKEN12345678"
	testProfileID   = "p-1a2b3c4d"
	testProfileName = "Acme BYOD"
)

// clearEnrollEnv keeps a token that is set in the developer's shell out of the test.
func clearEnrollEnv(t *testing.T) {
	t.Helper()
	t.Setenv(enrollTokenEnv, "")
}

func TestEnrollProfileListShowsNamesAndIDsNeverTokens(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/enroll-profiles": reply(200, map[string]any{"profiles": []map[string]string{
			{"id": testProfileID, "name": testProfileName, "createdAt": "2026-11-26T09:00:00Z"},
		}}),
	})
	code, out, errOut := api(t, f, "enroll-profile", "list")
	expectCode(t, code, 0, errOut)
	for _, want := range []string{"NAME", "ID", "CREATED", testProfileName, testProfileID} {
		if !strings.Contains(out, want) {
			t.Errorf("list output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, testEnrollToken) {
		t.Errorf("list output shows a token: %q", out)
	}
}

func TestEnrollProfileListEmpty(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/enroll-profiles": reply(200, map[string]any{"profiles": []string{}}),
	})
	code, out, errOut := api(t, f, "enroll-profile", "list")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "No enrollment profiles") {
		t.Errorf("empty list output %q", out)
	}
}

func TestEnrollProfileAddReadsLinkFromStdin(t *testing.T) {
	clearEnrollEnv(t)
	f := newFakeAPI(t, map[string]route{
		"POST /api/enroll-profiles": reply(200, map[string]any{"id": testProfileID, "name": testProfileName, "createdAt": "2026-11-26T09:00:00Z"}),
	})
	code, out, errOut := runCLI(t, "  "+testEnrollLink+"\n", "--addr", f.URL, "enroll-profile", "add", testProfileName)
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/enroll-profiles", "name"); got != testProfileName {
		t.Errorf("sent name %v, want %q", got, testProfileName)
	}
	if got := bodyField(t, f, "POST /api/enroll-profiles", "token"); got != testEnrollLink {
		t.Errorf("sent token %v, want the trimmed link", got)
	}
	if !strings.Contains(out, testProfileName) || !strings.Contains(out, testProfileID) {
		t.Errorf("add output lacks the name or id: %q", out)
	}
	if strings.Contains(out, testEnrollToken) || strings.Contains(errOut, testEnrollToken) {
		t.Errorf("token printed: out=%q err=%q", out, errOut)
	}
}

func TestEnrollProfileAddReadsTokenFromEnv(t *testing.T) {
	t.Setenv(enrollTokenEnv, testEnrollToken)
	f := newFakeAPI(t, map[string]route{
		"POST /api/enroll-profiles": reply(200, map[string]any{"id": testProfileID, "name": testProfileName}),
	})
	code, out, errOut := runCLI(t, "", "--addr", f.URL, "enroll-profile", "add", testProfileName)
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/enroll-profiles", "token"); got != testEnrollToken {
		t.Errorf("sent token %v, want the env value", got)
	}
	if strings.Contains(out, testEnrollToken) {
		t.Errorf("token printed: %q", out)
	}
}

// failOnRead is a stdin that fails the test if anything reads it.
type failOnRead struct{ t *testing.T }

func (r failOnRead) Read([]byte) (int, error) {
	r.t.Error("stdin was read, but DROIDYARD_ENROLL_TOKEN is set")
	return 0, io.EOF
}

func TestEnrollProfileAddEnvWinsAndStdinIsNeverRead(t *testing.T) {
	t.Setenv(enrollTokenEnv, testEnrollToken)
	f := newFakeAPI(t, map[string]route{
		"POST /api/enroll-profiles": reply(200, map[string]any{"id": testProfileID, "name": testProfileName}),
	})
	// Same isolation as runCLI, but with a stdin that must never be read.
	t.Setenv("DROIDYARD_ADDR", "")
	t.Setenv("HOME", t.TempDir())
	var out, errOut bytes.Buffer
	code := run([]string{"--addr", f.URL, "enroll-profile", "add", testProfileName}, &out, &errOut, failOnRead{t})
	expectCode(t, code, 0, errOut.String())
	if got := bodyField(t, f, "POST /api/enroll-profiles", "token"); got != testEnrollToken {
		t.Errorf("sent token %v, want the env value", got)
	}
	if strings.Contains(out.String(), testEnrollToken) || strings.Contains(errOut.String(), testEnrollToken) {
		t.Errorf("token printed: out=%q err=%q", out.String(), errOut.String())
	}
}

func TestEnrollProfileAddNeverTakesTokenAsArgument(t *testing.T) {
	clearEnrollEnv(t)
	f := newFakeAPI(t, map[string]route{})
	for _, args := range [][]string{
		{"enroll-profile", "add", testProfileName, testEnrollToken},
		{"enroll-profile", "add", testProfileName},
		{"enroll-profile", "add"},
	} {
		code, _, _ := api(t, f, args...)
		if code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 0 {
		t.Errorf("usage errors sent requests: %v", f.calls)
	}
}

func TestEnrollProfileAddServerErrorPassesThroughWithoutToken(t *testing.T) {
	clearEnrollEnv(t)
	f := newFakeAPI(t, map[string]route{
		"POST /api/enroll-profiles": reply(400, map[string]string{"error": "the token is too short"}),
	})
	code, out, errOut := runCLI(t, testEnrollToken+"\n", "--addr", f.URL, "enroll-profile", "add", testProfileName)
	if code != 1 || !strings.Contains(errOut, "too short") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if strings.Contains(out, testEnrollToken) || strings.Contains(errOut, testEnrollToken) {
		t.Errorf("token printed: out=%q err=%q", out, errOut)
	}
}

func TestEnrollProfileDeleteAsksAndMatchesName(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/enroll-profiles": reply(200, map[string]any{"profiles": []map[string]string{
			{"id": testProfileID, "name": testProfileName},
		}}),
		"POST /api/enroll-profiles/delete": reply(200, map[string]any{}),
	})
	const del = "POST /api/enroll-profiles/delete"

	code, out, errOut := runCLI(t, "n\n", "--addr", f.URL, "enroll-profile", "delete", "acme byod")
	expectCode(t, code, 1, "")
	if !strings.Contains(errOut, "not deleted") || !strings.Contains(out, "Type y to confirm") {
		t.Errorf("declined: out=%q err=%q", out, errOut)
	}
	if n := f.count(del); n != 0 {
		t.Errorf("declined delete sent %d requests", n)
	}

	code, out, errOut = runCLI(t, "y\n", "--addr", f.URL, "enroll-profile", "delete", testProfileName)
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Deleted enrollment profile") || f.count(del) != 1 {
		t.Errorf("confirmed: out=%q deletes=%d", out, f.count(del))
	}
	if got := bodyField(t, f, del, "id"); got != testProfileID {
		t.Errorf("sent id %v, want %s", got, testProfileID)
	}

	code, _, errOut = runCLI(t, "", "--addr", f.URL, "enroll-profile", "delete", testProfileID, "--yes")
	expectCode(t, code, 0, errOut)
	if f.count(del) != 2 {
		t.Errorf("--yes did not delete: deletes=%d", f.count(del))
	}

	code, _, _ = runCLI(t, "", "--addr", f.URL, "--json", "enroll-profile", "delete", testProfileName)
	if code != 2 || f.count(del) != 2 {
		t.Errorf("--json without --yes: exit %d, deletes=%d", code, f.count(del))
	}

	code, _, errOut = runCLI(t, "", "--addr", f.URL, "enroll-profile", "delete", "nope", "--yes")
	if code != 1 || !strings.Contains(errOut, "no enrollment profile") || f.count(del) != 2 {
		t.Errorf("unknown profile: exit %d, stderr %q, deletes=%d", code, errOut, f.count(del))
	}
}

func TestEnrollProfileUsageNeedsNoRequest(t *testing.T) {
	f := newFakeAPI(t, map[string]route{})
	for _, args := range [][]string{
		{"enroll-profile"},
		{"enroll-profile", "bogus"},
		{"enroll-profile", "list", "extra"},
		{"enroll-profile", "delete"},
		{"enroll"},
		{"enroll", "pixel"},
	} {
		code, _, _ := api(t, f, args...)
		if code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) != 0 {
		t.Errorf("usage errors sent requests: %v", f.calls)
	}
}

// enrollRoutes answers one enrollment: the device list, the start, and a task
// that shows the given states in order. The last state holds for later polls.
func enrollRoutes(t *testing.T, states []map[string]string) map[string]route {
	t.Helper()
	var polls atomic.Int32
	return map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]string{
			{"id": "d-1", "name": "pixel", "state": "running"},
		}}),
		"POST /api/device/enroll": reply(202, map[string]string{"id": "t-9", "kind": "enroll", "label": "Enroll pixel with " + testProfileName, "state": "running"}),
		"GET /api/tasks": func(w http.ResponseWriter, _ string) {
			i := int(polls.Add(1)) - 1
			if i >= len(states) {
				i = len(states) - 1
			}
			s := states[i]
			writeTestJSON(w, 200, map[string]any{"tasks": []map[string]string{{
				"id": "t-9", "kind": "enroll", "label": "Enroll pixel with " + testProfileName,
				"state": s["state"], "step": s["step"], "error": s["error"],
			}}})
		},
	}
}

func TestEnrollPrintsEachStepOnceAndFinishes(t *testing.T) {
	fastPolls(t)
	f := newFakeAPI(t, enrollRoutes(t, []map[string]string{
		{"state": "running", "step": "Opened the enrollment link"},
		{"state": "running", "step": "Opened the enrollment link"},
		{"state": "running", "step": "Set up your work profile: Next"},
		{"state": "done", "step": "Enrolled"},
	}))
	code, out, errOut := api(t, f, "enroll", "pixel", "--profile", testProfileName)
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/enroll", "id"); got != "d-1" {
		t.Errorf("sent id %v, want d-1", got)
	}
	if got := bodyField(t, f, "POST /api/device/enroll", "profile"); got != testProfileName {
		t.Errorf("sent profile %v, want %q", got, testProfileName)
	}
	if n := strings.Count(out, "Opened the enrollment link"); n != 1 {
		t.Errorf("step printed %d times, want 1: %q", n, out)
	}
	for _, want := range []string{"Set up your work profile: Next", "Done: Enroll pixel with " + testProfileName} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, testEnrollToken) {
		t.Errorf("token printed: %q", out)
	}
}

func TestEnrollSignInNeededExitsWithCode2(t *testing.T) {
	fastPolls(t)
	f := newFakeAPI(t, enrollRoutes(t, []map[string]string{
		{"state": "error", "step": "Sign in with your work account", "error": "this tenant needs a managed Google account sign-in; finish it on the device"},
	}))
	code, _, errOut := api(t, f, "enroll", "pixel", "--profile", testProfileName)
	if code != 2 || !strings.Contains(errOut, "managed Google account sign-in") {
		t.Errorf("exit %d, stderr %q; want exit 2 with the sign-in text", code, errOut)
	}
}

func TestEnrollFailureExitsOne(t *testing.T) {
	fastPolls(t)
	f := newFakeAPI(t, enrollRoutes(t, []map[string]string{
		{"state": "error", "error": "Android Device Policy reported that enrollment failed (STEP_ENROLLMENT)"},
	}))
	code, _, errOut := api(t, f, "enroll", "pixel", "--profile", testProfileID)
	if code != 1 || !strings.Contains(errOut, "STEP_ENROLLMENT") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if got := bodyField(t, f, "POST /api/device/enroll", "profile"); got != testProfileID {
		t.Errorf("sent profile %v, want the id as given", got)
	}
}

func TestEnrollJSONPrintsFinalTask(t *testing.T) {
	fastPolls(t)
	f := newFakeAPI(t, enrollRoutes(t, []map[string]string{
		{"state": "running", "step": "Opened the enrollment link"},
		{"state": "done", "step": "Enrolled"},
	}))
	code, out, errOut := runCLI(t, "", "--addr", f.URL, "--json", "enroll", "pixel", "--profile", testProfileName)
	expectCode(t, code, 0, errOut)
	var got struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("--json output is not one JSON object: %v: %q", err, out)
	}
	if got.ID != "t-9" || got.State != "done" {
		t.Errorf("final task = %+v, want t-9 done", got)
	}
}

func TestEnrollUnknownDeviceSendsNothingToEnroll(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]string{}}),
	})
	code, _, errOut := api(t, f, "enroll", "pixel", "--profile", testProfileName)
	if code != 1 || !strings.Contains(errOut, "no device") {
		t.Errorf("exit %d, stderr %q", code, errOut)
	}
	if n := f.count("POST /api/device/enroll"); n != 0 {
		t.Errorf("enroll sent %d requests for an unknown device", n)
	}
}
