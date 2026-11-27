package server

import (
	"context"
	"strconv"
	"strings"
	"sync"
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
	s := deviceStatus{Internet: internetUnknown, Management: managementUnknown, CheckedAt: m.now()}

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

// setStatus caches the status of a device by id.
func (m *Manager) setStatus(id string, s deviceStatus) {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	if m.statuses == nil {
		m.statuses = make(map[string]deviceStatus)
	}
	m.statuses[id] = s
}

// getStatus returns the cached status of a device, and false when there is none.
func (m *Manager) getStatus(id string) (deviceStatus, bool) {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	s, ok := m.statuses[id]
	return s, ok
}

// clearStatus drops the cached status of a device. It is for a device that is
// wiped or deleted, where the old values would mislead.
func (m *Manager) clearStatus(id string) {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
	delete(m.statuses, id)
}

// markStatusStale keeps the cached status of a device and marks it stale, for a
// device that has stopped or started. It returns true when an entry was marked
// now, and false when there is no entry or it was stale already.
func (m *Manager) markStatusStale(id string) bool {
	m.statusMu.Lock()
	defer m.statusMu.Unlock()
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
		if s, ok := m.getStatus(d.ID); ok && !s.Stale && s.Internet != internetUnknown &&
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
	for i, d := range due {
		prev, had := m.getStatus(d.ID)
		if !had || !sameStatus(prev, fresh[i]) {
			changed = true
		}
		m.setStatus(d.ID, fresh[i])
	}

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
		if m.markStatusStale(id) {
			changed = true
		}
	}

	if changed {
		m.hub.Publish("state", struct{}{})
	}
}

// sameStatus reports whether two probes show the same answer and have the same
// stale flag. CheckedAt is not compared, so a re-probe with the same answer is
// not a change. A stale entry that is re-probed is a change, because the flag
// goes away.
func sameStatus(a, b deviceStatus) bool {
	return a.Internet == b.Internet && a.Management == b.Management &&
		a.ManagementDetail == b.ManagementDetail && a.Stale == b.Stale
}
