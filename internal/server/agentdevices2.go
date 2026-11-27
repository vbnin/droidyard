package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"droidyard/internal/adbctl"
)

// Agent device routes, part 2: exec, extend, destroy, screenshot and logcat. The
// same rules as part 1 apply: an agent reaches only the devices it leased, and
// agentHandler checks the token and the switch first.

const (
	// agentCommandMax is the most bytes of a command, also after cwd and env are
	// added (the adb limit applies to the whole shell string).
	agentCommandMax = 64 << 10
	// agentExecBodyMax caps the JSON body of exec. The command, the env and the
	// JSON escaping together can be larger than the 4 KiB of decodeSmallJSON.
	agentExecBodyMax = 128 << 10
	// agentEnvMaxVars and agentEnvMaxBytes bound the env map: its count, and the
	// total of its keys and values.
	agentEnvMaxVars  = 32
	agentEnvMaxBytes = 8 << 10
	// agentLogcatDefault, agentLogcatMax and agentLogcatTimeout bound the logcat route.
	agentLogcatDefault = 200
	agentLogcatMax     = 2000
	agentLogcatTimeout = 20 * time.Second
)

// agentExecRequest is the body of POST .../exec. TimeoutSec is a pointer: nil
// means the default.
type agentExecRequest struct {
	Command    string            `json:"command"`
	TimeoutSec *int              `json:"timeoutSec"`
	Cwd        string            `json:"cwd"`
	Env        map[string]string `json:"env"`
}

// agentExtendRequest is the body of POST .../extend. TTLMinutes nil means the
// default lease.
type agentExtendRequest struct {
	TTLMinutes *int `json:"ttlMinutes"`
}

// decodeAgentBody reads a JSON body capped at limit bytes. An empty body is
// accepted and leaves v as it is.
func decodeAgentBody(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	err := json.NewDecoder(r.Body).Decode(v)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// shellQuote quotes s for sh inside single quotes. Each single quote in s is
// closed, escaped and reopened (the sh idiom for a quote inside a quoted word).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// buildAgentCommand is the shell string that runs one agent command. Each env
// variable is exported (keys in sorted order), then the working directory is
// entered, then the command runs in a subshell group, so an `exit N` in it
// ends only the group and N comes back as the exit code. The command gets a
// line break before the closing parenthesis, so a trailing # comment cannot
// swallow it. Example: export A='1'; cd '/sdcard' && ( getprop
// ). An empty cwd or env adds nothing.
func buildAgentCommand(command, cwd string, env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString("export " + k + "=" + shellQuote(env[k]) + "; ")
	}
	if cwd != "" {
		b.WriteString("cd " + shellQuote(cwd) + " && ")
	}
	b.WriteString("( " + command + "\n)")
	return b.String()
}

