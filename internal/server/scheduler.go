package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

// defaultSchedulerEvery is how often the scheduler looks at the devices. The
// run interval in the config is the minimum gap between two scheduler starts,
// not the tick period.
const defaultSchedulerEvery = 20 * time.Second

// SchedStart is one device the scheduler started and has not ended yet. It is
// saved in state.json, so a restarted server still knows which devices it owns
// and when to stop them. PID ties the entry to one emulator run: a device that
// was stopped and started again by hand has another pid and is left alone.
type SchedStart struct {
	Name   string    `json:"name"`
	PID    int       `json:"pid"`
	StopAt time.Time `json:"stopAt"`
}

// schedState is the scheduler's own state, saved under "scheduler" in
// state.json. An old file without it loads as the zero value: no devices owned,
// no earlier start.
type schedState struct {
	Active    []SchedStart `json:"active"`
	LastStart time.Time    `json:"lastStart"` // last scheduler start attempt, zero if none
	LastPick  string       `json:"lastPick"`  // name of the device picked then, for the sequential cursor
}

// SchedulerNext is the next planned scheduler start. Device is empty when the
// pick is random and not made yet.
type SchedulerNext struct {
	Device string    `json:"device"`
	At     time.Time `json:"at"`
}

// SchedulerActive is a device the scheduler started and will stop at StopAt.
type SchedulerActive struct {
	Device string    `json:"device"`
	StopAt time.Time `json:"stopAt"`
}

// SchedulerView is the answer of GET /api/scheduler.
type SchedulerView struct {
	Paused      bool              `json:"paused"`
	Running     bool              `json:"running"` // the scheduler is switched on (not paused)
	Next        *SchedulerNext    `json:"next"`
	Active      []SchedulerActive `json:"active"`
	WithinHours bool              `json:"withinHours"`
}

// schedulerLoop ticks until ctx ends or the server stops. A config change that
// matters to the scheduler wakes it at once through schedKick.
func (m *Manager) schedulerLoop(ctx context.Context) {
	t := time.NewTicker(m.schedEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-t.C:
			m.schedulerTick()
		case <-m.schedKick:
			m.schedulerTick()
		}
	}
}

// kickScheduler asks the loop for a tick without blocking.
func (m *Manager) kickScheduler() {
	select {
	case m.schedKick <- struct{}{}:
	default:
	}
}

// schedulerTick is one scheduler step. It stops the devices it owns whose run
// window is over (or all of them outside the daily hours), then starts at most
// one device. A paused scheduler does nothing at all: owned devices keep
// running and their deadlines are applied once it is resumed.
func (m *Manager) schedulerTick() {
	now := m.now()

	m.mu.Lock()
	if m.cfg.Paused {
		m.mu.Unlock()
		return
	}
	cfg := m.cfg
	within := schedulerWithinHours(cfg, now)
	changed := m.pruneSchedLocked()

	type stopRun struct {
		id  string
		pid int
	}
	var stops []stopRun
	kept := m.sched.Active[:0:0]
	for _, e := range m.sched.Active {
		if !within || !now.Before(e.StopAt) {
			if i := deviceIndexByName(m.devices, e.Name); i >= 0 {
				stops = append(stops, stopRun{m.devices[i].ID, e.PID})
			}
			changed = true
			continue
		}
		kept = append(kept, e)
	}
	m.sched.Active = kept

	var pick *Device
	if within && m.schedulerHasSlotLocked(cfg, len(stops)) && m.schedulerGapOverLocked(cfg, now) {
		if d, ok := m.schedulerPickLocked(cfg, true); ok {
			pick = &d
		}
	}
	if changed {
		m.saveSchedLocked()
	}
	m.mu.Unlock()

	for _, s := range stops {
		// The device may have been restarted by hand since the lock was
		// released: stop only the run this entry owns.
		if _, err := m.stopDeviceIfPID(s.id, s.pid); err != nil && !errors.Is(err, errRunChanged) {
			log.Printf("scheduler: stop %s: %v", s.id, err)
		}
	}
	if pick == nil {
		return
	}
	m.mu.Lock()
	wanted := m.schedulerStillWantsLocked(pick.ID)
	m.mu.Unlock()
	if !wanted {
		return
	}
	started, err := m.launch(pick.ID, !cfg.SchedulerHeadless, 0, TriggerScheduler)
	m.mu.Lock()
	m.sched.LastStart = now
	m.sched.LastPick = pick.Name
	if err != nil {
		log.Printf("scheduler: start %s: %v", pick.Name, err)
	} else {
		m.sched.Active = append(m.sched.Active, SchedStart{
			Name:   pick.Name,
			PID:    started.PID,
			StopAt: now.Add(time.Duration(cfg.WindowMinutes) * time.Minute),
		})
	}
	m.saveSchedLocked()
	m.mu.Unlock()
	m.hub.Publish("state", struct{}{})
}

