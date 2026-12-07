package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// holdFreeDiskOnce makes the first free-disk read of m block until release is
// closed. Creates and clones read free disk after they reserve their name and
// before they save the device. Config saves do not read it, so only the
// in-flight operation is held. The returned entered channel is closed when the
// read starts.
func holdFreeDiskOnce(m *Manager) (entered <-chan struct{}, release chan struct{}) {
	enteredCh := make(chan struct{})
	release = make(chan struct{})
	var once sync.Once
	m.freeBytes = func(string) (int64, error) {
		once.Do(func() {
			close(enteredCh)
			<-release
		})
		return 100 << 30, nil
	}
	return enteredCh, release
}

// awaitEntered waits until the held operation has reached its disk read. On a
// timeout it releases the operation and fails the test.
func awaitEntered(t *testing.T, entered <-chan struct{}, release chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("the operation never reached its disk check")
	}
}

// avdFolderPatch returns a config patch that sets avdPath to target, and the
// config it would produce from prev.
func avdFolderPatch(t *testing.T, prev Config, target string) (configPatch, Config) {
	t.Helper()
	in := configPatch{AVDPath: &target}
	next, err := in.apply(prev)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	return in, next
}

// The first check in handleSetConfig runs under m.mu, then checkConfigChange
// runs with the lock released. A device created in that gap is only in
// m.devices afterwards, so the final check under the save lock must see it.
// This test runs both checks with the state changed in between.
func TestAVDFolderFinalCheckSeesDeviceAddedAfterFirstCheck(t *testing.T) {
	m := newTestManager(t)
	target := filepath.Join(t.TempDir(), "moved")

	m.mu.Lock()
	defer m.mu.Unlock()
	in, next := avdFolderPatch(t, m.cfg, target)
	if m.avdFolderBlockedLocked(in, m.cfg, next) {
		t.Fatal("first check blocked a change while no device exists")
	}

	// A device is created between the two locked sections.
	m.devices = append(m.devices, Device{Name: "pixel-8"})

	if !m.avdFolderBlockedLocked(in, m.cfg, next) {
		t.Error("final check let avdPath change while a device exists in the old folder")
	}
}

// A name reserved by a batch or an agent is a device that is being made. Its
// AVD may not be on disk or in m.devices yet, so it blocks the change too.
func TestAVDFolderFinalCheckCountsReservedName(t *testing.T) {
	m := newTestManager(t)
	target := filepath.Join(t.TempDir(), "moved")

	m.mu.Lock()
	defer m.mu.Unlock()
	in, next := avdFolderPatch(t, m.cfg, target)
	if m.avdFolderBlockedLocked(in, m.cfg, next) {
		t.Fatal("check blocked a change with no devices and no reservations")
	}

	m.resMu.Lock()
	m.reservedNames["pixel-batch-1"] = true
	m.resMu.Unlock()

	if !m.avdFolderBlockedLocked(in, m.cfg, next) {
		t.Error("a reserved name did not block the avdPath change")
	}
}

// Setting avdPath to the value it already has is not a change, even when a
// device exists or a name is reserved.
func TestAVDFolderSameValueNotBlockedByDevicesOrReservations(t *testing.T) {
	m := newTestManager(t)
	same := filepath.Join(t.TempDir(), "same")

	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg.AVDPath = same
	m.devices = []Device{{Name: "pixel-8"}}
	m.resMu.Lock()
	m.reservedNames["pixel-batch-1"] = true
	m.resMu.Unlock()

	in, next := avdFolderPatch(t, m.cfg, same)
	if m.avdFolderBlockedLocked(in, m.cfg, next) {
		t.Error("re-sending the current avdPath was refused")
	}
}

// Over HTTP: while a name is reserved the change answers 409 and saves
// nothing. Releasing the reservation lets the same change through.
func TestAVDPathChangeRefusedWhileNameReserved(t *testing.T) {
	m := newTestManager(t)
	target := filepath.Join(t.TempDir(), "moved")

	names, err := m.planBatchNames("race-pixel", 1)
	if err != nil {
		t.Fatalf("planBatchNames: %v", err)
	}
	rec := postAVDPath(t, m, target)
	wantStatus(t, rec, http.StatusConflict)
	if m.cfg.AVDPath != "" {
		t.Errorf("refused change was saved: avdPath = %q", m.cfg.AVDPath)
	}

	m.releaseNames(names...)
	wantStatus(t, postAVDPath(t, m, target), http.StatusOK)
	if m.cfg.AVDPath != target {
		t.Errorf("avdPath = %q, want %q", m.cfg.AVDPath, target)
	}
}

