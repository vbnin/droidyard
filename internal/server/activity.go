package server

import (
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The Activity list shows what DroidYard did: SDK and image installs (the task
// list) and device actions (this log). Both are in memory, like the task list,
// so a restart clears them.

// Activity statuses, as GET /api/activity reports them.
const (
	activityRunning   = "running"
	activitySuccess   = "success"
	activityError     = "error"
	activityCancelled = "cancelled"
)

// Activity kinds. The install kinds come from tasks, the rest from device
// actions.
const (
	actSDKInstall       = "sdk-install"
	actImageInstall     = "image-install"
	actDeviceCreate     = "device-create"
	actDeviceClone      = "device-clone"
	actDeviceRun        = "device-run"
	actDeviceStop       = "device-stop"
	actDeviceRestart    = "device-restart"
	actDeviceDelete     = "device-delete"
	actDeviceWipe       = "device-wipe"
	actDeviceInstallAPK = "device-install-apk"
	actDeviceUninstall  = "device-uninstall"
	actDevicePush       = "device-push"
	actDeviceRelay      = "device-relay"
	// Agent leases (lease.go): a device an agent created, its expiry and its
	// deletion by the agent API.
	actAgentCreate  = "agent-create"
	actAgentExpire  = "agent-expire"
	actAgentDestroy = "agent-destroy"
)

const (
	// activityKeep is how many entries GET /api/activity answers, newest first.
	// It also bounds the device action log.
	activityKeep = 100
	// activityTextMax caps the output and error text of one entry, in bytes.
	activityTextMax = 4 << 10
)

// activityEntry is one logged device action.
type activityEntry struct {
	id         string
	kind       string
	target     string
	status     string
	trigger    string
	output     string
	errText    string
	startedAt  time.Time
	finishedAt time.Time // zero while running
}

// activityRun names one emulator process. A device run waits on it for its boot.
type activityRun struct {
	device string
	pid    int
}

// activityLog holds the device actions, oldest first, at most activityKeep.
// Its own mutex guards it. Nothing else is locked while it is held.
type activityLog struct {
	mu      sync.Mutex
	nextID  int
	entries []activityEntry
	// runs maps an emulator process to the entry of the run that is waiting
	// for its boot. A finished run is removed.
	runs map[activityRun]string
}

// begin adds a running entry and returns its id.
func (a *activityLog) begin(kind, target, trigger string, now time.Time) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextID++
	id := fmt.Sprintf("a-%d", a.nextID)
	a.entries = append(a.entries, activityEntry{
		id:        id,
		kind:      kind,
		target:    clipText(target),
		status:    activityRunning,
		trigger:   trigger,
		startedAt: now,
	})
	if over := len(a.entries) - activityKeep; over > 0 {
		a.entries = append([]activityEntry(nil), a.entries[over:]...)
	}
	return id
}

// finish ends the entry with the given id. An id that has left the log is
// ignored.
func (a *activityLog) finish(id, status, output, errText string, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.finishLocked(id, status, output, errText, now)
}

func (a *activityLog) finishLocked(id, status, output, errText string, now time.Time) bool {
	for i := range a.entries {
		if a.entries[i].id != id {
			continue
		}
		e := &a.entries[i]
		e.status = status
		e.output = clipText(output)
		e.errText = clipText(errText)
		e.finishedAt = now
		return true
	}
	return false
}

// link records that the run entry id waits for the boot of emulator process pid.
func (a *activityLog) link(device string, pid int, id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runs == nil {
		a.runs = make(map[activityRun]string)
	}
	a.runs[activityRun{device: device, pid: pid}] = id
}

// finishRun ends the run that waits on process pid of the device. It reports
// false when no run waits on it, which is the case once the run has ended.
func (a *activityLog) finishRun(device string, pid int, status, errText string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := activityRun{device: device, pid: pid}
	id, ok := a.runs[key]
	if !ok {
		return false
	}
	delete(a.runs, key)
	return a.finishLocked(id, status, "", errText, now)
}

// list returns a copy of the entries, newest first.
func (a *activityLog) list() []activityEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]activityEntry, 0, len(a.entries))
	for i := len(a.entries) - 1; i >= 0; i-- {
		out = append(out, a.entries[i])
	}
	return out
}

// beginActivity logs the start of a device action and tells the pages to refresh.
func (m *Manager) beginActivity(kind, target, trigger string) string {
	id := m.activity.begin(kind, target, trigger, m.now())
	m.hub.Publish("state", struct{}{})
	return id
}

