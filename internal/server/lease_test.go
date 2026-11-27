package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// setLease saves a lease on one device, as the agent API will.
func setLease(t *testing.T, m *Manager, id string, lease *Lease) {
	t.Helper()
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return fmt.Errorf("no device %s", id)
		}
		(*devs)[i].Lease = lease
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// expiredLease is a lease that ended a minute ago on the manager's clock.
func expiredLease(m *Manager) *Lease {
	return &Lease{Owner: "tester", Expires: m.now().Add(-time.Minute), Template: "pixel-template"}
}

// avdOnDiskAt reports whether the AVD's .ini file is in the AVD home.
func avdOnDiskAt(m *Manager, name string) bool {
	_, err := os.Stat(filepath.Join(m.emu.AVDHome, name+".ini"))
	return err == nil
}

func TestLeaseBoundaryAndOwner(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	var none Device
	if none.leaseExpired(now) || none.leaseOwner() != "" {
		t.Error("a device without a lease reports an expiry or an owner")
	}
	atEnd := Device{Lease: &Lease{Owner: "bot", Expires: now}}
	if !atEnd.leaseExpired(now) {
		t.Error("a lease that ends exactly now is not expired")
	}
	later := Device{Lease: &Lease{Owner: "bot", Expires: now.Add(time.Second)}}
	if later.leaseExpired(now) {
		t.Error("a lease that ends a second from now is expired")
	}
	if atEnd.leaseOwner() != "bot" {
		t.Errorf("owner = %q, want bot", atEnd.leaseOwner())
	}
}

func TestLeaseExpiredStoppedDeviceIsDeleted(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "leased")
	setLease(t, m, d.ID, expiredLease(m))
	if !avdOnDiskAt(m, "leased") {
		t.Fatal("precondition: the AVD is not on disk")
	}

	m.leaseTick()

	if _, ok := deviceByID(m, d.ID); ok {
		t.Fatal("the expired leased device still exists")
	}
	if avdOnDiskAt(m, "leased") {
		t.Error("the AVD files are still on disk")
	}
	if _, ok := findActivity(activityEntries(t, m), actAgentExpire, "leased", activitySuccess); !ok {
		t.Error("no agent-expire success entry")
	}
}

func TestLeaseUnexpiredStaysAndBoundaryExpires(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "fresh")
	setLease(t, m, d.ID, &Lease{Owner: "tester", Expires: m.now().Add(time.Hour), Template: "pixel-template"})

	m.leaseTick()

	if _, ok := deviceByID(m, d.ID); !ok {
		t.Fatal("a device with an unexpired lease was deleted")
	}
	if !avdOnDiskAt(m, "fresh") {
		t.Error("the AVD of an unexpired lease was removed")
	}
	if _, ok := findActivity(activityEntries(t, m), actAgentExpire, "fresh", activitySuccess); ok {
		t.Error("an agent-expire entry was written for an unexpired lease")
	}
}

