package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNonLoopbackListenMessageMentionsToken(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/config", `{"listen":"0.0.0.0:9001"}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	var e map[string]string
	decode(t, rec, &e)
	if !strings.Contains(e["error"], "Network access needs an access token. Create one first.") {
		t.Errorf("error = %q", e["error"])
	}
	if m.cfg.Listen != "" {
		t.Errorf("listen was saved: %q", m.cfg.Listen)
	}
}

func TestSavedListenIsUsedWhenNoExplicitAddress(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m.listen != defaultListen {
		t.Fatalf("default listen = %q, want %q", m.listen, defaultListen)
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"listen":"127.0.0.1:9123"}`, nil), http.StatusOK)
	// The active address does not move until a restart.
	if m.listen != defaultListen {
		t.Errorf("active listen changed to %q before a restart", m.listen)
	}

	saved, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if saved.listen != "127.0.0.1:9123" {
		t.Errorf("saved listen not used: %q", saved.listen)
	}
	// An explicit address beats the saved one.
	explicit, err := New(Options{Root: root, Listen: "127.0.0.1:9124"})
	if err != nil {
		t.Fatal(err)
	}
	if explicit.listen != "127.0.0.1:9124" {
		t.Errorf("explicit listen = %q", explicit.listen)
	}
	// A cleared setting falls back to the default.
	wantStatus(t, call(t, saved, http.MethodPost, "/api/config", `{"listen":""}`, nil), http.StatusOK)
	cleared, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.listen != defaultListen {
		t.Errorf("cleared listen = %q, want default", cleared.listen)
	}
}

func TestSavedNonLoopbackListenIsIgnored(t *testing.T) {
	root := t.TempDir()
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a hand-edited state file: checkListen must still refuse it.
	m.mu.Lock()
	m.cfg.Listen = "0.0.0.0:9001"
	err = m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.listen != defaultListen {
		t.Errorf("listen = %q, want the default", reloaded.listen)
	}
}

func TestRestartHandlerAsksForShutdownThenReexec(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var execs atomic.Int32
	m.reexec = func() error { execs.Add(1); return nil }
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	base := "http://" + addr
	waitForAPI(t, base)

	resp, err := http.Post(base+"/api/server/restart", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if err := waitForReturn(t, errc); err != nil {
		t.Fatalf("ListenAndServe: %v", err)
	}
	if execs.Load() != 1 {
		t.Errorf("reexec called %d times, want 1", execs.Load())
	}
}

func TestStopDoesNotReexec(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var execs atomic.Int32
	m.reexec = func() error { execs.Add(1); return nil }
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	base := "http://" + addr
	waitForAPI(t, base)
	resp, err := http.Post(base+"/api/server/stop", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if err := waitForReturn(t, errc); err != nil {
		t.Fatal(err)
	}
	if execs.Load() != 0 {
		t.Errorf("stop called reexec")
	}
}

func TestRestartReportsReexecFailure(t *testing.T) {
	addr := freeAddr(t)
	m, err := New(Options{Listen: addr, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	m.reexec = func() error { return errors.New("boom") }
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(context.Background()) }()
	waitForAPI(t, "http://"+addr)
	m.requestRestart()
	if err := waitForReturn(t, errc); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v, want the exec failure", err)
	}
}

func TestRestartRouteRejectsGet(t *testing.T) {
	m := newTestManager(t)
	wantStatus(t, call(t, m, http.MethodGet, "/api/server/restart", "", nil), http.StatusMethodNotAllowed)
}

func TestHistoryRetentionTakesEffectWithoutRestart(t *testing.T) {
	m := newTestManager(t)
	if got := m.cfg.HistoryDays; got != defaultHistoryDays {
		t.Fatalf("default historyDays = %d", got)
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"historyDays":7}`, nil), http.StatusOK)
	rec := call(t, m, http.MethodGet, "/api/history", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var h struct {
		RetentionDays int `json:"retentionDays"`
	}
	decode(t, rec, &h)
	if h.RetentionDays != 7 {
		t.Errorf("retentionDays = %d, want 7", h.RetentionDays)
	}
}

func TestQuiesceWaitsForDeviceBatch(t *testing.T) {
	m := newTestManager(t)
	old := quiesceTimeout
	quiesceTimeout = 5 * time.Second
	t.Cleanup(func() { quiesceTimeout = old })

	loopsDone := make(chan struct{})
	close(loopsDone)
	m.batchWG.Add(1)
	returned := make(chan struct{})
	go func() {
		m.quiesce(loopsDone)
		close(returned)
	}()
	select {
	case <-returned:
		t.Fatal("quiesce returned while a device batch was still running")
	case <-time.After(200 * time.Millisecond):
	}
	m.batchWG.Done()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("quiesce did not return after the device batch finished")
	}
}

// A background loop that never stops must not stop quiesce from taking allocMu:
// after the timeout, the later steps still run, and with no batch running and
// allocMu free, quiesce holds allocMu when it returns.
func TestQuiesceTakesAllocMuAfterLoopsTimeout(t *testing.T) {
	m := newTestManager(t)
	old := quiesceTimeout
	quiesceTimeout = 100 * time.Millisecond
	t.Cleanup(func() { quiesceTimeout = old })

	loopsDone := make(chan struct{}) // never closed
	start := time.Now()
	returned := make(chan struct{})
	go func() {
		m.quiesce(loopsDone)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("quiesce waited past its timeout for the background loops")
	}
	if waited := time.Since(start); waited < quiesceTimeout {
		t.Errorf("quiesce returned after %s, before its %s timeout", waited, quiesceTimeout)
	}
	if m.allocMu.TryLock() {
		m.allocMu.Unlock()
		t.Fatal("quiesce did not take allocMu after the loops timed out")
	}
}

func TestQuiesceGivesUpOnStuckDeviceBatch(t *testing.T) {
	m := newTestManager(t)
	old := quiesceTimeout
	quiesceTimeout = 100 * time.Millisecond
	t.Cleanup(func() { quiesceTimeout = old })

	loopsDone := make(chan struct{})
	close(loopsDone)
	m.batchWG.Add(1)
	// Runs before the quiesceTimeout restore above, and releases the wait helper.
	t.Cleanup(m.batchWG.Done)

	start := time.Now()
	returned := make(chan struct{})
	go func() {
		m.quiesce(loopsDone)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("quiesce waited past its timeout for a stuck device batch")
	}
	if waited := time.Since(start); waited < quiesceTimeout {
		t.Errorf("quiesce returned after %s, before its %s timeout", waited, quiesceTimeout)
	}
}
