package server

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard"
	"droidyard/internal/update"
)

// fakeReleases stands in for update.FetchLatestRelease. It returns tag and err
// and counts the calls. When called is set, each call also sends on it.
type fakeReleases struct {
	mu     sync.Mutex
	tag    string
	err    error
	calls  int
	called chan struct{}
}

func (f *fakeReleases) fetch(url string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.called != nil {
		select {
		case f.called <- struct{}{}:
		default:
		}
	}
	return f.tag, f.err
}

func (f *fakeReleases) set(tag string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tag, f.err = tag, err
}

func (f *fakeReleases) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// newUpdateManager returns a test Manager whose release fetches go to f.
func newUpdateManager(t *testing.T, f *fakeReleases) *Manager {
	t.Helper()
	t.Setenv(updateOffEnv, "")
	m := newTestManager(t)
	m.releaseFetcher = f.fetch
	return m
}

// getUpdate calls GET /api/update and decodes it.
func getUpdate(t *testing.T, m *Manager) updateJSON {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/update", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var v updateJSON
	decode(t, rec, &v)
	return v
}

func TestUpdateRouteReportsNewerRelease(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()

	raw := call(t, m, http.MethodGet, "/api/update", "", nil)
	wantStatus(t, raw, http.StatusOK)
	var keys map[string]any
	decode(t, raw, &keys)
	for _, k := range []string{"enabled", "current", "latest", "available", "url"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("GET /api/update has no %q: %v", k, keys)
		}
	}

	v := getUpdate(t, m)
	if !v.Enabled {
		t.Error("enabled = false, want true")
	}
	if v.Current != droidyard.Version {
		t.Errorf("current = %q, want %q", v.Current, droidyard.Version)
	}
	if v.Latest != "1.0.9" {
		t.Errorf("latest = %q, want 1.0.9", v.Latest)
	}
	if !v.Available {
		t.Error("available = false, want true")
	}
	if v.URL != update.ReleasePage {
		t.Errorf("url = %q, want %q", v.URL, update.ReleasePage)
	}
}

