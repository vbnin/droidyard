package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Agent device routes (/api/agent/devices...). An agent clones an approved
// template, leases the clone, and sees only the devices it leased. The checks
// run inside agentHandler, which also refuses every request while agent access
// is off.

const (
	// agentCreateWait is how long POST /api/agent/devices waits for a ready device.
	agentCreateWait = 180 * time.Second
	// agentWaitDefaultSec and agentWaitMaxSec bound timeoutSec of the wait route.
	agentWaitDefaultSec = 120
	agentWaitMaxSec     = 300
	// agentLabelMax is the most characters a label keeps.
	agentLabelMax     = 12
	agentDefaultLabel = "dev"
	// agentTTLDefaultMin is the default lease in minutes (capped by the config max).
	agentTTLDefaultMin = 60
	// agentWaitPoll is how often a wait looks at the device.
	agentWaitPoll = 200 * time.Millisecond
	// maxAgentDevicesPerOwner caps the devices one token holds, in any state.
	maxAgentDevicesPerOwner = 8
)

// Test seams. The package tests replace these to fail the lease save, or to fill
// the running slots between the capacity check and the start. Production code
// keeps the defaults.
var (
	agentSetLease = func(m *Manager, id string, fn func(d *Device)) (Device, error) {
		return m.update(id, fn)
	}
	agentStartDevice = func(m *Manager, id string, window bool) (Device, error) {
		return m.startDevice(id, window)
	}
)

// agentCreateRequest is the body of POST /api/agent/devices. TTLMinutes,
// Headless and Wait are pointers: nil means the default.
type agentCreateRequest struct {
	Template   string `json:"template"`
	Label      string `json:"label"`
	TTLMinutes *int   `json:"ttlMinutes"`
	Headless   *bool  `json:"headless"`
	Wait       *bool  `json:"wait"`
}

// agentDeviceJSON is a device as an agent sees it.
type agentDeviceJSON struct {
	Name         string    `json:"name"`
	ID           string    `json:"id"`
	Phase        string    `json:"phase"`
	State        string    `json:"state"`
	Serial       string    `json:"serial"`
	AdbSerial    string    `json:"adbSerial"`
	LeaseExpires time.Time `json:"leaseExpires"`
	SecondsLeft  int       `json:"secondsLeft"`
	Template     string    `json:"template"`
	Image        string    `json:"image"`
	Error        string    `json:"error"`
}

// agentFailure is a device view that answers an error: the view plus a code.
type agentFailure struct {
	agentDeviceJSON
	Code string `json:"code"`
}

// awaitOutcome says why awaitAgentDevice stopped waiting.
type awaitOutcome int

const (
	awaitReady awaitOutcome = iota
	awaitFailed
	awaitTimeout
	awaitGone
)

// agentPhase maps a device state to the phase an agent sees.
func agentPhase(s DeviceState) string {
	switch s {
	case DeviceStarting:
		return "booting"
	case DeviceRunning:
		return "ready"
	case DeviceError:
		return "failed"
	default:
		return "stopped"
	}
}

// agentDeviceView is the view of one device at time now. adbSerial is set only
// while the emulator runs or starts, because only then does its port mean
// something to adb.
func agentDeviceView(d Device, now time.Time) agentDeviceJSON {
	v := agentDeviceJSON{
		Name:   d.Name,
		ID:     d.ID,
		Phase:  agentPhase(d.State),
		State:  string(d.State),
		Serial: d.Serial,
		Image:  d.Image,
		Error:  d.Error,
	}
	if d.Port != 0 && (d.State == DeviceRunning || d.State == DeviceStarting) {
		v.AdbSerial = "emulator-" + strconv.Itoa(d.Port)
	}
	if d.Lease != nil {
		v.LeaseExpires = d.Lease.Expires
		v.Template = d.Lease.Template
		if left := d.Lease.Expires.Sub(now); left > 0 {
			v.SecondsLeft = int(left / time.Second)
		}
	}
	return v
}

// sanitiseAgentLabel keeps the letters, digits, dash and underscore of label,
// at most agentLabelMax of them. A label with none left is agentDefaultLabel.
func sanitiseAgentLabel(label string) string {
	var b strings.Builder
	for i := 0; i < len(label) && b.Len() < agentLabelMax; i++ {
		if isNameChar(label[i]) {
			b.WriteByte(label[i])
		}
	}
	if b.Len() == 0 {
		return agentDefaultLabel
	}
	return b.String()
}

// agentLeaseMinutes is the lease length for a request. A missing ttl, or one of
// zero or less, gives the default (60, or the max when that is smaller). A value
// above max gives max. A request never fails on its lease length.
func agentLeaseMinutes(ttl *int, maxMin int) int {
	if ttl == nil || *ttl <= 0 {
		return min(agentTTLDefaultMin, maxMin)
	}
	if *ttl > maxMin {
		return maxMin
	}
	return *ttl
}

// discardClone deletes a clone that the create route could not hand out. The
// answer already says the create failed, so a failure here is only logged.
func (m *Manager) discardClone(id, name string) {
	if _, err := m.deleteDevice(id); err != nil {
		log.Printf("agent create: delete clone %s: %v", name, err)
	}
}

