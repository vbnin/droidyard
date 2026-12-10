package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"strings"
	"time"

	"droidyard"
	"droidyard/web"
)

// maxConfigBody caps the size of a POST /api/config body.
const maxConfigBody = 4 << 10

// writeJSON writes v as JSON with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes the API error shape: {"error":"plain message"}.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// route is one API route: a ServeMux pattern ("METHOD /path") and its handler.
type route struct {
	pattern string
	handler http.HandlerFunc
}

// routeList is every route the server answers. The auth tests walk it, so a
// new route cannot skip the access-token check by being left out of a list.
func (m *Manager) routeList() []route {
	return []route{
		{"GET /{$}", handleIndex},
		{"GET /api/health", m.handleHealth},
		{"GET /api/auth/status", m.handleAuthStatus},
		{"GET /api/auth/challenge", m.handleChallenge},
		{"POST /api/auth/login", m.handleLogin},
		{"POST /api/auth/logout", m.handleLogout},
		{"POST /api/auth/token", m.handleGenerateToken},
		{"POST /api/auth/revoke", m.handleRevokeToken},
		{"GET /api/agent-tokens", m.handleAgentTokensList},
		{"POST /api/agent-tokens", m.handleAgentTokenCreate},
		{"POST /api/agent-tokens/revoke", m.handleAgentTokenRevoke},
		{"GET /api/agent/info", m.agentHandler(m.handleAgentInfo)},
		{"GET /api/agent/guide", m.agentHandler(handleAgentGuide)},
		{"GET /api/agent/openapi.json", m.agentHandler(handleAgentOpenAPI)},
		{"POST /api/agent/devices", m.agentHandler(m.handleAgentDeviceCreate)},
		{"GET /api/agent/devices", m.agentHandler(m.handleAgentDeviceList)},
		{"GET /api/agent/devices/{name}", m.agentHandler(m.handleAgentDeviceGet)},
		{"GET /api/agent/devices/{name}/wait", m.agentHandler(m.handleAgentDeviceWait)},
		{"POST /api/agent/devices/{name}/exec", m.agentHandler(m.handleAgentDeviceExec)},
		{"POST /api/agent/devices/{name}/extend", m.agentHandler(m.handleAgentDeviceExtend)},
		{"DELETE /api/agent/devices/{name}", m.agentHandler(m.handleAgentDeviceDestroy)},
		{"GET /api/agent/devices/{name}/screenshot", m.agentHandler(m.handleAgentDeviceScreenshot)},
		{"GET /api/agent/devices/{name}/logcat", m.agentHandler(m.handleAgentDeviceLogcat)},
		{"GET /api/tls", m.handleTLSStatus},
		{"POST /api/tls/self-signed", m.handleTLSSelfSigned},
		{"GET /api/readme", handleReadme},
		{"GET /api/changelog", handleChangelog},
		{"GET /api/info", m.handleInfo},
		{"GET /api/performance", m.handlePerformance},
		{"GET /api/device/log", m.handleDeviceLog},
		{"GET /api/server/log", m.handleServerLog},
		{"GET /api/config", m.handleGetConfig},
		{"POST /api/config", m.handleSetConfig},
		{"GET /api/update", m.handleGetUpdate},
		{"POST /api/update/dismiss", m.handleUpdateDismiss},
		{"GET /api/history", m.handleHistory},
		{"GET /api/scheduler", m.handleScheduler},
		{"GET /api/setup/check", m.handleSetupCheck},
		{"GET /api/prereq", m.handlePrereq},
		{"POST /api/prereq/install", m.handlePrereqInstall},
		{"GET /api/images", m.handleImages},
		{"POST /api/images/install", m.handleImageInstall},
		{"POST /api/images/delete", m.handleImageDelete},
		{"GET /api/tasks", m.handleTasks},
		{"POST /api/task/cancel", m.handleTaskCancel},
		{"GET /api/activity", m.handleActivity},
		{"GET /api/devices", m.handleDevices},
		{"POST /api/devices/refresh", m.handleDevicesRefresh},
		{"GET /api/profiles", handleProfiles},
		{"POST /api/device/create", m.handleDeviceCreate},
		{"POST /api/device/batch", m.handleDeviceBatch},
		{"POST /api/device/run", m.handleDeviceRun},
		{"POST /api/device/restart", m.handleDeviceRestart},
		{"POST /api/device/stop", m.handleDeviceStop},
		{"POST /api/device/delete", m.handleDeviceDelete},
		{"POST /api/device/args", m.handleDeviceArgs},
		{"POST /api/device/notes", m.handleDeviceNotes},
		{"POST /api/device/edit", m.handleDeviceEdit},
		{"POST /api/device/serial", m.handleDeviceSerial},
		{"POST /api/device/wipe", m.handleDeviceWipe},
		{"GET /api/device/info", m.handleDeviceInfo},
		{"POST /api/device/exec", m.handleDeviceExec},
		{"GET /api/device/packages", m.handleDevicePackages},
		{"POST /api/device/uninstall", m.handleDeviceUninstall},
		{"POST /api/device/start-app", m.handleDeviceStartApp},
		{"POST /api/device/force-stop", m.handleDeviceForceStop},
		{"POST /api/device/open-url", m.handleDeviceOpenURL},
		{"POST /api/device/delete-file", m.handleDeviceDeleteFile},
		{"POST /api/device/install", m.handleDeviceInstall},
		{"POST /api/device/push", m.handleDevicePush},
		{"GET /api/device/pull", m.handleDevicePull},
		{"GET /api/device/screenshot", m.handleDeviceScreenshot},
		{"POST /api/device/power", m.handleDevicePower},
		{"POST /api/device/input", m.handleDeviceInput},
		{"POST /api/device/setting", m.handleDeviceSetting},
		{"POST /api/device/config", m.handleDeviceConfig},
		{"POST /api/device/relay", m.handleDeviceRelay},
		{"POST /api/device/console", m.handleDeviceConsole},
		{"GET /api/device/snapshots", m.handleDeviceSnapshots},
		{"POST /api/device/snapshot", m.handleDeviceSnapshot},
		{"POST /api/device/enroll-qr", m.handleEnrollQR},
		{"POST /api/device/enroll-qr/clear", m.handleEnrollQRClear},
		{"POST /api/device/enroll", m.handleDeviceEnroll},
		{"GET /api/enroll-profiles", m.handleEnrollProfilesList},
		{"POST /api/enroll-profiles", m.handleEnrollProfileCreate},
		{"POST /api/enroll-profiles/update", m.handleEnrollProfileUpdate},
		{"POST /api/enroll-profiles/delete", m.handleEnrollProfileDelete},
		{"POST /api/server/restart", m.handleRestart},
		{"POST /api/server/stop", m.handleStop},
		{"GET /api/server/launchagent", m.handleLaunchAgentGet},
		{"POST /api/server/launchagent", m.handleLaunchAgentPost},
		{"GET /events", m.handleEvents},
	}
}