func TestDeviceWithoutLeaseIsNeverTouched(t *testing.T) {
	m, _ := newTestServer(t)
	stopped := createViaAPI(t, m, "manual-stopped")
	running := createViaAPI(t, m, "manual-running")
	// Both are old: age alone must not make the checker act.
	err := m.commit(func(devs *[]Device) error {
		for i := range *devs {
			(*devs)[i].CreatedAt = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	started := runViaAPI(t, m, running.ID)
	waitFor(t, m, running.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	m.leaseTick()

	if _, ok := deviceByID(m, stopped.ID); !ok || !avdOnDiskAt(m, "manual-stopped") {
		t.Error("a stopped device without a lease was deleted")
	}
	got, ok := deviceByID(m, running.ID)
	if !ok || got.State != DeviceRunning || got.PID != started.PID {
		t.Errorf("a running device without a lease was changed: %+v (present %v)", got, ok)
	}
	for _, name := range []string{"manual-stopped", "manual-running"} {
		if _, found := findActivity(activityEntries(t, m), actAgentExpire, name, activitySuccess); found {
			t.Errorf("agent-expire entry for %s, which has no lease", name)
		}
	}
}

func TestLeaseRunningDeviceIsStoppedThenDeleted(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "running-leased")
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	setLease(t, m, d.ID, expiredLease(m))

	m.leaseTick()

	if _, ok := deviceByID(m, d.ID); ok {
		t.Fatal("the expired running device still exists")
	}
	if avdOnDiskAt(m, "running-leased") {
		t.Error("the AVD files are still on disk")
	}
	waitActivity(t, m, actDeviceStop, "running-leased", activitySuccess)
	if _, ok := findActivity(activityEntries(t, m), actAgentExpire, "running-leased", activitySuccess); !ok {
		t.Error("no agent-expire success entry")
	}
}

func TestLeaseFailedDeleteRecordsErrorAndRetries(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "stuck")
	setLease(t, m, d.ID, expiredLease(m))

	// A read-only AVD home makes removing the .ini fail.
	avdHome := m.emu.AVDHome
	if err := os.Chmod(avdHome, 0o555); err != nil {
		t.Fatal(err)
	}
	// Cleanups run last in first out: this restores the mode before the
	// temp folders are removed.
	t.Cleanup(func() { _ = os.Chmod(avdHome, 0o755) })
	probe := filepath.Join(avdHome, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err == nil {
		_ = os.Remove(probe)
		t.Skip("cannot make the AVD folder read-only here (running as root?)")
	}

	m.leaseTick()

	if _, ok := deviceByID(m, d.ID); !ok {
		t.Fatal("the device was removed although its delete failed")
	}
	if !avdOnDiskAt(m, "stuck") {
		t.Error("the AVD files were removed although the delete failed")
	}
	e, ok := findActivity(activityEntries(t, m), actAgentExpire, "stuck", activityError)
	if !ok {
		t.Fatal("no agent-expire error entry")
	}
	if e.Error == "" {
		t.Error("the agent-expire error entry has no error text")
	}

	// The next tick retries once the folder can be written again.
	if err := os.Chmod(avdHome, 0o755); err != nil {
		t.Fatal(err)
	}
	m.leaseTick()
	if _, ok := deviceByID(m, d.ID); ok {
		t.Error("the retry did not delete the device")
	}
	if _, ok := findActivity(activityEntries(t, m), actAgentExpire, "stuck", activitySuccess); !ok {
		t.Error("the retry left no agent-expire success entry")
	}
}

func TestLeaseLoopEndsExpiredLeaseAndStopsWithServer(t *testing.T) {
	oldEvery := leaseEvery
	leaseEvery = 20 * time.Millisecond
	t.Cleanup(func() { leaseEvery = oldEvery })

	m, _ := newTestServer(t)
	addr := freeAddr(t)
	m.listen = addr
	d := createViaAPI(t, m, "looped")
	setLease(t, m, d.ID, expiredLease(m))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- m.ListenAndServe(ctx) }()
	waitForAPI(t, "http://"+addr)

	waitActivity(t, m, actAgentExpire, "looped", activitySuccess)
	if _, ok := deviceByID(m, d.ID); ok {
		t.Error("the lease checker did not delete the expired device")
	}

	// The loop is part of the shutdown wait, so the server returns after cancel.
	cancel()
	if err := waitForReturn(t, errc); err != nil {
		t.Errorf("ListenAndServe: %v", err)
	}
}

// The checker's decision is taken under the lock: a lease that is not expired
// when marked is left alone, with nothing written.
func TestLeaseMarkSkipsUnexpiredLease(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "not-yet")
	setLease(t, m, d.ID, &Lease{Owner: "tester", Expires: m.now().Add(time.Hour), Template: "pixel-template"})

	got, marked, err := m.markLeaseEnding(d.ID)
	if err != nil || marked {
		t.Fatalf("mark of an unexpired lease: marked %v err %v", marked, err)
	}
	if got.ID != "" {
		t.Errorf("a copy was returned for a skipped device: %+v", got)
	}

	m.expireLease(d.ID)

	cur, ok := deviceByID(m, d.ID)
	if !ok || cur.Lease == nil || cur.Lease.Ending {
		t.Errorf("device after skipped check: %+v (present %v)", cur.Lease, ok)
	}
	if _, found := findActivity(activityEntries(t, m), actAgentExpire, "not-yet", activitySuccess); found {
		t.Error("agent-expire entry for an unexpired lease")
	}
}

// A lease already marked ending whose delete failed is retried on the next
// tick, and the mark stays set until the device is gone.
func TestLeaseEndingRetriedAfterFailedDelete(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "retry-ending")
	ending := expiredLease(m)
	ending.Ending = true
	setLease(t, m, d.ID, ending)

	avdHome := m.emu.AVDHome
	if err := os.Chmod(avdHome, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(avdHome, 0o755) })
	probe := filepath.Join(avdHome, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err == nil {
		_ = os.Remove(probe)
		t.Skip("cannot make the AVD folder read-only here (running as root?)")
	}

	m.leaseTick()

	if _, ok := deviceByID(m, d.ID); !ok {
		t.Fatal("the device was removed although its delete failed")
	}
	if e, ok := findActivity(activityEntries(t, m), actAgentExpire, "retry-ending", activityError); !ok || e.Error == "" {
		t.Fatal("no agent-expire error entry with text")
	}
	if cur, _ := deviceByID(m, d.ID); cur.Lease == nil || !cur.Lease.Ending {
		t.Errorf("lease Ending cleared by a failed delete: %+v", cur.Lease)
	}

	if err := os.Chmod(avdHome, 0o755); err != nil {
		t.Fatal(err)
	}
	m.leaseTick()
	if _, ok := deviceByID(m, d.ID); ok {
		t.Error("the retry did not delete the device marked ending")
	}
	if _, ok := findActivity(activityEntries(t, m), actAgentExpire, "retry-ending", activitySuccess); !ok {
		t.Error("the retry left no agent-expire success entry")
	}
}