// validEnvKey reports whether k matches [A-Za-z_][A-Za-z0-9_]*.
func validEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		switch {
		case c == '_', c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// checkAgentCwd accepts an empty cwd, or an absolute path with no NUL byte and
// no line break.
func checkAgentCwd(cwd string) error {
	if cwd == "" {
		return nil
	}
	if !strings.HasPrefix(cwd, "/") {
		return errors.New("cwd must be an absolute path")
	}
	if strings.ContainsAny(cwd, "\x00\n\r") {
		return errors.New("cwd must not contain a NUL byte or a line break")
	}
	return nil
}

// checkAgentEnv accepts at most agentEnvMaxVars variables with valid keys, no
// NUL byte in a value, and at most agentEnvMaxBytes of keys and values together.
func checkAgentEnv(env map[string]string) error {
	if len(env) > agentEnvMaxVars {
		return fmt.Errorf("env holds %d variables; the limit is %d", len(env), agentEnvMaxVars)
	}
	total := 0
	for k, v := range env {
		if !validEnvKey(k) {
			return fmt.Errorf("env key %q: use letters, digits and underscores, and do not start with a digit", k)
		}
		if strings.IndexByte(v, 0) >= 0 {
			return fmt.Errorf("env %s: the value must not contain a NUL byte", k)
		}
		total += len(k) + len(v)
	}
	if total > agentEnvMaxBytes {
		return fmt.Errorf("env is %d bytes; the limit is %d", total, agentEnvMaxBytes)
	}
	return nil
}

// checkAgentExec validates an exec request and returns its timeout in seconds.
// Each error is a bad_request for the agent.
func checkAgentExec(in agentExecRequest) (int, error) {
	if strings.TrimSpace(in.Command) == "" {
		return 0, errors.New("command is required")
	}
	if len(in.Command) > agentCommandMax {
		return 0, fmt.Errorf("command is %d bytes; the limit is %d", len(in.Command), agentCommandMax)
	}
	if strings.IndexByte(in.Command, 0) >= 0 {
		return 0, errors.New("command must not contain a NUL byte")
	}
	sec := agentExecTimeoutDefaultSec
	if in.TimeoutSec != nil {
		if *in.TimeoutSec < 1 || *in.TimeoutSec > agentExecTimeoutMaxSec {
			return 0, fmt.Errorf("timeoutSec must be a whole number from 1 to %d", agentExecTimeoutMaxSec)
		}
		sec = *in.TimeoutSec
	}
	if err := checkAgentCwd(in.Cwd); err != nil {
		return 0, err
	}
	if err := checkAgentEnv(in.Env); err != nil {
		return 0, err
	}
	if built := buildAgentCommand(in.Command, in.Cwd, in.Env); len(built) > agentCommandMax {
		return 0, fmt.Errorf("the command with cwd and env is %d bytes; the limit is %d", len(built), agentCommandMax)
	}
	return sec, nil
}

// agentLogcatLines reads the lines query of the logcat route: a whole number
// from 1 to agentLogcatMax, or the default when it is absent.
func agentLogcatLines(raw string) (int, error) {
	if raw == "" {
		return agentLogcatDefault, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > agentLogcatMax {
		return 0, fmt.Errorf("lines must be a whole number from 1 to %d", agentLogcatMax)
	}
	return n, nil
}

// agentAdbClient returns the adb client of a device. A device that is not
// running answers 409 not_ready; other failures use the part 1 mapping.
func (m *Manager) agentAdbClient(w http.ResponseWriter, id string) (*adbctl.Client, bool) {
	c, _, err := m.adbClient(id)
	if err == nil {
		return c, true
	}
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusConflict {
		agentErr(w, http.StatusConflict, "not_ready", "the device is not running yet: wait until it is ready")
		return nil, false
	}
	agentWriteErr(w, err)
	return nil, false
}

// agentAdbErr answers an adbctl error. An error before any adb call means the
// request was refused (400 bad_request). An error after an adb call is 502
// with code internal, and its text carries adb's output.
func agentAdbErr(w http.ResponseWriter, c *adbctl.Client, err error) {
	if cr, ok := c.R.(*countingRunner); ok && cr.calls == 0 {
		agentErr(w, http.StatusBadRequest, "bad_request", "%s", err.Error())
		return
	}
	agentErr(w, http.StatusBadGateway, "internal", "%s", err.Error())
}

// handleAgentDeviceExec serves POST /api/agent/devices/{name}/exec. Each call is
// a fresh adb shell on the device, with the cwd and env of the request. The
// answer is the exec result. The log gets the device name and the first 100
// characters of the command, never the output.
func (m *Manager) handleAgentDeviceExec(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	release, ok := m.agentAcquire(w, p)
	if !ok {
		return
	}
	defer release()
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	var in agentExecRequest
	if err := decodeAgentBody(w, r, &in, agentExecBodyMax); err != nil {
		agentErr(w, http.StatusBadRequest, "bad_request", "invalid JSON: %v", err)
		return
	}
	sec, err := checkAgentExec(in)
	if err != nil {
		agentErr(w, http.StatusBadRequest, "bad_request", "%s", err.Error())
		return
	}
	c, ok := m.agentAdbClient(w, d.ID)
	if !ok {
		return
	}
	timeout := time.Duration(sec) * time.Second
	log.Printf("device %s: agent exec by %s, command of %d bytes", d.Name, p.Name, len(in.Command))
	ctx, cancel := context.WithTimeout(r.Context(), timeout+opExecGrace)
	defer cancel()
	res, err := c.Exec(ctx, buildAgentCommand(in.Command, in.Cwd, in.Env), timeout)
	if err != nil {
		agentAdbErr(w, c, err)
		return
	}
	writeJSON(w, http.StatusOK, execResponse{
		Output:     res.Output,
		ExitCode:   res.ExitCode,
		TimedOut:   res.TimedOut,
		Truncated:  res.Truncated,
		DurationMs: res.DurationMs,
	})
}

// handleAgentDeviceExtend serves POST /api/agent/devices/{name}/extend. The new
// end of the lease is now plus the lease length (see agentLeaseMinutes). A
// lease that has already ended, or is being deleted (Lease.Ending), cannot be
// extended: 409 conflict.
func (m *Manager) handleAgentDeviceExtend(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	var in agentExtendRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		agentErr(w, http.StatusBadRequest, "bad_request", "invalid JSON: %v", err)
		return
	}
	m.mu.Lock()
	maxLease := m.cfg.AgentMaxLeaseMin
	m.mu.Unlock()
	mins := agentLeaseMinutes(in.TTLMinutes, maxLease)

	// The check, the time and the new end are one commit: "now" is read under the
	// lock, so a lease that ends in between is not extended.
	var out Device
	err := m.commit(func(devs *[]Device) error {
		now := m.now()
		i := indexOf(*devs, d.ID)
		if i < 0 {
			return httpError(http.StatusNotFound, "no device named %q", name)
		}
		dev := &(*devs)[i]
		if !p.owns(*dev) {
			return httpError(http.StatusNotFound, "no device named %q", name)
		}
		// Ending is set by the lease checker before it deletes the device (lease.go).
		if dev.Lease.Ending || dev.leaseExpired(now) {
			return httpError(http.StatusConflict, "lease already ended")
		}
		// A new Lease value, so a failed commit restores the old one as well.
		lease := *dev.Lease
		lease.Expires = now.Add(time.Duration(mins) * time.Minute)
		dev.Lease = &lease
		out = *dev
		return nil
	})
	if err != nil {
		agentWriteErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, agentDeviceView(out, m.now()))
}

// handleAgentDeviceDestroy serves DELETE /api/agent/devices/{name}. A running or
// starting device is stopped, then deleted with its AVD. When it does not stop
// within leaseStopWait the answer is 504 timeout and the device stays, with its
// lease.
func (m *Manager) handleAgentDeviceDestroy(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	act := m.beginActivity(actAgentDestroy, d.Name, "agent")
	err := m.stopAndDelete(d.ID)
	m.finishActivity(act, err, "", m.emu.AVDHome)
	if err != nil {
		if errors.Is(err, errStopTimeout) {
			agentErr(w, http.StatusGatewayTimeout, "timeout",
				"%s did not stop within %s: it is still there and its lease still runs; check it and try again", d.Name, leaseStopWait)
			return
		}
		agentWriteErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "name": d.Name})
}

