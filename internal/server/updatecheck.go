package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"droidyard"
	"droidyard/internal/update"
)

// defaultReleaseFetcher fetches the latest release tag for a Manager that has
// no releaseFetcher of its own. updateguard_test.go replaces it, so no test can
// reach GitHub even when it forgets to set a fake.
var defaultReleaseFetcher update.ReleaseFetcher = update.FetchLatestRelease

// updateOffEnv, when set to any non-empty value, stops every update check
// before it fetches anything. Tests and sandbox servers set it so that no
// process started from a test can reach GitHub (HR-5, HR-9).
const updateOffEnv = "DROIDYARD_NO_UPDATE_CHECK"

// updateLoop checks for a newer release at start and then every
// update.CheckInterval. It stops when ctx ends or the server stops. It runs
// next to the scheduler, status and lease loops.
//
// Each check runs in its own goroutine. A slow GitHub fetch (up to 15 s) must
// not hold up a stop or restart: the loop returns at once, and the loops
// WaitGroup in server.go does not wait for the fetch. A result that arrives
// after shutdown only writes the update fields under updateMu, and hub.Publish
// is safe to call then.
func (m *Manager) updateLoop(ctx context.Context) {
	go m.checkUpdates()
	t := time.NewTicker(update.CheckInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-t.C:
			go m.checkUpdates()
		}
	}
}

// checkUpdates asks GitHub for the latest release tag. It does nothing when the
// check is turned off, or when another check for this Manager is still
// fetching. A failed fetch is logged and the last known tag is kept. The
// "state" event is published when the known tag changed. It runs synchronously;
// callers that must not block start it with go.
func (m *Manager) checkUpdates() {
	if os.Getenv(updateOffEnv) != "" {
		return
	}
	if !m.updateBusy.CompareAndSwap(false, true) {
		return
	}
	defer m.updateBusy.Store(false)

	m.mu.Lock()
	disabled := m.cfg.DisableUpdateCheck
	fetch := m.releaseFetcher
	m.mu.Unlock()
	if disabled {
		return
	}
	if fetch == nil {
		fetch = defaultReleaseFetcher
	}
	latest, err := fetch(update.ReleaseAPI)
	if err != nil {
		log.Printf("update check: %v", err)
		return
	}
	m.updateMu.Lock()
	changed := latest != m.updateLatest
	m.updateLatest = latest
	m.updateMu.Unlock()
	if changed {
		m.hub.Publish("state", struct{}{})
	}
}

// dismissUpdate hides the banner for the tag currently known as the latest. A
// newer tag is offered again when it appears. When latest is set and does not
// match the known tag, the page showed an older version, so nothing is hidden;
// the next GET /api/update shows the newer one.
func (m *Manager) dismissUpdate(latest string) {
	m.updateMu.Lock()
	if latest == "" || strings.TrimPrefix(latest, "v") == strings.TrimPrefix(m.updateLatest, "v") {
		m.updateDismissed = m.updateLatest
	}
	m.updateMu.Unlock()
	m.hub.Publish("state", struct{}{})
}

// updateJSON is the body of GET /api/update.
type updateJSON struct {
	Enabled   bool   `json:"enabled"`
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	URL       string `json:"url"`
}

// updateView builds the body of GET /api/update. When the check is off (in the
// config or by updateOffEnv), Latest is empty and Available is false, even if
// an earlier check found a tag.
func (m *Manager) updateView() updateJSON {
	m.mu.Lock()
	enabled := !m.cfg.DisableUpdateCheck && os.Getenv(updateOffEnv) == ""
	m.mu.Unlock()
	out := updateJSON{Enabled: enabled, Current: droidyard.Version}
	if !enabled {
		return out
	}
	m.updateMu.Lock()
	latest, dismissed := m.updateLatest, m.updateDismissed
	m.updateMu.Unlock()
	v := update.NewView(latest, droidyard.Version, dismissed)
	out.Latest, out.Available, out.URL = v.Latest, v.Available, v.URL
	return out
}

func (m *Manager) handleGetUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.updateView())
}

// handleUpdateDismiss hides the banner. The JSON body {"latest": "<version>"}
// is optional: it names the version the page showed. An empty, oversized or
// invalid body is ignored and dismisses the known tag, as it always did.
func (m *Manager) handleUpdateDismiss(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Latest string `json:"latest"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	m.dismissUpdate(body.Latest)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