// routes registers the API. Method patterns make the mux answer 405 for other
// methods.
func (m *Manager) routes() *http.ServeMux {
	mux := http.NewServeMux()
	for _, r := range m.routeList() {
		mux.HandleFunc(r.pattern, r.handler)
	}
	return mux
}

func handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(web.Index)
}

func handleReadme(w http.ResponseWriter, r *http.Request) {
	serveDoc(w, "README.md", "text/markdown; charset=utf-8")
}

func handleChangelog(w http.ResponseWriter, r *http.Request) {
	serveDoc(w, "CHANGELOG.md", "text/markdown; charset=utf-8")
}

// serveDoc writes an embedded document from the root package.
func serveDoc(w http.ResponseWriter, name, contentType string) {
	b, err := droidyard.Docs.ReadFile(name)
	if err != nil {
		writeError(w, http.StatusNotFound, name+" is not embedded")
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(b)
}

type infoView struct {
	Version  string `json:"version"`
	Root     string `json:"root"`
	Listen   string `json:"listen"`
	HostArch string `json:"hostArch"`
	// ADBPort is the adb server port the emulators and adb use.
	ADBPort int `json:"adbPort"`
	// SDKPath is the SDK folder this server uses. SDKSavedPath is the one saved
	// in the config. They differ after a change until the server restarts.
	SDKPath      string `json:"sdkPath"`
	SDKSavedPath string `json:"sdkSavedPath"`
	// AVDPath is the virtual devices folder this server uses. AVDSavedPath is
	// the one saved in the config. They differ after a change until restart.
	AVDPath      string `json:"avdPath"`
	AVDSavedPath string `json:"avdSavedPath"`
	// AVDError is the reason the saved virtual devices folder cannot be used.
	// It is empty unless the server could not use that folder at startup.
	AVDError string `json:"avdError"`
}

func (m *Manager) handleInfo(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	saved := m.cfg.SDKPath
	avdSaved := m.cfg.AVDPath
	avdErr := m.avdIgnoredReasonLocked()
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, infoView{
		Version:      droidyard.Version,
		Root:         m.root,
		Listen:       m.listen,
		HostArch:     runtime.GOARCH,
		ADBPort:      m.emu.ADBPort,
		SDKPath:      m.sdkRoot,
		SDKSavedPath: saved,
		AVDPath:      m.emu.AVDHome,
		AVDSavedPath: avdSaved,
		AVDError:     avdErr,
	})
}

