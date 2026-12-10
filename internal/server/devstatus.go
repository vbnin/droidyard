package server

import (
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"droidyard/internal/adbctl"
)

// Device status: whether a running device reaches the internet and whether it
// is managed. The probe asks Android itself (dumpsys connectivity, dpm
// list-owners). Measured outputs are in docs/dev/notes/device-status.md.
//
// A probe that fails gives "unknown" for that field. It never gives "no" or
// "none", because a failed call says nothing about the device.

// Values of deviceStatus.Internet and deviceStatus.Management.
const (
	internetYes     = "yes"
	internetNo      = "no"
	internetUnknown = "unknown"

	managementManaged = "managed"
	managementNone    = "none"
	managementUnknown = "unknown"
	// managementEnrolling is shown while an enrollment runs (enrollment overlay below).
	managementEnrolling = "enrolling"
)

// Details shown with the enrollment overlay.
const (
	detailEnrolling = "Enrollment is running"
	detailFailed    = "Enrollment did not finish"
)

// statusTimeout bounds each adb call of a probe.
const statusTimeout = 8 * time.Second

// deviceStatus is the last probe of one device. It is cached in memory only and
// shown in GET /api/devices. Stale is set when the device has stopped or started
// since the probe: the values are then the last known ones, and the next probe of
// a running device clears the flag.
type deviceStatus struct {
	Internet         string    `json:"internet"`
	Management       string    `json:"management"`
	ManagementDetail string    `json:"managementDetail,omitempty"`
	CheckedAt        time.Time `json:"checkedAt"`
	Stale            bool      `json:"stale,omitempty"`
	// overlay is the enrollment state of the device. It is not a probe value, so
	// it is never saved or sent. shownStatus applies it to what the list shows.
	overlay enrollOverlay
	// probedAt is the statusSeq read when the probe started. It is never saved or sent.
	probedAt uint64
}

// probeRef names a probe that statusTick keeps: its device and its probedAt.
type probeRef struct {
	id    string
	stamp uint64
}

// parseInternet reads the output of `dumpsys connectivity`. A line with a
// NetworkAgentInfo for a network that Android has validated means "yes". A
// network that is not validated, such as Wi-Fi still connecting, does not
// count. Output with the active default network line but no validated network
// means "no". Anything else, including empty output, means "unknown".
func parseInternet(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		if strings.Contains(line, "NetworkAgentInfo{network") && strings.Contains(line, "IS_VALIDATED") {
			return internetYes
		}
	}
	if strings.Contains(raw, "Active default network") {
		return internetNo
	}
	return internetUnknown
}

// parseManagement reads the output of `dpm list-owners`. One or more owner
// lines mean "managed", and the detail is the owner summary. The "no owners"
// line means "none". Empty output, or output that is neither, means "unknown".
func parseManagement(raw string) (status, detail string) {
	owners := adbctl.ParseOwners(raw)
	if len(owners) > 0 {
		return managementManaged, adbctl.OwnerSummary(owners)
	}
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "no owners" {
			return managementNone, ""
		}
	}
	return managementUnknown, ""
}

// probeDeviceStatus runs the two checks on a running device. The client is
// built the same way as adbClient: the Manager's emulator environment, or the
// adbRunner test hook. Each call that fails, or exits non-zero, leaves its
// field "unknown".
func (m *Manager) probeDeviceStatus(ctx context.Context, d Device) deviceStatus {
	var r adbctl.Runner = m.emu
	if m.adbRunner != nil {
		r = m.adbRunner(d)
	}
	c := adbctl.New(r, "emulator-"+strconv.Itoa(d.Port))
	// The stamp is read before the first adb call: an enrollment that ends after
	// this point is newer than the probe.
	s := deviceStatus{Internet: internetUnknown, Management: managementUnknown, CheckedAt: m.now(), probedAt: m.probeStamp()}

	if res, err := c.Exec(ctx, "dumpsys connectivity", statusTimeout); err == nil && res.ExitCode == 0 {
		s.Internet = parseInternet(res.Output)
	}
	if ctx.Err() != nil {
		return s
	}
	if res, err := c.Exec(ctx, "dpm list-owners", statusTimeout); err == nil && res.ExitCode == 0 {
		s.Management, s.ManagementDetail = parseManagement(res.Output)
	}
	return s
}

// setStatus caches the probe of a device by id. The enrollment overlay of the
// entry is kept: a probe never changes it. statusTick stores through storeProbe.
func (m *Manager) setStatus(id string, s deviceStatus) {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	m.setStatusLocked(id, s)
}

