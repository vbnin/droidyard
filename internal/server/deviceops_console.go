package server

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"time"

	"droidyard/internal/emuconsole"
)

// consoleTokenName is the file in the emulator's HOME that holds the auth token
// of the emulator console. The emulator writes it; DroidYard only reads it.
const consoleTokenName = ".emulator_console_auth_token"

// consoleTimeout bounds one console request as a whole: the dial and every call
// it makes. When it expires the connection is closed. Tests shorten it.
var consoleTimeout = 10 * time.Second

// consoleConn is the part of an emulator console connection the routes use.
// *emuconsole.Conn satisfies it. Tests put a fake behind Manager.consoleDial.
type consoleConn interface {
	Battery(level int, ac bool, status string) error
	GeoFix(lon, lat float64) error
	NetworkSpeed(s string) error
	NetworkDelay(s string) error
	Call(number string) error
	HangUp(number string) error
	SMS(number, text string) error
	Rotate() error
	SnapshotSave(name string) error
	SnapshotLoad(name string) error
	SnapshotDelete(name string) error
	SnapshotList() ([]string, error)
	Close() error
}

var _ consoleConn = (*emuconsole.Conn)(nil)

// The checks below mirror the ones in emuconsole. They run here, before any
// dial, so a refused request never touches the console. emuconsole checks the
// same values again, and any error it returns after this point is a 502.
var (
	consoleNumberRe   = regexp.MustCompile(`^\+?[0-9]{3,20}$`)
	consoleSnapshotRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
)

// consoleRequest is the JSON body of POST /api/device/console. Each op reads only
// the fields it needs. Numbers are pointers, so a missing one is refused instead
// of being read as 0.
type consoleRequest struct {
	ID     string   `json:"id"`
	Op     string   `json:"op"`
	Level  *int     `json:"level"`
	AC     *bool    `json:"ac"`
	Status string   `json:"status"`
	Lon    *float64 `json:"lon"`
	Lat    *float64 `json:"lat"`
	Speed  string   `json:"speed"`
	Delay  string   `json:"delay"`
	Number string   `json:"number"`
	Text   string   `json:"text"`
}

// snapshotRequest is the JSON body of POST /api/device/snapshot.
type snapshotRequest struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Name   string `json:"name"`
}