func (m *Manager) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, cfg)
}

// configPatch is the body of POST /api/config. A nil field was not sent.
type configPatch struct {
	MaxRunning         *int      `json:"maxRunning"`
	ServerLabel        *string   `json:"serverLabel"`
	Listen             *string   `json:"listen"`
	HistoryDays        *int      `json:"historyDays"`
	LogPath            *string   `json:"logPath"`
	SDKPath            *string   `json:"sdkPath"`
	AVDPath            *string   `json:"avdPath"`
	TLSEnabled         *bool     `json:"tlsEnabled"`
	TLSCertPath        *string   `json:"tlsCertPath"`
	TLSKeyPath         *string   `json:"tlsKeyPath"`
	ShowAgentFeatures  *bool     `json:"showAgentFeatures"`
	DisableUpdateCheck *bool     `json:"disableUpdateCheck"`
	FirstRunCompleted  *bool     `json:"firstRunCompleted"`
	OperatorRole       *string   `json:"operatorRole"`
	IntervalMinutes    *int      `json:"intervalMinutes"`
	WindowMinutes      *int      `json:"windowMinutes"`
	MaxConcurrent      *int      `json:"maxConcurrent"`
	SchedulerMode      *string   `json:"schedulerMode"`
	Excluded           *[]string `json:"excluded"`
	DailyEnabled       *bool     `json:"dailyEnabled"`
	DailyStart         *string   `json:"dailyStart"`
	DailyStop          *string   `json:"dailyStop"`
	Paused             *bool     `json:"paused"`
	SchedulerHeadless  *bool     `json:"schedulerHeadless"`
	AgentEnabled       *bool     `json:"agentEnabled"`
	AgentMaxLeaseMin   *int      `json:"agentMaxLeaseMin"`
	AgentTemplates     *[]string `json:"agentTemplates"`
}

