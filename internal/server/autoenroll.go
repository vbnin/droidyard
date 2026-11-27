package server

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"
)

// Auto-enroll: a create, batch or clone request can name an enrollment profile.
// The device runs that enrollment once, at its first boot. The request is
// checked before anything is made, so a refused request creates nothing. The
// profile is stored by id, so a later rename does not change it. A profile
// deleted before the boot is logged and skipped.

// checkAutoEnroll checks the autoEnroll field of a request. ref is a profile id
// or Server Name, and "" means none. image is the image the device will use.
// It returns the profile id to store, or "" when none was asked for. The checks
// match the enroll endpoint: an unknown profile answers 404, and an image
// without Google Play answers 400.
func (m *Manager) checkAutoEnroll(ref, image string) (string, error) {
	if ref == "" {
		return "", nil
	}
	if !strings.Contains(image, enrollPlayMarker) {
		return "", httpError(http.StatusBadRequest, "auto-enroll needs a Google Play image; image %q does not have one", image)
	}
	m.profMu.Lock()
	loadErr := m.profLoadErr
	m.profMu.Unlock()
	if loadErr != nil {
		return "", httpError(http.StatusServiceUnavailable, "%s", enrollFileUnreadable)
	}
	p, ok := m.enrollProfile(ref)
	if !ok {
		return "", httpError(http.StatusNotFound, "no enrollment profile with that id or server name")
	}
	return p.ID, nil
}

// autoEnrollTiming sets the waits of the boot hook. Production uses
// defaultAutoEnrollTiming. Tests shorten it.
type autoEnrollTiming struct {
	poll   time.Duration // between two checks while waiting
	limit  time.Duration // longest wait for the launcher; then the enroll is queued anyway
	settle time.Duration // pause after the launcher is up, before the enroll is queued
}

var defaultAutoEnrollTiming = autoEnrollTiming{
	poll:   3 * time.Second,
	limit:  3 * time.Minute,
	settle: 20 * time.Second,
}

// autoEnrollProbeTimeout bounds each adb call of the readiness check.
const autoEnrollProbeTimeout = 10 * time.Second

// applyAutoEnroll starts the enrollment that a device was made with. It is called
// at every boot (markRunning) and returns at once unless the device is running
// and AutoEnroll is set. The wait for the device runs in its own goroutine, so
// markRunning does not block: see autoEnrollWhenReady.
func (m *Manager) applyAutoEnroll(id string) {
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var d Device
	if i >= 0 {
		d = m.devices[i]
	}
	m.mu.Unlock()
	if i < 0 || d.State != DeviceRunning || d.AutoEnroll == "" {
		return
	}
	go m.autoEnrollWhenReady(d, defaultAutoEnrollTiming)
}

// autoEnrollWhenReady waits until the boot of d has finished and the launcher is
// up, then settles, then queues the enrollment. Play services answer "Something
// went wrong" when an enrollment starts too early, so the launcher is the signal.
// If the launcher does not come up within w.limit, the enrollment is queued
// anyway. Every step checks that the same boot is still running (same PID). A
// device that stops or is deleted keeps its field, so the next boot tries again.
//
// The field is cleared and saved before anything is queued, so the enrollment
// runs once even if the run fails. If the save fails, nothing is queued and the
// next boot tries again. The outcome is logged. It carries no token.
//
// queueEnroll does not wait for the enrollment: enqueue returns at once, and the
// queue runs the task in its own goroutine.
func (m *Manager) autoEnrollWhenReady(d Device, w autoEnrollTiming) {
	deadline := time.Now().Add(w.limit)
	for {
		if !m.bootStillCurrent(d.ID, d.PID) {
			return
		}
		if m.launcherReady(d.ID) {
			break
		}
		if !time.Now().Before(deadline) {
			log.Printf("device %s: launcher not up after %s; queuing auto-enroll anyway", d.Name, w.limit)
			break
		}
		if !m.autoEnrollPause(d, w.poll, w) {
			return
		}
	}
	if !m.autoEnrollPause(d, w.settle, w) {
		return
	}
	m.queueAutoEnroll(d)
}

// bootStillCurrent reports whether device id is still running the boot that
// had PID pid. A stopped, deleted or restarted device is not current.
func (m *Manager) bootStillCurrent(id string, pid int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	return i >= 0 && m.devices[i].State == DeviceRunning && m.devices[i].PID == pid
}

// launcherReady reports whether the device has booted and shows the launcher.
// Any adb error counts as not ready, and the caller keeps waiting.
func (m *Manager) launcherReady(id string) bool {
	c, _, err := m.adbClient(id)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), autoEnrollProbeTimeout)
	defer cancel()
	boot, err := c.R.Run(ctx, c.Serial, "shell", "getprop", "sys.boot_completed")
	if err != nil || strings.TrimSpace(boot) != "1" {
		return false
	}
	top, err := c.R.Run(ctx, c.Serial, "shell", "dumpsys activity activities | grep -m1 topResumedActivity")
	return err == nil && strings.Contains(top, "Launcher")
}

// autoEnrollPause waits for dur in steps of at most w.poll. It returns false when
// the server is stopping or the boot of d is no longer current, so the caller
// gives up at once.
func (m *Manager) autoEnrollPause(d Device, dur time.Duration, w autoEnrollTiming) bool {
	end := time.Now().Add(dur)
	for {
		left := time.Until(end)
		if left <= 0 {
			return true
		}
		step := left
		if w.poll > 0 && step > w.poll {
			step = w.poll
		}
		t := time.NewTimer(step)
		select {
		case <-t.C:
		case <-m.stopCh:
			t.Stop()
			return false
		}
		if !m.bootStillCurrent(d.ID, d.PID) {
			return false
		}
	}
}

// queueAutoEnroll clears the field of the boot d and queues its enrollment. The
// field is cleared only while the same boot is running, in the same step as the
// check, so a device stopped at this moment keeps its field.
func (m *Manager) queueAutoEnroll(d Device) {
	profile := d.AutoEnroll
	cleared := false
	if _, err := m.update(d.ID, func(x *Device) {
		if x.State == DeviceRunning && x.PID == d.PID && x.AutoEnroll == profile {
			x.AutoEnroll = ""
			cleared = true
		}
	}); err != nil {
		log.Printf("device %s: auto-enroll not queued: clearing the setting failed: %v", d.Name, err)
		return
	}
	if !cleared {
		return
	}
	t, err := m.queueEnroll(d.ID, profile)
	if err != nil {
		log.Printf("device %s: auto-enroll not queued: %v", d.Name, err)
		return
	}
	log.Printf("device %s: auto-enroll queued as task %s", d.Name, t.ID)
}