// setStatusLocked is setStatus for a caller that holds statusMu.
func (m *Manager) setStatusLocked(id string, s deviceStatus) {
	if m.statuses == nil {
		m.statuses = make(map[string]deviceStatus)
	}
	s.overlay = m.statuses[id].overlay
	m.statuses[id] = s
}

// storeProbe caches a probe of statusTick, as setStatus does, unless an enrollment
// of the device started or ended after the probe started. Such a probe is older
// than that enrollment, so the cached entry stays. It returns whether it stored s.
// A forced probe (runStatus with force) also clears a failed enrollment overlay of
// the device, in the same lock as the store, and returns whether it did.
func (m *Manager) storeProbe(id string, s deviceStatus, force bool) (stored, cleared bool) {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	if m.enrollMark[id] > s.probedAt {
		return false, false
	}
	m.setStatusLocked(id, s)
	if force {
		cleared = m.clearFailedOverlayLocked(id)
	}
	return true, cleared
}

// clearFailedOverlayLocked drops the failed enrollment overlay of device id. An
// enrolling overlay stays, because an enrollment may be running. It returns true
// when it dropped one. The caller holds statusMu.
func (m *Manager) clearFailedOverlayLocked(id string) bool {
	s, ok := m.statuses[id]
	if !ok || s.overlay.state != overlayFailed {
		return false
	}
	s.overlay = enrollOverlay{}
	m.statuses[id] = s
	return true
}

// probeStamp returns the current statusSeq. A probe reads it before it starts.
func (m *Manager) probeStamp() uint64 {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	return m.statusSeq
}

// probeOutdated reports whether an enrollment of device id started or ended after
// the probe with the given stamp started. It takes statusMu, so the caller may hold mu.
func (m *Manager) probeOutdated(id string, stamp uint64) bool {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	return m.enrollMark[id] > stamp
}

// markEnrollLocked records an enrollment start or end of device id as the newest
// event. The caller holds statusMu.
func (m *Manager) markEnrollLocked(id string) {
	m.statusSeq++
	if m.enrollMark == nil {
		m.enrollMark = make(map[string]uint64)
	}
	m.enrollMark[id] = m.statusSeq
}

// getStatus returns the cached status of a device, and false when there is none.
func (m *Manager) getStatus(id string) (deviceStatus, bool) {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	s, ok := m.statuses[id]
	return s, ok
}

// clearStatus drops the cached status of a device, and its enrollment overlay
// with it. It is for a device that is wiped or deleted, where the old values
// would mislead.
func (m *Manager) clearStatus(id string) {
	m.statusMu.Lock()
	overlay := m.statuses[id].overlay.state != ""
	delete(m.statuses, id)
	m.statusMu.Unlock()
	if overlay {
		m.hub.Publish("state", struct{}{})
	}
}

// markStatusStale keeps the cached status of a device and marks it stale, for a
// device that has stopped or started. Its enrollment overlay is dropped too: a
// stop or a start ends the enrollment shown. It returns true when an entry was
// marked now, and false when there is no entry or it was stale already.
func (m *Manager) markStatusStale(id string) bool {
	m.statusMu.Lock()
	dropped := m.dropOverlayLocked(id)
	marked := m.staleProbeLocked(id)
	m.statusMu.Unlock()
	if dropped {
		m.hub.Publish("state", struct{}{})
	}
	return marked
}

// staleProbe marks the cached probe of a device stale, as markStatusStale does,
// but leaves the enrollment overlay alone. statusTick uses it: its device list
// can be older than a start that happens during the tick, and that start's
// enrollment must not be dropped.
func (m *Manager) staleProbe(id string) bool {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	return m.staleProbeLocked(id)
}

// staleProbeLocked is staleProbe for a caller that holds statusMu.
func (m *Manager) staleProbeLocked(id string) bool {
	s, ok := m.statuses[id]
	if !ok || s.Stale {
		return false
	}
	s.Stale = true
	m.statuses[id] = s
	return true
}

// defaultStatusEvery is how often the status loop looks at the running devices.
const defaultStatusEvery = 10 * time.Second

// defaultStatusMaxAge is how old a cached status may be before the loop probes
// the device again. A status that is unknown is probed on every tick.
const defaultStatusMaxAge = 60 * time.Second

// statusLoop ticks until ctx ends or the server stops. It runs next to the
// scheduler loop and has no kick channel: a status is never needed at once.
func (m *Manager) statusLoop(ctx context.Context) {
	t := time.NewTicker(m.statusEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-t.C:
			m.statusTick(ctx)
		}
	}
}