// apply merges the fields that were sent into c. Whole numbers are clamped
// to their range, except maxRunning, which is rejected when out of range. A
// bad text value returns an error that names the field.
func (p configPatch) apply(c Config) (Config, error) {
	if p.MaxRunning != nil {
		if *p.MaxRunning < minMaxRunning || *p.MaxRunning > maxMaxRunning {
			return c, fmt.Errorf("maxRunning must be between %d and %d", minMaxRunning, maxMaxRunning)
		}
		c.MaxRunning = *p.MaxRunning
	}
	if p.ServerLabel != nil {
		v := strings.TrimSpace(*p.ServerLabel)
		if len([]rune(v)) > maxLabelLen {
			return c, fmt.Errorf("serverLabel must be at most %d characters", maxLabelLen)
		}
		c.ServerLabel = v
	}
	if p.OperatorRole != nil {
		v := strings.TrimSpace(*p.OperatorRole)
		if len([]rune(v)) > maxLabelLen {
			return c, fmt.Errorf("operatorRole must be at most %d characters", maxLabelLen)
		}
		c.OperatorRole = v
	}
	if p.Listen != nil {
		v := strings.TrimSpace(*p.Listen)
		if v != "" {
			if err := validHostPort(v); err != nil {
				return c, fmt.Errorf("listen must be host:port: %v", err)
			}
		}
		c.Listen = v
	}
	for _, f := range []struct {
		name string
		in   *string
		out  *string
	}{
		{"logPath", p.LogPath, &c.LogPath},
		{"tlsCertPath", p.TLSCertPath, &c.TLSCertPath},
		{"tlsKeyPath", p.TLSKeyPath, &c.TLSKeyPath},
	} {
		if f.in == nil {
			continue
		}
		v := strings.TrimSpace(*f.in)
		if err := validPath(v); err != nil {
			return c, fmt.Errorf("%s %v", f.name, err)
		}
		*f.out = v
	}
	if p.SDKPath != nil {
		v := strings.TrimSpace(*p.SDKPath)
		if err := validSDKPath(v); err != nil {
			return c, fmt.Errorf("sdkPath %v", err)
		}
		c.SDKPath = v
	}
	if p.AVDPath != nil {
		v := strings.TrimSpace(*p.AVDPath)
		if err := validSDKPath(v); err != nil {
			return c, fmt.Errorf("avdPath %v", err)
		}
		c.AVDPath = v
	}
	if p.SchedulerMode != nil {
		if *p.SchedulerMode != modeSequential && *p.SchedulerMode != modeRandom {
			return c, fmt.Errorf("schedulerMode must be %q or %q", modeSequential, modeRandom)
		}
		c.SchedulerMode = *p.SchedulerMode
	}
	if p.DailyStart != nil {
		if !validClock(*p.DailyStart) {
			return c, errors.New("dailyStart must be a time like 08:30")
		}
		c.DailyStart = *p.DailyStart
	}
	if p.DailyStop != nil {
		if !validClock(*p.DailyStop) {
			return c, errors.New("dailyStop must be a time like 22:00")
		}
		c.DailyStop = *p.DailyStop
	}
	if p.Excluded != nil {
		if len(*p.Excluded) > maxExcluded {
			return c, fmt.Errorf("excluded must have at most %d names", maxExcluded)
		}
		c.Excluded = cleanNames(*p.Excluded)
	}
	if p.AgentMaxLeaseMin != nil {
		if *p.AgentMaxLeaseMin < minAgentLeaseMin || *p.AgentMaxLeaseMin > maxAgentLeaseMin {
			return c, fmt.Errorf("agentMaxLeaseMin must be between %d and %d", minAgentLeaseMin, maxAgentLeaseMin)
		}
		c.AgentMaxLeaseMin = *p.AgentMaxLeaseMin
	}
	if p.AgentTemplates != nil {
		if len(*p.AgentTemplates) > maxAgentTemplates {
			return c, fmt.Errorf("agentTemplates must have at most %d names", maxAgentTemplates)
		}
		for _, n := range *p.AgentTemplates {
			if err := checkDeviceName(strings.TrimSpace(n)); err != nil {
				return c, fmt.Errorf("agentTemplates %q: %v", n, err)
			}
		}
		// Names that match no device are removed later, under m.mu.
		c.AgentTemplates = cleanAgentTemplates(*p.AgentTemplates)
	}
	clamp := func(in *int, out *int, lo, hi int) {
		if in == nil {
			return
		}
		*out = min(max(*in, lo), hi)
	}
	clamp(p.HistoryDays, &c.HistoryDays, minHistoryDays, maxHistoryDays)
	clamp(p.IntervalMinutes, &c.IntervalMinutes, 1, maxIntervalMinutes)
	clamp(p.WindowMinutes, &c.WindowMinutes, 1, maxWindowMinutes)
	clamp(p.MaxConcurrent, &c.MaxConcurrent, 1, maxMaxRunning)
	for _, f := range []struct {
		in  *bool
		out *bool
	}{
		{p.TLSEnabled, &c.TLSEnabled},
		{p.ShowAgentFeatures, &c.ShowAgentFeatures},
		{p.DisableUpdateCheck, &c.DisableUpdateCheck},
		{p.FirstRunCompleted, &c.FirstRunCompleted},
		{p.DailyEnabled, &c.DailyEnabled},
		{p.Paused, &c.Paused},
		{p.SchedulerHeadless, &c.SchedulerHeadless},
		{p.AgentEnabled, &c.AgentEnabled},
	} {
		if f.in != nil {
			*f.out = *f.in
		}
	}
	return c, nil
}