// inList reports whether v is one of allowed.
func inList(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// checkNumber accepts a phone number of 3 to 20 digits with an optional leading +.
func checkNumber(n string) error {
	if !consoleNumberRe.MatchString(n) {
		return httpError(http.StatusBadRequest, "number must be 3 to 20 digits, with an optional leading +")
	}
	return nil
}

// checkSMSText accepts 1 to 140 printable ASCII bytes (0x20 to 0x7e).
func checkSMSText(text string) error {
	if len(text) < 1 || len(text) > 140 {
		return httpError(http.StatusBadRequest, "text must be 1 to 140 bytes")
	}
	for i := 0; i < len(text); i++ {
		if b := text[i]; b < 0x20 || b > 0x7e {
			return httpError(http.StatusBadRequest, "text must be printable ASCII, without control characters")
		}
	}
	return nil
}

// consoleOp checks the op and its fields, and returns the call to make. The
// check does not need the device, so it runs before the device is looked at.
func consoleOp(in consoleRequest) (func(c consoleConn) error, error) {
	switch in.Op {
	case "battery":
		if in.Level == nil || in.AC == nil {
			return nil, httpError(http.StatusBadRequest, "level and ac are required")
		}
		level, ac, status := *in.Level, *in.AC, in.Status
		if level < 0 || level > 100 {
			return nil, httpError(http.StatusBadRequest, "level must be 0 to 100")
		}
		if !inList(status, "charging", "discharging", "not-charging", "full", "unknown") {
			return nil, httpError(http.StatusBadRequest, "status must be charging, discharging, not-charging, full or unknown")
		}
		return func(c consoleConn) error { return c.Battery(level, ac, status) }, nil
	case "geo":
		if in.Lon == nil || in.Lat == nil {
			return nil, httpError(http.StatusBadRequest, "lon and lat are required")
		}
		lon, lat := *in.Lon, *in.Lat
		if !(lon >= -180 && lon <= 180) {
			return nil, httpError(http.StatusBadRequest, "lon must be -180 to 180")
		}
		if !(lat >= -90 && lat <= 90) {
			return nil, httpError(http.StatusBadRequest, "lat must be -90 to 90")
		}
		return func(c consoleConn) error { return c.GeoFix(lon, lat) }, nil
	case "network-speed":
		s := in.Speed
		if !inList(s, "gsm", "hscsd", "gprs", "edge", "umts", "hsdpa", "lte", "evdo", "full") {
			return nil, httpError(http.StatusBadRequest, "speed must be gsm, hscsd, gprs, edge, umts, hsdpa, lte, evdo or full")
		}
		return func(c consoleConn) error { return c.NetworkSpeed(s) }, nil
	case "network-delay":
		d := in.Delay
		if !inList(d, "gprs", "edge", "umts", "none") {
			return nil, httpError(http.StatusBadRequest, "delay must be gprs, edge, umts or none")
		}
		return func(c consoleConn) error { return c.NetworkDelay(d) }, nil
	case "call":
		if err := checkNumber(in.Number); err != nil {
			return nil, err
		}
		n := in.Number
		return func(c consoleConn) error { return c.Call(n) }, nil
	case "hangup":
		if err := checkNumber(in.Number); err != nil {
			return nil, err
		}
		n := in.Number
		return func(c consoleConn) error { return c.HangUp(n) }, nil
	case "sms":
		if err := checkNumber(in.Number); err != nil {
			return nil, err
		}
		if err := checkSMSText(in.Text); err != nil {
			return nil, err
		}
		n, text := in.Number, in.Text
		return func(c consoleConn) error { return c.SMS(n, text) }, nil
	case "rotate":
		return func(c consoleConn) error { return c.Rotate() }, nil
	}
	return nil, httpError(http.StatusBadRequest,
		"op must be battery, geo, network-speed, network-delay, call, hangup, sms or rotate, not %q", in.Op)
}

// snapshotOp checks the action and the name, and returns the call to make.
func snapshotOp(in snapshotRequest) (func(c consoleConn) error, error) {
	switch in.Action {
	case "save", "load", "delete":
	default:
		return nil, httpError(http.StatusBadRequest, "action must be save, load or delete, not %q", in.Action)
	}
	if !consoleSnapshotRe.MatchString(in.Name) {
		return nil, httpError(http.StatusBadRequest, "name must be 1 to 40 letters, digits, _ or -")
	}
	name := in.Name
	switch in.Action {
	case "save":
		return func(c consoleConn) error { return c.SnapshotSave(name) }, nil
	case "load":
		return func(c consoleConn) error { return c.SnapshotLoad(name) }, nil
	}
	return func(c consoleConn) error { return c.SnapshotDelete(name) }, nil
}

// runningDevice finds the device with id. It answers 404 for an unknown id and
// 409 for a device that is not running.
func (m *Manager) runningDevice(id string) (Device, error) {
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var d Device
	if i >= 0 {
		d = m.devices[i]
	}
	m.mu.Unlock()
	if i < 0 {
		return Device{}, httpError(http.StatusNotFound, "no device with id %q", id)
	}
	if d.State != DeviceRunning {
		return Device{}, httpError(http.StatusConflict, "device is not running")
	}
	return d, nil
}

// dialConsole opens the console of d with the token from the emulator's HOME.
// Tests replace it through consoleDial.
func (m *Manager) dialConsole(ctx context.Context, d Device) (consoleConn, error) {
	if m.consoleDial != nil {
		return m.consoleDial(ctx, d)
	}
	c, err := emuconsole.Dial(ctx, d.Port, filepath.Join(m.emu.Home, consoleTokenName))
	if err != nil {
		return nil, err
	}
	return c, nil
}

// consoleOK turns a call that only succeeds or fails into a route run that
// answers {"ok":true}.
func consoleOK(run func(c consoleConn) error) func(c consoleConn) (any, error) {
	return func(c consoleConn) (any, error) {
		if err := run(c); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	}
}

// consoleRun is the common part of the console routes. It checks the id, finds
// the running device (404 or 409), dials its console, runs the calls and closes
// the connection. Each request dials, runs and closes. The whole request is
// bounded by consoleTimeout: when it expires the connection is closed, which
// makes the pending call fail. A dial failure, a console error and a timeout
// are all 502.
func (m *Manager) consoleRun(w http.ResponseWriter, r *http.Request, id string,
	run func(c consoleConn) (any, error)) {
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	d, err := m.runningDevice(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), consoleTimeout)
	defer cancel()
	c, err := m.dialConsole(ctx, d)
	if err != nil {
		writeError(w, http.StatusBadGateway, "emulator console: "+err.Error())
		return
	}
	type result struct {
		out any
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := run(c)
		done <- result{out, err}
	}()
	select {
	case res := <-done:
		_ = c.Close()
		if res.err != nil {
			writeError(w, http.StatusBadGateway, res.err.Error())
			return
		}
		writeJSON(w, http.StatusOK, res.out)
	case <-ctx.Done():
		_ = c.Close()
		<-done
		writeError(w, http.StatusBadGateway, fmt.Sprintf("emulator console did not answer within %s", consoleTimeout))
	}
}

// handleDeviceConsole serves POST /api/device/console {"id","op",...}. The op
// is battery {level, ac, status}, geo {lon, lat}, network-speed {speed},
// network-delay {delay}, call {number}, hangup {number}, sms {number, text} or
// rotate. Answers {"ok":true}.
func (m *Manager) handleDeviceConsole(w http.ResponseWriter, r *http.Request) {
	var in consoleRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	run, err := consoleOp(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.consoleRun(w, r, in.ID, consoleOK(run))
}

// handleDeviceSnapshots serves GET /api/device/snapshots?id=. The answer is
// {"snapshots":[name,...]}, an empty list when there are none.
func (m *Manager) handleDeviceSnapshots(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	m.consoleRun(w, r, id, func(c consoleConn) (any, error) {
		names, err := c.SnapshotList()
		if err != nil {
			return nil, err
		}
		if names == nil {
			names = []string{}
		}
		return map[string][]string{"snapshots": names}, nil
	})
}

// handleDeviceSnapshot serves POST /api/device/snapshot {"id","action","name"}.
// The action is save, load or delete. A load replaces the whole device state:
// unsaved changes are lost, so the UI must confirm first. Answers {"ok":true}.
func (m *Manager) handleDeviceSnapshot(w http.ResponseWriter, r *http.Request) {
	var in snapshotRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	run, err := snapshotOp(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.consoleRun(w, r, in.ID, consoleOK(run))
}