// agentCodeFor maps an HTTP status to the agent error code.
func agentCodeFor(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	default:
		return "internal"
	}
}

// agentWriteErr answers an error from a device operation in the agent shape.
// An apiError keeps its status; anything else is a 500.
func agentWriteErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if !errors.As(err, &ae) {
		agentErr(w, http.StatusInternalServerError, "internal", "%s", err.Error())
		return
	}
	agentErr(w, ae.status, agentCodeFor(ae.status), "%s", ae.msg)
}

// agentDevice returns the device called name when it is leased to owner p.
// A device of another owner, or no device, gives false: the agent cannot tell
// the two apart.
func (m *Manager) agentDevice(name string, p agentPrincipal) (Device, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if p.owns(d) && strings.EqualFold(d.Name, name) {
			return d, true
		}
	}
	return Device{}, false
}

// awaitAgentDevice waits until the device is running (awaitReady), in state
// error (awaitFailed), gone (awaitGone), or until timeout, the request ends or
// the server stops (awaitTimeout). It returns the device as last seen.
func (m *Manager) awaitAgentDevice(ctx context.Context, id string, timeout time.Duration) (Device, awaitOutcome) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(agentWaitPoll)
	defer tick.Stop()
	for {
		d, ok := m.deviceCopy(id)
		if !ok {
			return Device{}, awaitGone
		}
		switch d.State {
		case DeviceRunning:
			return d, awaitReady
		case DeviceError:
			return d, awaitFailed
		}
		select {
		case <-ctx.Done():
			return d, awaitTimeout
		case <-m.stopCh:
			return d, awaitTimeout
		case <-deadline.C:
			return d, awaitTimeout
		case <-tick.C:
		}
	}
}

// agentStartClone is the locked part of the create route. It checks the
// template, the agent's device quota and the running slots, clones the template
// under a new name, saves the lease and starts the clone. agentCreateMu is held
// from the first check through the start, so a racing create sees the slot or
// the quota that the first one took. The wait for readiness is not under the
// lock. On success it returns the started device and the planned name. On
// failure it has written the answer and returns ok false. name is set as soon
// as a name is planned, so the caller can release it.
func (m *Manager) agentStartClone(w http.ResponseWriter, tplName string, p agentPrincipal, label string, ttl *int, headless bool) (started Device, name string, ok bool) {
	m.agentCreateMu.Lock()
	defer m.agentCreateMu.Unlock()

	m.mu.Lock()
	approved := false
	for _, n := range m.cfg.AgentTemplates {
		if strings.EqualFold(n, tplName) {
			approved = true
			break
		}
	}
	var tpl Device
	found := false
	active := 0
	owned := 0
	for _, d := range m.devices {
		switch d.State {
		case DeviceStarting, DeviceRunning, DeviceStopping:
			active++
		}
		if p.owns(d) {
			owned++
		}
		if !found && strings.EqualFold(d.Name, tplName) {
			tpl = d
			found = true
		}
	}
	maxRunning := m.cfg.MaxRunning
	maxLease := m.cfg.AgentMaxLeaseMin
	m.mu.Unlock()

	if !approved {
		agentErr(w, http.StatusForbidden, "forbidden", "template not approved")
		return Device{}, "", false
	}
	if !found {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", tplName)
		return Device{}, "", false
	}
	if tpl.Lease != nil {
		// A leased device is a clone of an agent, never an approved template.
		agentErr(w, http.StatusForbidden, "forbidden", "template not approved")
		return Device{}, "", false
	}
	if tpl.State != DeviceStopped || tpl.PID != 0 {
		agentErr(w, http.StatusConflict, "conflict", "template %s is %s: stop the template first", tpl.Name, tpl.State)
		return Device{}, "", false
	}
	if owned >= maxAgentDevicesPerOwner {
		agentErr(w, http.StatusConflict, "capacity", "this token already has %d devices; destroy one first", maxAgentDevicesPerOwner)
		return Device{}, "", false
	}
	if active >= maxRunning {
		agentErr(w, http.StatusConflict, "capacity", "all %d running slots are in use", maxRunning)
		return Device{}, "", false
	}

	names, err := m.planBatchNames("agent-"+label+"-"+varRand8, 1)
	if err != nil {
		agentWriteErr(w, err)
		return Device{}, "", false
	}
	name = names[0]
	// planBatchNames has reserved the name, as createDevice does before its
	// folder check, so the check runs after the reservation. The caller releases
	// the name when this returns ok false.
	if msg := m.avdFolderRefusal(); msg != "" {
		agentErr(w, http.StatusConflict, "conflict", "%s", msg)
		return Device{}, name, false
	}

	act := m.beginActivity(actAgentCreate, name, "agent")
	clone, err := m.cloneDevice(tpl.ID, name)
	m.finishActivity(act, err, "", m.emu.AVDHome)
	if err != nil {
		agentWriteErr(w, err)
		return Device{}, name, false
	}

	expires := m.now().Add(time.Duration(agentLeaseMinutes(ttl, maxLease)) * time.Minute)
	dev, err := agentSetLease(m, clone.ID, func(d *Device) {
		d.Tags = []string{"agent"}
		d.Lease = &Lease{Owner: p.Name, OwnerID: p.ID, Expires: expires, Template: tpl.Name}
	})
	if err != nil {
		// Without a lease the clone would never expire, so it goes now.
		m.discardClone(clone.ID, name)
		agentErr(w, http.StatusInternalServerError, "internal", "save the lease of %s, the device was deleted again: %s", name, err.Error())
		return Device{}, name, false
	}

	started, err = agentStartDevice(m, dev.ID, !headless)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == http.StatusConflict {
			// The slots filled after the check above: the clone is not kept.
			m.discardClone(dev.ID, name)
			agentErr(w, http.StatusConflict, "capacity", "%s", ae.msg)
			return Device{}, name, false
		}
		cur, ok := m.deviceCopy(dev.ID)
		if !ok {
			cur = dev
		}
		view := agentDeviceView(cur, m.now())
		if view.Error == "" {
			view.Error = err.Error()
		}
		writeJSON(w, http.StatusInternalServerError, agentFailure{agentDeviceJSON: view, Code: "internal"})
		return Device{}, name, false
	}
	return started, name, true
}