// handleSetConfig merges the fields present in the body into the config. A
// missing field keeps its current value, and a bad one answers 400 naming it,
// with nothing changed. A new listen address and the TLS settings apply at the
// next restart. sdkPath and avdPath are stored and apply at the next start too.
// avdPath cannot change while any device exists (409). logPath is stored but
// not used yet. If the state cannot be saved, the change is rolled back and
// the response is 500.
func (m *Manager) handleSetConfig(w http.ResponseWriter, r *http.Request) {
	limitRead(w)
	var in configPatch
	r.Body = http.MaxBytesReader(w, r.Body, maxConfigBody)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s has the wrong type: expected %s", te.Field, te.Type))
			return
		}
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	if in.Listen != nil {
		// With the token revoke: a network address and a token removal must
		// not both pass on the old state.
		m.policyMu.Lock()
		defer m.policyMu.Unlock()
	}
	// The file and certificate checks run without m.mu (a slow disk or a
	// FIFO must not stop the API). The config is checked again before it is
	// saved, and the whole thing repeats when another save got in between.
	var prev, next Config
	var prevHistory []RunEvent
	var err error
	for attempt := 0; ; attempt++ {
		m.mu.Lock()
		prev = m.cfg
		next, err = in.apply(prev)
		if err == nil && in.AgentTemplates != nil {
			next.AgentTemplates = keepExistingTemplates(m.devices, next.AgentTemplates)
		}
		// This is an early answer only. The same check runs again under the lock
		// that saves the config, because a device can appear in between.
		avdBlocked := err == nil && m.avdFolderBlockedLocked(in, prev, next)
		m.mu.Unlock()
		if avdBlocked {
			writeError(w, http.StatusConflict, avdFolderInUseMsg)
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := m.checkConfigChange(in, next); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		m.mu.Lock()
		if reflect.DeepEqual(m.cfg, prev) {
			// The last check before the save: a device created or a name
			// reserved since the first check is seen here, under the same lock.
			if m.avdFolderBlockedLocked(in, prev, next) {
				m.mu.Unlock()
				writeError(w, http.StatusConflict, avdFolderInUseMsg)
				return
			}
			// saveLocked prunes the history in place, so keep a copy to restore.
			prevHistory = append([]RunEvent(nil), m.history...)
			break
		}
		m.mu.Unlock()
		if attempt >= 3 {
			writeError(w, http.StatusConflict, "the configuration changed while it was being saved: try again")
			return
		}
	}
	m.cfg = next
	if err := m.saveLocked(); err != nil {
		m.cfg = prev
		m.history = prevHistory
		m.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "could not save state: "+err.Error())
		return
	}
	cfg := m.cfg
	m.mu.Unlock()
	m.kickScheduler()
	if prev.DisableUpdateCheck && !cfg.DisableUpdateCheck {
		// Turning the check back on asks GitHub now, not at the next daily check.
		go m.checkUpdates()
	}
	writeJSON(w, http.StatusOK, cfg)
}

// keepExistingTemplates drops the agent template names that match no device,
// and the names of devices an agent holds a lease on: a leased device is a
// clone, never an approved template. It always returns a non-nil slice.
func keepExistingTemplates(devs []Device, names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if deviceNamed(devs, n) && !leasedNamed(devs, n) {
			out = append(out, n)
		}
	}
	return out
}

// leasedNamed reports whether a device called name has a lease.
func leasedNamed(devs []Device, name string) bool {
	for _, d := range devs {
		if strings.EqualFold(d.Name, name) && d.Lease != nil {
			return true
		}
	}
	return false
}