func TestUpdateDismissHidesTheTag(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()

	rec := call(t, m, http.MethodPost, "/api/update/dismiss", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var ok map[string]bool
	decode(t, rec, &ok)
	if !ok["ok"] {
		t.Errorf("dismiss answered %v, want ok true", ok)
	}

	v := getUpdate(t, m)
	if v.Available {
		t.Error("after dismiss: available = true, want false")
	}
	if v.Latest != "1.0.9" {
		t.Errorf("after dismiss: latest = %q, want 1.0.9", v.Latest)
	}
}

func TestUpdateNewerTagAfterDismissShowsAgain(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()
	wantStatus(t, call(t, m, http.MethodPost, "/api/update/dismiss", "", nil), http.StatusOK)

	f.set("v1.0.10", nil)
	m.checkUpdates()
	v := getUpdate(t, m)
	if !v.Available {
		t.Error("newer tag after dismiss: available = false, want true")
	}
	if v.Latest != "1.0.10" {
		t.Errorf("latest = %q, want 1.0.10", v.Latest)
	}
}

func TestUpdateSameVersionIsNotAvailable(t *testing.T) {
	f := &fakeReleases{tag: "v" + droidyard.Version}
	m := newUpdateManager(t, f)
	m.checkUpdates()

	v := getUpdate(t, m)
	if v.Available {
		t.Errorf("tag equal to current %s: available = true, want false", droidyard.Version)
	}
	if v.Latest != droidyard.Version {
		t.Errorf("latest = %q, want %q", v.Latest, droidyard.Version)
	}
}

func TestUpdateFetchErrorKeepsOldValueAndLogs(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()

	var logBuf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(oldOut)

	f.set("", errors.New("github is down"))
	m.checkUpdates()

	if !strings.Contains(logBuf.String(), "update check: github is down") {
		t.Errorf("log = %q, want it to name the failed update check", logBuf.String())
	}
	v := getUpdate(t, m)
	if v.Latest != "1.0.9" || !v.Available {
		t.Errorf("after a failed fetch: latest %q available %v, want 1.0.9 and true", v.Latest, v.Available)
	}
}

func TestUpdateDisabledMakesNoFetch(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()
	if n := f.count(); n != 1 {
		t.Fatalf("enabled check: %d fetches, want 1", n)
	}

	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"disableUpdateCheck":true}`, nil), http.StatusOK)
	m.checkUpdates()
	if n := f.count(); n != 1 {
		t.Errorf("disabled check: %d fetches in total, want 1 (no new fetch)", n)
	}

	v := getUpdate(t, m)
	if v.Enabled {
		t.Error("disabled: enabled = true, want false")
	}
	if v.Latest != "" || v.Available {
		t.Errorf("disabled: latest %q available %v, want empty and false", v.Latest, v.Available)
	}
}

func TestUpdateTurningCheckBackOnFetchesAtOnce(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9", called: make(chan struct{}, 1)}
	m := newUpdateManager(t, f)
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"disableUpdateCheck":true}`, nil), http.StatusOK)
	if n := f.count(); n != 0 {
		t.Fatalf("while disabled: %d fetches, want 0", n)
	}

	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"disableUpdateCheck":false}`, nil), http.StatusOK)
	select {
	case <-f.called:
	case <-time.After(5 * time.Second):
		t.Fatal("turning the check back on did not fetch a release within 5 s")
	}
}

func TestUpdateLoopChecksAtStartAndStopsOnCancel(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9", called: make(chan struct{}, 1)}
	m := newUpdateManager(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.updateLoop(ctx)
		close(done)
	}()

	select {
	case <-f.called:
	case <-time.After(5 * time.Second):
		t.Fatal("updateLoop did not check at start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("updateLoop did not stop when its context ended")
	}
}

// blockingReleases is a fetcher that signals fetching when a call starts and
// then waits for release before it returns tag. It counts every call.
type blockingReleases struct {
	fetching chan struct{}
	release  chan struct{}
	tag      string
	mu       sync.Mutex
	calls    int
}

func newBlockingReleases(tag string) *blockingReleases {
	return &blockingReleases{
		fetching: make(chan struct{}, 1),
		release:  make(chan struct{}),
		tag:      tag,
	}
}

func (b *blockingReleases) fetch(url string) (string, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	select {
	case b.fetching <- struct{}{}:
	default:
	}
	<-b.release
	return b.tag, nil
}

func (b *blockingReleases) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func TestUpdateLoopReturnsWhileFetchIsBlocked(t *testing.T) {
	t.Setenv(updateOffEnv, "")
	b := newBlockingReleases("v1.0.9")
	m := newTestManager(t)
	m.releaseFetcher = b.fetch

	// Subscribe before the loop starts, so the "state" event from the blocked
	// fetch cannot be missed.
	events := m.hub.subscribe()
	defer m.hub.unsubscribe(events)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.updateLoop(ctx)
		close(done)
	}()

	select {
	case <-b.fetching:
	case <-time.After(5 * time.Second):
		t.Fatal("updateLoop did not start a check")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("updateLoop waited for a blocked GitHub fetch after its context ended")
	}

	// Let the blocked fetch finish after shutdown. Its result is still stored.
	close(b.release)
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("the blocked fetch did not finish after it was released")
	}
	if v := getUpdate(t, m); v.Latest != "1.0.9" {
		t.Errorf("latest after the late fetch = %q, want 1.0.9", v.Latest)
	}
}

func TestUpdateOverlappingChecksFetchOnce(t *testing.T) {
	t.Setenv(updateOffEnv, "")
	b := newBlockingReleases("v1.0.9")
	m := newTestManager(t)
	m.releaseFetcher = b.fetch

	events := m.hub.subscribe()
	defer m.hub.unsubscribe(events)

	first := make(chan struct{})
	go func() {
		m.checkUpdates()
		close(first)
	}()
	select {
	case <-b.fetching:
	case <-time.After(5 * time.Second):
		t.Fatal("the first check did not start a fetch")
	}

	// The first fetch is still blocked, so this second check must skip at once.
	second := make(chan struct{})
	go func() {
		m.checkUpdates()
		close(second)
	}()
	select {
	case <-second:
	case <-time.After(5 * time.Second):
		t.Fatal("an overlapping check waited for the fetch in flight instead of skipping")
	}
	if n := b.count(); n != 1 {
		t.Errorf("overlapping checks: %d fetches, want 1", n)
	}

	close(b.release)
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("the first check did not finish")
	}
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("the first check did not publish its result")
	}
	if n := b.count(); n != 1 {
		t.Errorf("after both checks: %d fetches, want 1", n)
	}
}

// TestUpdateOffEnvStopsFetch checks the DROIDYARD_NO_UPDATE_CHECK switch: when
// it is set, checkUpdates fetches nothing; when it is empty, one fetch runs.
func TestUpdateOffEnvStopsFetch(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newTestManager(t)
	m.releaseFetcher = f.fetch

	t.Setenv(updateOffEnv, "1")
	m.checkUpdates()
	if n := f.count(); n != 0 {
		t.Errorf("%s=1: %d fetches, want 0", updateOffEnv, n)
	}

	t.Setenv(updateOffEnv, "")
	m.checkUpdates()
	if n := f.count(); n != 1 {
		t.Errorf("%s empty: %d fetches, want 1", updateOffEnv, n)
	}
}

// TestUpdateDismissWithKnownTagHidesIt checks that a dismiss naming the tag the
// page showed hides it. The "v" prefix does not matter.
func TestUpdateDismissWithKnownTagHidesIt(t *testing.T) {
	for _, body := range []string{`{"latest":"1.0.9"}`, `{"latest":"v1.0.9"}`} {
		f := &fakeReleases{tag: "v1.0.9"}
		m := newUpdateManager(t, f)
		m.checkUpdates()

		wantStatus(t, call(t, m, http.MethodPost, "/api/update/dismiss", body, nil), http.StatusOK)
		if v := getUpdate(t, m); v.Available {
			t.Errorf("dismiss %s: available = true, want false", body)
		}
	}
}

// TestUpdateDismissWithOlderTagKeepsBanner checks that a dismiss naming an
// older version than the known tag hides nothing, because the page never
// showed the newer one.
func TestUpdateDismissWithOlderTagKeepsBanner(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()

	rec := call(t, m, http.MethodPost, "/api/update/dismiss", `{"latest":"1.0.8"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var ok map[string]bool
	decode(t, rec, &ok)
	if !ok["ok"] {
		t.Errorf("dismiss answered %v, want ok true", ok)
	}

	v := getUpdate(t, m)
	if !v.Available {
		t.Error("dismiss of an older tag: available = false, want true")
	}
	if v.Latest != "1.0.9" {
		t.Errorf("dismiss of an older tag: latest = %q, want 1.0.9", v.Latest)
	}
}