// handleAgentDeviceScreenshot serves GET /api/agent/devices/{name}/screenshot:
// the screen as image/png.
func (m *Manager) handleAgentDeviceScreenshot(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	release, ok := m.agentAcquire(w, p)
	if !ok {
		return
	}
	defer release()
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	c, ok := m.agentAdbClient(w, d.ID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), opShortTimeout)
	defer cancel()
	image, err := c.Screenshot(ctx)
	if err != nil {
		agentAdbErr(w, c, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(image)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image)
}

// handleAgentDeviceLogcat serves GET /api/agent/devices/{name}/logcat?lines=N:
// the last N lines of the device log as text/plain (logcat -d -t N).
func (m *Manager) handleAgentDeviceLogcat(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	release, ok := m.agentAcquire(w, p)
	if !ok {
		return
	}
	defer release()
	name := r.PathValue("name")
	d, ok := m.agentDevice(name, p)
	if !ok {
		agentErr(w, http.StatusNotFound, "not_found", "no device named %q", name)
		return
	}
	lines, err := agentLogcatLines(r.URL.Query().Get("lines"))
	if err != nil {
		agentErr(w, http.StatusBadRequest, "bad_request", "%s", err.Error())
		return
	}
	c, ok := m.agentAdbClient(w, d.ID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), agentLogcatTimeout+opExecGrace)
	defer cancel()
	res, err := c.Exec(ctx, "logcat -d -t "+strconv.Itoa(lines), agentLogcatTimeout)
	if err != nil {
		agentAdbErr(w, c, err)
		return
	}
	if res.TimedOut {
		agentErr(w, http.StatusGatewayTimeout, "timeout", "logcat did not finish within %s", agentLogcatTimeout)
		return
	}
	if res.ExitCode != 0 {
		agentErr(w, http.StatusBadGateway, "internal", "logcat exited with code %d: %s", res.ExitCode, truncateRunes(res.Output, 200))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, res.Output)
}