// statusTick probes the running devices whose cached status is missing, stale,
// has an unknown field, or is older than statusMaxAge. The probes run in
// parallel. A cached status of a device that exists but is not running is marked
// stale and kept. A cached status of a device that was deleted is dropped. The
// "state" event is published once when a stored status changed (CheckedAt alone
// does not count, and a stale flag does), or a status was marked or dropped.
//
// ctx is the loop's context. Once it is done, no probe starts, and the results
// of probes already running are not stored: the server is stopping, or a caller
// no longer wants them.
func (m *Manager) statusTick(ctx context.Context) {
	m.runStatus(ctx, false)
}

// runStatus is statusTick with a choice. With force, every running device that
// has a port is probed, whatever its cached status says, and a stored probe clears
// the failed enrollment overlay of its device. statusTick never clears that overlay,
// so a failed enrollment keeps showing until a stop, a start or a forced refresh.
func (m *Manager) runStatus(ctx context.Context, force bool) {
	if ctx.Err() != nil {
		return
	}
	now := m.now()

	m.mu.Lock()
	devs := append([]Device(nil), m.devices...)
	m.mu.Unlock()

	running := make(map[string]bool)
	known := make(map[string]bool, len(devs))
	var due []Device
	for _, d := range devs {
		known[d.ID] = true
		if d.State != DeviceRunning {
			continue
		}
		running[d.ID] = true
		if d.Port == 0 {
			continue
		}
		if s, ok := m.getStatus(d.ID); !force && ok && !s.Stale && s.Internet != internetUnknown &&
			s.Management != managementUnknown && now.Sub(s.CheckedAt) <= m.statusMaxAge {
			continue
		}
		due = append(due, d)
	}

	fresh := make([]deviceStatus, len(due))
	var wg sync.WaitGroup
	for i, d := range due {
		wg.Add(1)
		go func(i int, d Device) {
			defer wg.Done()
			fresh[i] = m.probeDeviceStatus(ctx, d)
		}(i, d)
	}
	wg.Wait()
	if ctx.Err() != nil {
		// Cancelled while probing: the answers may be cut short, so none is stored.
		return
	}

	changed := false
	var unmanaged []probeRef
	for i, d := range due {
		prev, had := m.getStatus(d.ID)
		stored, cleared := m.storeProbe(d.ID, fresh[i], force)
		if !stored {
			// An enrollment of the device started or ended while this probe ran.
			// The probe is older than it, so it is dropped, and the next tick probes again.
			continue
		}
		if cleared || !had || !sameStatus(prev, fresh[i]) {
			changed = true
		}
		if fresh[i].Management == managementNone {
			unmanaged = append(unmanaged, probeRef{id: d.ID, stamp: fresh[i].probedAt})
		}
	}
	m.clearUnmanagedEnrollProfiles(unmanaged)

	m.statusMu.Lock()
	var deleted, notRunning []string
	for id := range m.statuses {
		switch {
		case !known[id]:
			deleted = append(deleted, id)
		case !running[id]:
			notRunning = append(notRunning, id)
		}
	}
	m.statusMu.Unlock()
	for _, id := range deleted {
		m.clearStatus(id)
		changed = true
	}
	for _, id := range notRunning {
		if m.staleProbe(id) {
			changed = true
		}
	}

	if changed {
		m.hub.Publish("state", struct{}{})
	}
}

// clearUnmanagedEnrollProfiles clears EnrollProfile of each device in probes whose
// fresh probe reported no management: the user unenrolled or reset the device in
// Android. A device is kept while an enrollment of it is queued or running, or
// while its status has an enrollment overlay (enrolling or failed). The probe says
// nothing about an enrollment that has not finished. A probe that an enrollment
// started or ended after it began is skipped too: its answer is older than the
// enrollment. The check and the change run under mu, so an enrollment that starts
// meanwhile cannot slip in between.
func (m *Manager) clearUnmanagedEnrollProfiles(probes []probeRef) {
	if len(probes) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := append([]Device(nil), m.devices...)
	changed := false
	for _, p := range probes {
		i := indexOf(m.devices, p.id)
		if i < 0 || m.devices[i].EnrollProfile == "" {
			continue
		}
		if m.probeOutdated(p.id, p.stamp) || m.enrollQueuedLocked(p.id) || m.hasEnrollOverlay(p.id) {
			continue
		}
		m.devices[i].EnrollProfile = ""
		changed = true
	}
	if !changed {
		return
	}
	if err := m.saveLocked(); err != nil {
		m.devices = prev
		log.Printf("clear enrollment profile names: %v", err)
		return
	}
	m.hub.Publish("state", struct{}{})
}

// enrollQueuedLocked reports whether an enrollment of device id is queued or
// running. The caller holds mu.
func (m *Manager) enrollQueuedLocked(id string) bool {
	key := enrollTaskKey(id)
	for _, r := range m.queue.active {
		if r.key == key {
			return true
		}
	}
	return false
}

