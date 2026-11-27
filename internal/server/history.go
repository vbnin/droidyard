package server

import (
	"net/http"
	"time"
)

// openRunLocked records that a device was started. The caller must hold m.mu.
func (m *Manager) openRunLocked(name, trigger string) {
	m.history = append(m.history, RunEvent{Name: name, StartedAt: m.now().UTC(), Trigger: trigger})
}

// closeRunLocked ends the newest open run of a device. It does nothing when
// the device has no open run. The caller must hold m.mu.
func (m *Manager) closeRunLocked(name string) {
	for i := len(m.history) - 1; i >= 0; i-- {
		ev := &m.history[i]
		if ev.Name == name && ev.StoppedAt == nil {
			t := m.now().UTC()
			ev.StoppedAt = &t
			return
		}
	}
}

// hasOpenRunLocked reports whether a device has an open run.
func (m *Manager) hasOpenRunLocked(name string) bool {
	for _, ev := range m.history {
		if ev.Name == name && ev.StoppedAt == nil {
			return true
		}
	}
	return false
}

// closeStaleLocked closes every open run except those of the named devices,
// which are emulators that are still alive. A closed run is marked
// StopUnknown. It reports whether it changed anything.
func (m *Manager) closeStaleLocked(keep map[string]bool) bool {
	changed := false
	for i := range m.history {
		ev := &m.history[i]
		if ev.StoppedAt != nil || keep[ev.Name] {
			continue
		}
		t := ev.StartedAt
		ev.StoppedAt = &t
		ev.StopUnknown = true
		changed = true
	}
	return changed
}

// maxHistoryEvents caps the stored run history. Past it, the oldest closed
// runs go first.
const maxHistoryEvents = 5000

// pruneHistoryLocked drops closed runs that ended more than cfg.HistoryDays
// ago, then the oldest closed runs beyond maxHistoryEvents. Open runs are
// always kept. The caller must hold m.mu.
func (m *Manager) pruneHistoryLocked() {
	days := m.cfg.HistoryDays
	if days < minHistoryDays {
		days = defaultHistoryDays
	}
	cutoff := m.now().Add(-time.Duration(days) * 24 * time.Hour)
	kept := m.history[:0]
	for _, ev := range m.history {
		if ev.StoppedAt != nil && ev.StoppedAt.Before(cutoff) {
			continue
		}
		kept = append(kept, ev)
	}
	if drop := len(kept) - maxHistoryEvents; drop > 0 {
		capped := kept[:0]
		for _, ev := range kept {
			if drop > 0 && ev.StoppedAt != nil {
				drop--
				continue
			}
			capped = append(capped, ev)
		}
		kept = capped
	}
	m.history = kept
}

// handleHistory serves GET /api/history: the run history, newest first.
func (m *Manager) handleHistory(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	events := make([]RunEvent, 0, len(m.history))
	for i := len(m.history) - 1; i >= 0; i-- {
		events = append(events, m.history[i])
	}
	days := m.cfg.HistoryDays
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "retentionDays": days})
}