// checkConfigChange runs the checks that need the data folder or the token:
// a network listen address needs a token, and the file paths and the TLS pair
// must be usable. It checks only what the patch sent.
func (m *Manager) checkConfigChange(in configPatch, next Config) error {
	if in.Listen != nil && next.Listen != "" && listenExposed(next.Listen) && m.authSt.current() == "" {
		return errors.New("listen must be a loopback address (127.0.0.1, ::1 or localhost). Network access needs an access token. Create one first.")
	}
	if in.LogPath != nil && next.LogPath != "" {
		if _, err := m.checkUserFile(next.LogPath, 0); err != nil {
			return fmt.Errorf("logPath %v", err)
		}
	}
	if in.SDKPath != nil && next.SDKPath != "" {
		if err := checkFolder("sdkPath", next.SDKPath); err != nil {
			return err
		}
	}
	if in.AVDPath != nil && next.AVDPath != "" {
		if err := checkFolder("avdPath", next.AVDPath); err != nil {
			return err
		}
	}
	if in.TLSEnabled != nil || in.TLSCertPath != nil || in.TLSKeyPath != nil {
		return m.checkTLSConfig(next)
	}
	return nil
}

// avdFolderInUseMsg is the 409 answer when avdPath is changed while devices
// exist. The devices live in the current folder, so they must go first.
const avdFolderInUseMsg = "Delete all devices before changing the virtual devices folder."

// avdFolderChangeBlocked reports whether the patch changes avdPath while any
// device exists or any name is reserved for one. reserved is the number of
// reserved names: a batch or an agent plans a name before its AVD exists.
// Setting the same value again is not a change.
func avdFolderChangeBlocked(in configPatch, prev, next Config, devs []Device, reserved int) bool {
	return in.AVDPath != nil && next.AVDPath != prev.AVDPath && len(devs)+reserved > 0
}

// avdFolderBlockedLocked runs avdFolderChangeBlocked against the devices and
// the reserved names as they are now. The caller holds m.mu. resMu is taken
// inside it, the lock order allocMu, mu, resMu.
func (m *Manager) avdFolderBlockedLocked(in configPatch, prev, next Config) bool {
	m.resMu.Lock()
	defer m.resMu.Unlock()
	return avdFolderChangeBlocked(in, prev, next, m.devices, len(m.reservedNames))
}

// checkFolder accepts a folder that does not exist yet (the install or the
// first device creates it) and an existing directory. A file, or a path that
// cannot be looked at, is refused. field names the setting in the error.
func checkFolder(field, p string) error {
	info, err := os.Stat(p)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return fmt.Errorf("%s cannot be read: %v", field, err)
	case !info.IsDir():
		return fmt.Errorf("%s must be a folder, not a file", field)
	}
	return nil
}

// handleDevices serves GET /api/devices: the cached list, with the cached status of
// each device. It probes nothing.
func (m *Manager) handleDevices(w http.ResponseWriter, r *http.Request) {
	m.writeDeviceList(w)
}

// handleDevicesRefresh serves POST /api/devices/refresh. It probes every running
// device now, whatever its cached status says, then answers like GET /api/devices.
// A probe that the request's context cancels is not stored.
func (m *Manager) handleDevicesRefresh(w http.ResponseWriter, r *http.Request) {
	m.runStatus(r.Context(), true)
	m.writeDeviceList(w)
}

// writeDeviceList writes the device list of GET /api/devices.
func (m *Manager) writeDeviceList(w http.ResponseWriter) {
	m.mu.Lock()
	devices := append([]Device{}, m.devices...)
	// The newest StartedAt per device, open or closed runs alike. The history
	// is in start order, but take the maximum so the order does not matter.
	lastRun := make(map[string]time.Time)
	for _, ev := range m.history {
		if t, ok := lastRun[ev.Name]; !ok || ev.StartedAt.After(t) {
			lastRun[ev.Name] = ev.StartedAt
		}
	}
	m.mu.Unlock()
	// deviceViews reads the enroll folder, so it runs outside the lock.
	writeJSON(w, http.StatusOK, map[string][]deviceView{"devices": m.deviceViews(devices, lastRun)})
}

// handleStop answers first, then asks the listener to shut down. Shutdown
// waits for this request to finish, so the answer is delivered.
func (m *Manager) handleStop(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"stopping": true})
	m.requestStop()
}

// handleRestart answers first, then asks the listener to shut down and start
// the same program again. Shutdown waits for this request to finish, so the
// answer is delivered. Running emulators are left running.
func (m *Manager) handleRestart(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	busy := len(m.queue.active) > 0
	m.mu.Unlock()
	if busy {
		writeError(w, http.StatusConflict, "an install is still running: wait for it to finish or cancel it before restarting the server")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"restarting": true})
	m.requestRestart()
}