// hasEnrollOverlay reports whether the status of device id shows an enrollment
// overlay, enrolling or failed. It takes statusMu, so the caller may hold mu.
func (m *Manager) hasEnrollOverlay(id string) bool {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	return m.statuses[id].overlay.state != ""
}

// sameStatus reports whether two probes show the same answer and have the same
// stale flag. CheckedAt is not compared, so a re-probe with the same answer is
// not a change. A stale entry that is re-probed is a change, because the flag
// goes away.
func sameStatus(a, b deviceStatus) bool {
	return a.Internet == b.Internet && a.Management == b.Management &&
		a.ManagementDetail == b.ManagementDetail && a.Stale == b.Stale
}

// Enrollment overlay. While an enrollment runs, the list shows the device as
// enrolling. After one that did not finish, it shows Management none with the
// failed detail, whatever the probe says. The probe stays cached underneath and
// is never changed. A stop or start, a wipe or a delete ends the overlay.

// Values of enrollOverlay.state.
const (
	overlayEnrolling = "enrolling"
	overlayFailed    = "failed"
)

// enrollOverlay is the enrollment state of one device. seq numbers the run that
// set it, so the end of an older run cannot change the state of a newer one.
type enrollOverlay struct {
	state string // overlayEnrolling, overlayFailed, or "" for none
	seq   uint64
}

// enrollRunSeq numbers the enrollment runs. It starts at 1, so 0 matches no run.
var enrollRunSeq atomic.Uint64

// beginEnrollOverlay marks device id as enrolling and returns the number of the
// run. The end of that run must give the number back to endEnrollOverlay.
func (m *Manager) beginEnrollOverlay(id string) uint64 {
	seq := enrollRunSeq.Add(1)
	m.statusMu.Lock()
	if m.statuses == nil {
		m.statuses = make(map[string]deviceStatus)
	}
	m.markEnrollLocked(id)
	s := m.statuses[id]
	s.overlay = enrollOverlay{state: overlayEnrolling, seq: seq}
	m.statuses[id] = s
	m.statusMu.Unlock()
	m.hub.Publish("state", struct{}{})
	return seq
}

// endEnrollOverlay ends run seq of device id. A run that succeeded drops the
// overlay, and a cached probe is marked stale, so the next tick probes again. A
// run that failed or was cancelled sets the failed overlay. When the overlay is
// no longer seq's (a stop, wipe or delete has dropped it, or a newer run has
// replaced it), nothing changes.
func (m *Manager) endEnrollOverlay(id string, seq uint64, err error) {
	m.statusMu.Lock()
	s, ok := m.statuses[id]
	if !ok || s.overlay.seq != seq {
		m.statusMu.Unlock()
		return
	}
	m.markEnrollLocked(id)
	if err != nil {
		s.overlay = enrollOverlay{state: overlayFailed, seq: seq}
		m.statuses[id] = s
	} else {
		s.overlay = enrollOverlay{}
		if s.CheckedAt.IsZero() {
			delete(m.statuses, id) // no probe behind it: nothing left to show
		} else {
			s.Stale = true
			m.statuses[id] = s
		}
	}
	m.statusMu.Unlock()
	m.hub.Publish("state", struct{}{})
}

// ownsEnrollOverlay reports whether the overlay of device id is still the one run
// seq set. A stop, wipe or delete that dropped it, or a newer run that replaced
// it, makes this false. It takes statusMu, so the caller may hold mu.
func (m *Manager) ownsEnrollOverlay(id string, seq uint64) bool {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	s, ok := m.statuses[id]
	return ok && seq != 0 && s.overlay.seq == seq && s.overlay.state != ""
}

// dropOverlayLocked removes the enrollment overlay of device id. An entry with no
// probe behind it is removed too. The caller holds statusMu. It returns true when
// there was an overlay.
func (m *Manager) dropOverlayLocked(id string) bool {
	s, ok := m.statuses[id]
	if !ok || s.overlay.state == "" {
		return false
	}
	if s.CheckedAt.IsZero() {
		delete(m.statuses, id)
	} else {
		s.overlay = enrollOverlay{}
		m.statuses[id] = s
	}
	return true
}

// shownStatus returns the status that GET /api/devices shows for device id: the
// cached probe, with the enrollment overlay applied to its management fields.
// The cached entry itself is not changed. The false result means no status is
// shown.
func (m *Manager) shownStatus(id string) (deviceStatus, bool) {
	s, ok := m.getStatus(id)
	if !ok {
		return s, false
	}
	switch s.overlay.state {
	case overlayEnrolling:
		s.Management, s.ManagementDetail = managementEnrolling, detailEnrolling
	case overlayFailed:
		s.Management, s.ManagementDetail = managementNone, detailFailed
	}
	return s, true
}
