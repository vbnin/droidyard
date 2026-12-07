package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"

	"droidyard/internal/adbctl"
	"droidyard/internal/enrollprofiles"
)

// Device enrollment runs an enrollment profile on a running Google Play device.
// It is queued like the other device tasks. The token lives only in the stored
// profile and in the run's own copy of it: the answer, the task label and the
// task error never carry it.

// enrollTaskKind is the Task kind of a device enrollment.
const enrollTaskKind = "enroll"

// enrollPlayMarker is the part of a system image name that marks a Google Play
// image. Enrollment needs one.
const enrollPlayMarker = "playstore"

// handleDeviceEnroll serves POST /api/device/enroll {"id","profile"}. The
// profile is an id or a Server Name. It answers 202 with the task that queueEnroll
// queued. A second request while the enrollment of that device runs gets the
// same task back.
func (m *Manager) handleDeviceEnroll(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Profile string `json:"profile"`
	}
	if !decodeEnrollBody(w, r, &in) {
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.Profile == "" {
		writeError(w, http.StatusBadRequest, "profile is required")
		return
	}
	t, err := m.queueEnroll(in.ID, in.Profile)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, t)
}

// queueEnroll checks the running device deviceID (a Google Play image), the
// enrollment profile (an id or a Server Name) and the profile file, then queues
// the enrollment. Its errors are apiErrors, so writeErr answers them. The enroll
// endpoint and the auto-enroll boot hook (autoenroll.go) both use it.
func (m *Manager) queueEnroll(deviceID, profile string) (Task, error) {
	_, d, err := m.adbClient(deviceID)
	if err != nil {
		return Task{}, err
	}
	if !strings.Contains(d.Image, enrollPlayMarker) {
		return Task{}, httpError(http.StatusBadRequest, "device %s does not use a Google Play image; enrollment needs one", d.Name)
	}

	m.profMu.Lock()
	loadErr := m.profLoadErr
	m.profMu.Unlock()
	if loadErr != nil {
		return Task{}, httpError(http.StatusServiceUnavailable, "%s", enrollFileUnreadable)
	}
	p, ok := m.enrollProfile(profile)
	if !ok {
		return Task{}, httpError(http.StatusNotFound, "no enrollment profile with that id or server name")
	}

	label := "Enroll " + d.Name + " with " + p.Name
	return m.enqueue(enrollTaskKind, label, enrollTaskKey(d.ID), m.enrollDeviceTask(d.ID, p)), nil
}

// enrollTaskKey is the task key of the enrollment of one device.
func enrollTaskKey(deviceID string) string {
	return "enroll:" + deviceID
}

// enrollDeviceTask returns the work of one enrollment. p is a copy of the
// profile taken when the task was queued, so a delete after that does not stop
// the run. The device shows as enrolling while the run goes on, and as failed when
// it ends with an error or a cancel (devstatus.go, enrollment overlay). This wraps
// runEnrollDevice, which is used by the manual enroll and by auto-enroll alike.
func (m *Manager) enrollDeviceTask(deviceID string, p enrollprofiles.Profile) taskFunc {
	return func(ctx context.Context, progress func(step string, done, total int64)) error {
		seq := m.beginEnrollOverlay(deviceID)
		err := m.runEnrollDevice(ctx, deviceID, p, progress)
		if err == nil {
			m.setEnrollProfile(deviceID, p.Name, seq)
		}
		m.endEnrollOverlay(deviceID, seq, err)
		return err
	}
}

// errEnrollSuperseded is what setEnrollProfile stops on when run seq no longer
// owns the device's overlay: a stop, wipe or delete dropped it, or a newer run
// replaced it. Such a run must not write its name back.
var errEnrollSuperseded = errors.New("enrollment run no longer owns the device")