// schedulerStillWantsLocked re-checks, right before a launch, that the scheduler
// is not paused and that the device is still eligible and not excluded: the
// config can change while the stops of the same tick run. The caller must hold
// m.mu.
func (m *Manager) schedulerStillWantsLocked(id string) bool {
	if m.cfg.Paused {
		return false
	}
	i := indexOf(m.devices, id)
	return i >= 0 && schedulerEligible(m.devices[i], excludedSet(m.cfg.Excluded))
}

// saveSchedLocked saves state.json after a scheduler change. The caller must
// hold m.mu. A failure is logged: the in-memory state stays right and the next
// save writes it again.
func (m *Manager) saveSchedLocked() {
	if err := m.saveLocked(); err != nil {
		log.Printf("scheduler: save state: %v", err)
	}
}

// pruneSchedLocked drops owned entries whose device is gone, stopped, failed or
// running another emulator process (a manual restart). It reports whether it
// dropped any. The caller must hold m.mu.
func (m *Manager) pruneSchedLocked() bool {
	kept := m.sched.Active[:0:0]
	for _, e := range m.sched.Active {
		if m.schedOwnsLocked(e) {
			kept = append(kept, e)
		}
	}
	changed := len(kept) != len(m.sched.Active)
	m.sched.Active = kept
	return changed
}

// schedOwnsLocked reports whether the entry still describes a live run.
func (m *Manager) schedOwnsLocked(e SchedStart) bool {
	i := deviceIndexByName(m.devices, e.Name)
	if i < 0 {
		return false
	}
	d := m.devices[i]
	return d.PID == e.PID && e.PID != 0 && (d.State == DeviceStarting || d.State == DeviceRunning)
}

// schedulerWithinHours reports whether the scheduler may start devices now.
func schedulerWithinHours(cfg Config, now time.Time) bool {
	return !cfg.DailyEnabled || inDailyWindow(now, cfg.DailyStart, cfg.DailyStop)
}

// schedulerLimit is the number of devices that may run at once for the
// scheduler: its own maximum, capped by the host limit. Starting still goes
// through launch, which enforces the host limit on its own.
func schedulerLimit(cfg Config) int {
	return min(cfg.MaxConcurrent, cfg.MaxRunning)
}

// schedulerHasSlotLocked reports whether another device may start, counting
// every starting or running device (manual ones too) except the leaving ones.
func (m *Manager) schedulerHasSlotLocked(cfg Config, leaving int) bool {
	running := 0
	for _, d := range m.devices {
		if d.State == DeviceStarting || d.State == DeviceRunning {
			running++
		}
	}
	return running-leaving < schedulerLimit(cfg)
}

// schedulerGapOverLocked reports whether the run interval since the last
// scheduler start has passed. A saved start in the future (the clock moved
// back) does not block.
func (m *Manager) schedulerGapOverLocked(cfg Config, now time.Time) bool {
	last := m.sched.LastStart
	if last.IsZero() || last.After(now) {
		return true
	}
	return !now.Before(last.Add(time.Duration(cfg.IntervalMinutes) * time.Minute))
}