// handleAgentDeviceCreate serves POST /api/agent/devices. It checks the
// template and capacity, clones the template under a name of the agent's
// choosing, leases the clone and starts it.
//
// Answers: 201 with the view when the device is ready (wait true), 202 with
// the view when wait is false, 504 timeout with the view when it is not ready
// in time. A device that fails to start stays, with its lease, and the answer
// is 500 with the view and the error.
func (m *Manager) handleAgentDeviceCreate(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	var in agentCreateRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		agentErr(w, http.StatusBadRequest, "bad_request", "invalid JSON: %v", err)
		return
	}
	if strings.TrimSpace(in.Template) == "" {
		agentErr(w, http.StatusBadRequest, "bad_request", "template is required")
		return
	}
	headless := in.Headless == nil || *in.Headless
	wait := in.Wait == nil || *in.Wait
	label := sanitiseAgentLabel(in.Label)

	started, name, ok := m.agentStartClone(w, in.Template, p, label, in.TTLMinutes, headless)
	if name != "" {
		defer m.releaseNames(name)
	}
	if !ok {
		return
	}

	if !wait {
		writeJSON(w, http.StatusAccepted, agentDeviceView(started, m.now()))
		return
	}
	last, outcome := m.awaitAgentDevice(r.Context(), started.ID, agentCreateWait)
	switch outcome {
	case awaitReady:
		writeJSON(w, http.StatusCreated, agentDeviceView(last, m.now()))
	case awaitFailed:
		writeJSON(w, http.StatusInternalServerError, agentFailure{agentDeviceJSON: agentDeviceView(last, m.now()), Code: "internal"})
	case awaitGone:
		agentErr(w, http.StatusNotFound, "not_found", "device %s was removed while it started", name)
	default:
		writeJSON(w, http.StatusGatewayTimeout, agentFailure{agentDeviceJSON: agentDeviceView(last, m.now()), Code: "timeout"})
	}
}

// handleAgentDeviceList serves GET /api/agent/devices: the devices this agent
// leased, and no others.
func (m *Manager) handleAgentDeviceList(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	now := m.now()
	m.mu.Lock()
	out := []agentDeviceJSON{}
	for _, d := range m.devices {
		if p.owns(d) {
			out = append(out, agentDeviceView(d, now))
		}
	}
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

// handleAgentDeviceGet serves GET /api/agent/devices/{name}.
func (m *Manager) handleAgentDeviceGet(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	writeJSON(w, http.StatusOK, agentDeviceView(d, m.now()))
}

// agentWaitSeconds reads timeoutSec of the wait route: a whole number from 1
// to agentWaitMaxSec, or the default when it is absent.
func agentWaitSeconds(raw string) (int, bool) {
	if raw == "" {
		return agentWaitDefaultSec, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > agentWaitMaxSec {
		return 0, false
	}
	return n, true
}

// handleAgentDeviceWait serves GET /api/agent/devices/{name}/wait?timeoutSec=.
// It long-polls until the device is ready or failed, or until the timeout. The
// answer is 200 with the current view in every case except an unknown device.
func (m *Manager) handleAgentDeviceWait(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	release, ok := m.agentAcquire(w, p)
	if !ok {
		return
	}
	defer release()
	sec, ok := agentWaitSeconds(r.URL.Query().Get("timeoutSec"))
	if !ok {
		agentErr(w, http.StatusBadRequest, "bad_request", "timeoutSec must be a whole number from 1 to %d", agentWaitMaxSec)
		return
	}
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	last, outcome := m.awaitAgentDevice(r.Context(), d.ID, time.Duration(sec)*time.Second)
	if outcome == awaitGone {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	writeJSON(w, http.StatusOK, agentDeviceView(last, m.now()))
}