// A single create that is in flight has reserved its name but has not yet
// appended its device to m.devices. Its folder check has passed, so the create
// goes ahead in the folder in use. A config POST that changes avdPath in that
// window answers 409 and saves nothing. The create is held at its free-disk
// read, which runs after the reservation and before the device is saved.
func TestAVDPathChangeRefusedWhileCreateInFlight(t *testing.T) {
	m, _ := newTestServer(t)
	target := filepath.Join(t.TempDir(), "moved")

	entered, release := holdFreeDiskOnce(m)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- call(t, m, http.MethodPost, "/api/device/create", createBody("inflight-pixel", 2048, 6), nil)
	}()
	awaitEntered(t, entered, release)

	rec := postAVDPath(t, m, target)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["error"] != avdFolderInUseMsg {
		t.Errorf("message %q, want %q", out["error"], avdFolderInUseMsg)
	}
	m.mu.Lock()
	saved := m.cfg.AVDPath
	m.mu.Unlock()
	if saved != "" {
		t.Errorf("refused change was saved: avdPath = %q", saved)
	}

	close(release)
	wantStatus(t, <-done, http.StatusOK)
	m.mu.Lock()
	n := len(m.devices)
	m.mu.Unlock()
	if n != 1 {
		t.Errorf("devices after the create = %d, want 1", n)
	}
}

// A clone in flight answers a config POST that changes avdPath with 409 and
// saves nothing. This test passes with or without the clone reservation. The
// source device stays in m.devices for the whole clone, and delete takes
// allocMu, so the source already blocks the change. The reservation is kept
// only to match createDevice. TestAVDPathChangeRefusedWhileCreateInFlight is
// the test that depends on the reservation.
func TestAVDPathChangeRefusedWhileCloneInFlight(t *testing.T) {
	m, _ := newTestServer(t)
	src := stoppedDevice(t, m, "clone-src")
	target := filepath.Join(t.TempDir(), "moved")

	entered, release := holdFreeDiskOnce(m)
	done := make(chan error, 1)
	go func() {
		_, err := m.cloneDevice(src.ID, "inflight-copy")
		done <- err
	}()
	awaitEntered(t, entered, release)

	rec := postAVDPath(t, m, target)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["error"] != avdFolderInUseMsg {
		t.Errorf("message %q, want %q", out["error"], avdFolderInUseMsg)
	}
	m.mu.Lock()
	saved := m.cfg.AVDPath
	m.mu.Unlock()
	if saved != "" {
		t.Errorf("refused change was saved: avdPath = %q", saved)
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("clone: %v", err)
	}
	m.mu.Lock()
	n := len(m.devices)
	m.mu.Unlock()
	if n != 2 {
		t.Errorf("devices after the clone = %d, want 2", n)
	}
}

// An agent create in flight has planned and reserved its name, through
// planBatchNames, and is about to clone the template. A config POST that
// changes avdPath in that window answers 409 and saves nothing. This test
// passes with or without the clone reservation: planBatchNames already reserves
// the name before any AVD write.
func TestAVDPathChangeRefusedWhileAgentCreateInFlight(t *testing.T) {
	m, _ := agentDevSetup(t)
	token := agentTokenFor(t, m, "bot")
	target := filepath.Join(t.TempDir(), "moved")

	entered, release := holdFreeDiskOnce(m)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- agentCallAs(t, m, token, http.MethodPost, "/api/agent/devices",
			`{"template":"pixel-template","label":"flight","wait":false}`)
	}()
	awaitEntered(t, entered, release)

	rec := postAVDPath(t, m, target)
	wantStatus(t, rec, http.StatusConflict)
	var out map[string]string
	decode(t, rec, &out)
	if out["error"] != avdFolderInUseMsg {
		t.Errorf("message %q, want %q", out["error"], avdFolderInUseMsg)
	}
	m.mu.Lock()
	saved := m.cfg.AVDPath
	m.mu.Unlock()
	if saved != "" {
		t.Errorf("refused change was saved: avdPath = %q", saved)
	}

	close(release)
	wantStatus(t, <-done, http.StatusAccepted)
}