// schedulerEligible reports whether the scheduler may start a device: stopped
// with no emulator process (a failed device is never picked), and not on the
// excluded list. Names compare without regard to case, as device names do.
func schedulerEligible(d Device, excluded map[string]bool) bool {
	return d.State == DeviceStopped && d.PID == 0 && !excluded[strings.ToLower(d.Name)]
}

func excludedSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			set[strings.ToLower(n)] = true
		}
	}
	return set
}

// schedulerPickLocked chooses the next device to start. Sequential mode takes
// the first eligible device after the last pick in creation order and wraps
// around. Random mode draws from the eligible devices with m.schedRand; with
// draw false it reports ok without drawing, and the device is empty.
func (m *Manager) schedulerPickLocked(cfg Config, draw bool) (Device, bool) {
	excluded := excludedSet(cfg.Excluded)
	if cfg.SchedulerMode == modeRandom {
		var cands []Device
		for _, d := range m.devices {
			if schedulerEligible(d, excluded) {
				cands = append(cands, d)
			}
		}
		if len(cands) == 0 {
			return Device{}, false
		}
		if !draw {
			return Device{}, true
		}
		return cands[m.schedRand(len(cands))], true
	}
	n := len(m.devices)
	start := deviceIndexByName(m.devices, m.sched.LastPick) // -1 when there is none
	for step := 1; step <= n; step++ {
		d := m.devices[(start+step+n)%n]
		if schedulerEligible(d, excluded) {
			return d, true
		}
	}
	return Device{}, false
}

func deviceIndexByName(devs []Device, name string) int {
	for i := range devs {
		if devs[i].Name == name {
			return i
		}
	}
	return -1
}

// schedulerViewLocked builds the answer of GET /api/scheduler. The caller must
// hold m.mu.
func (m *Manager) schedulerViewLocked(now time.Time) SchedulerView {
	cfg := m.cfg
	v := SchedulerView{
		Paused:      cfg.Paused,
		Running:     !cfg.Paused,
		Active:      []SchedulerActive{},
		WithinHours: schedulerWithinHours(cfg, now),
	}
	var earliest time.Time
	for _, e := range m.sched.Active {
		if !m.schedOwnsLocked(e) {
			continue
		}
		v.Active = append(v.Active, SchedulerActive{Device: e.Name, StopAt: e.StopAt})
		if earliest.IsZero() || e.StopAt.Before(earliest) {
			earliest = e.StopAt
		}
	}
	if cfg.Paused || !v.WithinHours {
		return v
	}
	d, ok := m.schedulerPickLocked(cfg, false)
	if !ok {
		return v
	}
	at := now
	if last := m.sched.LastStart; !last.IsZero() && !last.After(now) {
		if t := last.Add(time.Duration(cfg.IntervalMinutes) * time.Minute); t.After(at) {
			at = t
		}
	}
	if !m.schedulerHasSlotLocked(cfg, 0) {
		// Full: the next start waits for a slot, which only a device the
		// scheduler owns is known to free.
		if earliest.IsZero() {
			return v
		}
		if earliest.After(at) {
			at = earliest
		}
	}
	v.Next = &SchedulerNext{Device: d.Name, At: at}
	return v
}

// handleScheduler serves GET /api/scheduler.
func (m *Manager) handleScheduler(w http.ResponseWriter, r *http.Request) {
	now := m.now()
	m.mu.Lock()
	v := m.schedulerViewLocked(now)
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, v)
}

// parseClock returns minutes since midnight for an HH:MM string.
func parseClock(s string) (int, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, false
	}
	return t.Hour()*60 + t.Minute(), true
}

// inDailyWindow reports whether now falls within [start, stop). A window that
// wraps past midnight (start after stop, such as 22:00 to 06:00) is supported.
// Equal or invalid bounds mean always.
func inDailyWindow(now time.Time, start, stop string) bool {
	ps, ok1 := parseClock(start)
	pe, ok2 := parseClock(stop)
	if !ok1 || !ok2 || ps == pe {
		return true
	}
	cur := now.Hour()*60 + now.Minute()
	if ps < pe {
		return cur >= ps && cur < pe
	}
	return cur >= ps || cur < pe
}