// TestUpdateDismissWithoutUsableBodyHidesIt checks the old behaviour: an empty
// body, an empty object and invalid JSON all dismiss the known tag.
func TestUpdateDismissWithoutUsableBodyHidesIt(t *testing.T) {
	for _, body := range []string{"", "{}", "not json"} {
		f := &fakeReleases{tag: "v1.0.9"}
		m := newUpdateManager(t, f)
		m.checkUpdates()

		rec := call(t, m, http.MethodPost, "/api/update/dismiss", body, nil)
		wantStatus(t, rec, http.StatusOK)
		if v := getUpdate(t, m); v.Available {
			t.Errorf("dismiss with body %q: available = true, want false", body)
		}
	}
}

// TestUpdateOffEnvReportsDisabled checks that DROIDYARD_NO_UPDATE_CHECK makes
// GET /api/update report the check as off, even when the config keeps it on
// and an earlier check found a tag.
func TestUpdateOffEnvReportsDisabled(t *testing.T) {
	f := &fakeReleases{tag: "v1.0.9"}
	m := newUpdateManager(t, f)
	m.checkUpdates()
	if v := getUpdate(t, m); !v.Available {
		t.Fatal("before the env switch: available = false, want true")
	}

	t.Setenv(updateOffEnv, "1")
	v := getUpdate(t, m)
	if v.Enabled {
		t.Error("with " + updateOffEnv + "=1: enabled = true, want false")
	}
	if v.Latest != "" || v.Available {
		t.Errorf("with "+updateOffEnv+"=1: latest %q available %v, want empty and false", v.Latest, v.Available)
	}
}