// finishActivity ends an entry. A nil err is a success. The error text and the
// output have each full path in paths replaced by its base name, so no folder
// name reaches the list.
func (m *Manager) finishActivity(id string, err error, output string, paths ...string) {
	status, errText := activitySuccess, ""
	if err != nil {
		status, errText = activityError, scrubPaths(err.Error(), paths...)
	}
	m.activity.finish(id, status, scrubPaths(output, paths...), errText, m.now())
	m.hub.Publish("state", struct{}{})
}

// finishRun ends the device run that waits on emulator process pid. It is a
// no-op when no run waits on it.
func (m *Manager) finishRun(device string, pid int, status, errText string) {
	if m.activity.finishRun(device, pid, status, clipText(errText), m.now()) {
		m.hub.Publish("state", struct{}{})
	}
}

// runActivityKind names a launch. A pending wipe is a wipe whatever else the
// launch is, a launch that replaces an emulator is a restart, and anything else
// is a plain run.
func runActivityKind(d Device, restartOf int) string {
	switch {
	case d.WipeNext:
		return actDeviceWipe
	case restartOf != 0:
		return actDeviceRestart
	}
	return actDeviceRun
}

// scrubPaths replaces each path in text with its base name.
func scrubPaths(text string, paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if base := filepath.Base(p); base != p {
			text = strings.ReplaceAll(text, p, base)
		}
	}
	return text
}

// clipText cuts s to activityTextMax bytes, on a whole UTF-8 character.
func clipText(s string) string {
	if len(s) <= activityTextMax {
		return s
	}
	n := activityTextMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// activityView is one entry of GET /api/activity. Its fields are the contract;
// no command text, token, file content or request body is in it.
type activityView struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Status      string `json:"status"`
	StartedAt   string `json:"startedAt"`
	FinishedAt  string `json:"finishedAt"`
	DurationMs  int64  `json:"durationMs"`
	Trigger     string `json:"trigger"`
	Output      string `json:"output"`
	Error       string `json:"error"`
	Cancellable bool   `json:"cancellable"`
}

// activityRow is an entry with its start time, for the newest-first sort.
type activityRow struct {
	started time.Time
	view    activityView
}

// viewOf builds the answer for one entry. A running entry's duration is the
// time so far.
func viewOf(e activityEntry, cancellable bool, now time.Time) activityView {
	v := activityView{
		ID:          e.id,
		Kind:        e.kind,
		Target:      e.target,
		Status:      e.status,
		Trigger:     e.trigger,
		Output:      e.output,
		Error:       e.errText,
		Cancellable: cancellable,
	}
	if !e.startedAt.IsZero() {
		v.StartedAt = e.startedAt.UTC().Format(time.RFC3339)
		end := now
		if !e.finishedAt.IsZero() {
			end = e.finishedAt
		}
		v.DurationMs = max(end.Sub(e.startedAt).Milliseconds(), 0)
	}
	if !e.finishedAt.IsZero() {
		v.FinishedAt = e.finishedAt.UTC().Format(time.RFC3339)
	}
	return v
}

// taskActivityRow maps an install task to an Activity row. A queued task shows
// as running, and only a queued or running task is cancellable.
func taskActivityRow(t Task, sp taskSpan, now time.Time) activityRow {
	status := activityRunning
	switch t.State {
	case taskDone:
		status = activitySuccess
	case taskError:
		status = activityError
	case taskCancelled:
		status = activityCancelled
	}
	kind := actSDKInstall
	if t.Kind == kindInstallImage {
		kind = actImageInstall
	}
	e := activityEntry{
		id:         t.ID,
		kind:       kind,
		target:     t.Label,
		status:     status,
		errText:    clipText(t.Error),
		startedAt:  sp.start,
		finishedAt: sp.end,
	}
	return activityRow{started: sp.start, view: viewOf(e, !isFinished(t.State), now)}
}

// activityViews merges the device action log with the install tasks, newest
// first, and keeps at most activityKeep entries.
func (m *Manager) activityViews() []activityView {
	m.mu.Lock()
	tasks := append([]Task{}, m.tasks...)
	spans := make([]taskSpan, len(tasks))
	for i, t := range tasks {
		spans[i] = m.taskTimes[t.ID]
	}
	m.mu.Unlock()

	now := m.now()
	var rows []activityRow
	for _, e := range m.activity.list() {
		rows = append(rows, activityRow{started: e.startedAt, view: viewOf(e, false, now)})
	}
	for i, t := range tasks {
		rows = append(rows, taskActivityRow(t, spans[i], now))
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].started.After(rows[j].started) })
	if len(rows) > activityKeep {
		rows = rows[:activityKeep]
	}
	out := make([]activityView, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.view)
	}
	return out
}

// handleActivity serves GET /api/activity: {"entries":[...]}, newest first.
func (m *Manager) handleActivity(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string][]activityView{"entries": m.activityViews()})
}