// setEnrollProfile records the name of the profile whose enrollment of device
// id succeeded. A failed or cancelled run never calls it, so an older name stays.
// It writes only while run seq still owns the device's overlay. The check and the
// write run under mu (commit), so a wipe that clears the name cannot interleave.
func (m *Manager) setEnrollProfile(id, name string, seq uint64) {
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 || !m.ownsEnrollOverlay(id, seq) {
			return errEnrollSuperseded
		}
		(*devs)[i].EnrollProfile = name
		return nil
	})
	if err != nil && !errors.Is(err, errEnrollSuperseded) {
		log.Printf("record enrollment profile of device %s: %v", id, err)
	}
}

// runEnrollDevice is the work of one enrollment (see enrollDeviceTask). When the
// run starts it checks the saved token again (a hand-edited file can hold
// anything) and reads the device again: the device may have stopped, or another
// start may have given it another emulator port. The link is built here, from the
// checked token.
func (m *Manager) runEnrollDevice(ctx context.Context, deviceID string, p enrollprofiles.Profile, progress func(step string, done, total int64)) error {
	token, err := enrollprofiles.ExtractToken(p.Token)
	if err != nil {
		return errors.New("the saved enrollment profile has an invalid token: " + err.Error())
	}
	c, d, err := m.adbClient(deviceID)
	if err != nil {
		return errors.New("the device can no longer be enrolled: " + err.Error())
	}
	if !strings.Contains(d.Image, enrollPlayMarker) {
		return errors.New("the device " + d.Name + " does not use a Google Play image; enrollment needs one")
	}
	report := func(step string) {
		log.Printf("enroll %s: %s", d.Name, step)
		// A zero total with a step sets the task's Step (tasks.go).
		progress(step, 0, 0)
	}
	m.enrollRelayStep(ctx, c, d.ID, d.Name, report)
	err = c.Enroll(ctx, enrollprofiles.Link(token), report, adbctl.EnrollOptions{})
	if err != nil {
		return errors.New(redactEnrollToken(err.Error(), token))
	}
	return nil
}

// enrollRelayStep turns the IPv4 relay on when the device has it off, because
// the device needs it to keep talking to Google. It runs before the link is
// opened. The result is reported as a step. A failure is reported too, and the
// enrollment goes on without the relay. The relay is left on afterwards, as
// handleDeviceRelay leaves it. The caller does not hold relayMu.
func (m *Manager) enrollRelayStep(ctx context.Context, c *adbctl.Client, deviceID, name string, report func(string)) {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	m.mu.Lock()
	i := indexOf(m.devices, deviceID)
	// A device that is gone is not turned on.
	on := i < 0 || m.devices[i].IPv4Relay
	m.mu.Unlock()
	if on {
		return
	}
	act := m.beginActivity(actDeviceRelay, name, "")
	rctx, cancel := context.WithTimeout(ctx, opShortTimeout)
	defer cancel()
	_, err := m.enableRelayLocked(rctx, c, deviceID)
	if err != nil {
		log.Printf("enroll %s: IPv4 relay: %v", name, err)
		m.finishActivity(act, err, "")
		report("Could not turn on the IPv4 relay (continuing without it)")
		return
	}
	m.finishActivity(act, nil, "relay on")
	report("Turned on the IPv4 relay")
}

// cancelEnrollTask cancels the enrollment of a device that is queued or
// running. It is called when the device stops or is deleted, so the run does
// not keep driving an emulator that is off or that another device now uses.
func (m *Manager) cancelEnrollTask(deviceID string) {
	key := enrollTaskKey(deviceID)
	m.mu.Lock()
	taskID := ""
	for id, r := range m.queue.active {
		if r.key == key {
			taskID = id
			break
		}
	}
	m.mu.Unlock()
	if taskID == "" {
		return
	}
	if _, err := m.cancelTask(taskID); err != nil && !errors.Is(err, errTaskFinished) {
		log.Printf("cancel enrollment of device %s: %v", deviceID, err)
	}
}

// redactEnrollToken replaces the token in an error text. The engine redacts the
// link itself, but a command output could still echo the token.
func redactEnrollToken(msg, token string) string {
	return strings.ReplaceAll(msg, token, "<token>")
}
