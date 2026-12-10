package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"droidyard/internal/emulator"
)

// DeviceState is the lifecycle state of a device, as the API reports it.
type DeviceState string

const (
	DeviceStopped  DeviceState = "stopped"
	DeviceStarting DeviceState = "starting"
	DeviceRunning  DeviceState = "running"
	DeviceStopping DeviceState = "stopping"
	DeviceError    DeviceState = "error"
)

// Device is one Android virtual device. The JSON shape is in docs/dev/api-contract.md.
type Device struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	Profile string `json:"profile"`
	RAMMB   int    `json:"ramMB"`
	DiskGB  int    `json:"diskGB"`
	Port    int    `json:"port"`
	// Serial is the hardware serial number the emulator reports as ro.serialno
	// (see serial.go). Each emulator gets its own serial number, because all
	// emulators of one version report the same default. The serial survives
	// Wipe. A device from an old state file has "" until its next start, which
	// gives it one.
	Serial string `json:"serial"`
	// Window is true while the current run was started with a window. It is
	// false when the device is stopped. Old state files load as false.
	Window bool `json:"window"`
	// PID is the emulator process while it starts, runs or stops. It is saved
	// so a restarted DroidYard can find the process again. Omitted when 0.
	PID       int         `json:"pid,omitempty"`
	State     DeviceState `json:"state"`
	Error     string      `json:"error"`
	CreatedAt time.Time   `json:"createdAt"`
	// Args are extra emulator flags passed at every start, checked by
	// emulator.ValidateArgs. They apply at the next start. Omitted when empty.
	Args []string `json:"args,omitempty"`
	// WipeNext is true when the next start erases the device's data (-wipe-data).
	// It is cleared once that start has launched. Omitted when false.
	WipeNext bool `json:"wipeNext,omitempty"`
	// IPv4Relay is true when the device's guest proxy points at the IPv4 relay
	// (devrelay.go). It survives restarts and wipes, and the proxy is set again
	// when the device boots. Old state files load as false. Omitted when false.
	IPv4Relay bool `json:"ipv4Relay,omitempty"`
	// ProxyStale is true when the guest may still hold the relay's proxy but the
	// relay could not start. The proxy is cleared at the device's next boot.
	// Omitted when false.
	ProxyStale bool `json:"proxyStale,omitempty"`
	// Notes is free text the operator wrote about the device (see device_notes.go).
	// Tags are short labels, at most 10. Old state files load with none, and both
	// are omitted when empty.
	Notes string   `json:"notes,omitempty"`
	Tags  []string `json:"tags,omitempty"`
	// FreshID is set on a clone. Its first boot gives it a new Android ID, then
	// it is cleared (devidentity.go). Omitted when false.
	FreshID bool `json:"freshId,omitempty"`
	// AutoEnroll is the id of an enrollment profile to run once, at the device's
	// first boot (autoenroll.go). The boot clears it before the run is queued, so
	// it is empty after that. Old state files load with "". Omitted when empty.
	AutoEnroll string `json:"autoEnroll,omitempty"`
	// EnrollProfile is the name (not the token or link) of the enrollment profile
	// whose enrollment last succeeded on this device. It is set by a successful
	// enrollment (enrolldevice.go), cleared by a wipe, and cleared when a probe
	// finds no management and no enrollment is running (devstatus.go). A clone does
	// not copy it. Old state files load with "". Omitted when empty.
	EnrollProfile string `json:"enrollProfile,omitempty"`
	// Lease is set only for a device an agent created. The lease checker
	// (lease.go) deletes such a device when the lease ends. Omitted when nil.
	Lease *Lease `json:"lease,omitempty"`
}

// Lease is the agent's claim on a device: who holds it, until when, and which
// template it was cloned from.
type Lease struct {
	// Owner is the token name, for display only. Ownership is decided by OwnerID:
	// a token name can be reused after a revoke, a token's ID cannot.
	Owner string `json:"owner"`
	// OwnerID is the stable identity of the token (agentPrincipal.ID). A lease
	// saved before this field existed has "" and matches no token.
	OwnerID  string    `json:"ownerId"`
	Expires  time.Time `json:"expires"`
	Template string    `json:"template"`
	// Ending is set by the lease checker (lease.go) once it has decided to delete
	// the device. From then on an agent extend is refused, so a late extend cannot
	// save a device that is being deleted. It stays set while a failed delete is
	// retried. Omitted when false.
	Ending bool `json:"ending,omitempty"`
}

// deviceView is a Device as the device list shows it. EnrollQR is read from the
// enroll folder when the list is built. Status is the cached probe of a running
// device (devstatus.go), omitted otherwise. Neither is saved in state.json.
type deviceView struct {
	Device
	EnrollQR bool          `json:"enrollQR"`
	Status   *deviceStatus `json:"status,omitempty"`
	// LastRun is the start of the device's newest run in the run history, not
	// from state.json. Omitted when the history has no run for the device.
	LastRun *time.Time `json:"lastRun,omitempty"`
}

// UnmarshalJSON loads a stored device. Stored args that no longer pass
// emulator.ValidateArgs are dropped and logged, so one bad record does not stop
// startup. Every other field decodes as before. Note that a struct which embeds
// Device inherits this method, so it must not be decoded from JSON.
func (d *Device) UnmarshalJSON(b []byte) error {
	type plain Device // no methods, so no recursion
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	if len(p.Args) > 0 {
		if err := emulator.ValidateArgs(p.Args); err != nil {
			log.Printf("device %s: stored emulator args dropped: %v", p.ID, err)
			p.Args = nil
		}
	}
	*d = Device(p)
	return nil
}

// Task is the progress of a long job such as an SDK install or an image download.
type Task struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	State   string `json:"state"` // running, done, error or cancelled
	Percent int    `json:"percent"`
	Error   string `json:"error"`
	// Step is the last step text the task reported, such as an enrollment step.
	// It stays after the task finishes. Omitted when empty.
	Step string `json:"step,omitempty"`
}

// Config holds the settings the UI can change.
type Config struct {
	MaxRunning int `json:"maxRunning"` // devices allowed to run at once

	ServerLabel string `json:"serverLabel"` // shown in the UI header, at most maxLabelLen chars
	// Listen is host:port. Empty means the --addr flag or DROIDYARD_ADDR. A
	// change applies at the next start. A non-loopback host needs an access token.
	Listen      string `json:"listen"`
	HistoryDays int    `json:"historyDays"` // run history retention, minHistoryDays..maxHistoryDays
	LogPath     string `json:"logPath"`     // empty means the default log folder
	// SDKPath is the Android SDK folder to use at the next start. Empty means
	// Root/sdk. The -sdk flag wins over it. See validSDKPath.
	SDKPath string `json:"sdkPath"`
	// AVDPath is the virtual devices folder to use at the next start. Empty
	// means Root/avd. It uses the same rules as SDKPath (validSDKPath). It
	// cannot change while devices exist.
	AVDPath string `json:"avdPath"`
	// TLS settings apply at the next start. Empty paths mean the managed
	// self-signed certificate.
	TLSEnabled        bool   `json:"tlsEnabled"`
	TLSCertPath       string `json:"tlsCertPath"`
	TLSKeyPath        string `json:"tlsKeyPath"`
	ShowAgentFeatures bool   `json:"showAgentFeatures"`
	FirstRunCompleted bool   `json:"firstRunCompleted"`
	OperatorRole      string `json:"operatorRole"`
	// DisableUpdateCheck turns off the update check. False (the default)
	// means checks are on. Old state files decode to false.
	DisableUpdateCheck bool `json:"disableUpdateCheck"`

	// Device scheduler. Nothing reads these yet.
	IntervalMinutes int      `json:"intervalMinutes"`
	WindowMinutes   int      `json:"windowMinutes"`
	MaxConcurrent   int      `json:"maxConcurrent"`
	SchedulerMode   string   `json:"schedulerMode"` // "sequential" or "random"
	Excluded        []string `json:"excluded"`      // device names the scheduler skips
	DailyEnabled    bool     `json:"dailyEnabled"`
	DailyStart      string   `json:"dailyStart"` // HH:MM, 24 hour
	DailyStop       string   `json:"dailyStop"`  // HH:MM, 24 hour
	Paused          bool     `json:"paused"`
	// SchedulerHeadless starts the devices the scheduler picks without a window.
	// Off (the default) means they start with a window.
	SchedulerHeadless bool `json:"schedulerHeadless"`

	// AI agent API. AgentEnabled switches /api/agent/* on. AgentMaxLeaseMin caps
	// a lease in minutes. AgentTemplates are the device names an agent may
	// create devices from (at most maxAgentTemplates, never null in JSON).
	AgentEnabled     bool     `json:"agentEnabled"`
	AgentMaxLeaseMin int      `json:"agentMaxLeaseMin"`
	AgentTemplates   []string `json:"agentTemplates"`
}

// Run triggers recorded in the run history.
const (
	TriggerManual    = "manual"
	TriggerScheduler = "scheduler"
	TriggerAgent     = "agent"
)

// RunEvent is one entry of the run history: a device that was started.
// StoppedAt is nil while the run is open. StopUnknown marks a run whose stop
// was never seen (the server went away while it ran). Its StoppedAt equals
// StartedAt, so no later stop is credited to it.
type RunEvent struct {
	Name        string     `json:"name"`
	StartedAt   time.Time  `json:"startedAt"`
	StoppedAt   *time.Time `json:"stoppedAt,omitempty"`
	Trigger     string     `json:"trigger"`
	StopUnknown bool       `json:"stopUnknown,omitempty"`
}

const (
	minMaxRunning = 1
	maxMaxRunning = 32

	maxLabelLen    = 100
	maxPathLen     = 1024
	maxSDKPathLen  = 400 // bytes
	minHistoryDays = 1
	maxHistoryDays = 3650

	defaultMaxRunning      = 4
	defaultHistoryDays     = 60
	defaultIntervalMinutes = 5
	defaultWindowMinutes   = 120
	defaultMaxConcurrent   = 1
	maxIntervalMinutes     = 1440
	maxWindowMinutes       = 1440
	maxExcluded            = 1000

	minAgentLeaseMin     = 5
	maxAgentLeaseMin     = 1440
	defaultAgentLeaseMin = 60
	maxAgentTemplates    = 20

	modeSequential = "sequential"
	modeRandom     = "random"
)

// defaultConfig returns the settings of a new server. A state file that lacks a
// key keeps the value here.
func defaultConfig() Config {
	return Config{
		MaxRunning:       defaultMaxRunning,
		HistoryDays:      defaultHistoryDays,
		IntervalMinutes:  defaultIntervalMinutes,
		WindowMinutes:    defaultWindowMinutes,
		MaxConcurrent:    defaultMaxConcurrent,
		SchedulerMode:    modeSequential,
		Excluded:         []string{},
		DailyEnabled:     true,
		DailyStart:       "08:30",
		DailyStop:        "22:00",
		Paused:           true,
		AgentMaxLeaseMin: defaultAgentLeaseMin,
		AgentTemplates:   []string{},
	}
}

// normalizeConfig repairs a stored config: numbers are clamped, and a text
// value that fails validation goes back to its default.
func normalizeConfig(c Config) Config {
	def := defaultConfig()
	c.MaxRunning = clampMaxRunning(c.MaxRunning)
	c.HistoryDays = clampInt(c.HistoryDays, minHistoryDays, maxHistoryDays, def.HistoryDays)
	c.IntervalMinutes = clampInt(c.IntervalMinutes, 1, maxIntervalMinutes, def.IntervalMinutes)
	c.WindowMinutes = clampInt(c.WindowMinutes, 1, maxWindowMinutes, def.WindowMinutes)
	c.MaxConcurrent = clampInt(c.MaxConcurrent, 1, maxMaxRunning, def.MaxConcurrent)
	c.AgentMaxLeaseMin = clampInt(c.AgentMaxLeaseMin, minAgentLeaseMin, maxAgentLeaseMin, def.AgentMaxLeaseMin)
	c.AgentTemplates = cleanAgentTemplates(c.AgentTemplates)
	if c.SchedulerMode != modeSequential && c.SchedulerMode != modeRandom {
		c.SchedulerMode = def.SchedulerMode
	}
	if !validClock(c.DailyStart) {
		c.DailyStart = def.DailyStart
	}
	if !validClock(c.DailyStop) {
		c.DailyStop = def.DailyStop
	}
	if len([]rune(c.ServerLabel)) > maxLabelLen {
		c.ServerLabel = string([]rune(c.ServerLabel)[:maxLabelLen])
	}
	if len([]rune(c.OperatorRole)) > maxLabelLen {
		c.OperatorRole = string([]rune(c.OperatorRole)[:maxLabelLen])
	}
	if c.Listen != "" && validHostPort(c.Listen) != nil {
		c.Listen = ""
	}
	for _, p := range []*string{&c.LogPath, &c.TLSCertPath, &c.TLSKeyPath} {
		if validPath(*p) != nil {
			*p = ""
		}
	}
	// A saved SDK folder that fails the text check is ignored, and logged here.
	if err := validSDKPath(c.SDKPath); err != nil {
		log.Printf("ignoring the saved SDK folder %q: %v", c.SDKPath, err)
		c.SDKPath = ""
	}
	// A saved AVD folder that fails the text check is ignored, and logged here.
	if err := validSDKPath(c.AVDPath); err != nil {
		log.Printf("ignoring the saved AVD folder %q: %v", c.AVDPath, err)
		c.AVDPath = ""
	}
	c.Excluded = cleanNames(c.Excluded)
	if len(c.Excluded) > maxExcluded {
		c.Excluded = c.Excluded[:maxExcluded]
	}
	return c
}

// clampInt limits n to lo..hi. A zero n (a missing field) gets def.
func clampInt(n, lo, hi, def int) int {
	switch {
	case n == 0:
		return def
	case n < lo:
		return lo
	case n > hi:
		return hi
	}
	return n
}

// validClock reports whether s is a 24 hour HH:MM time.
func validClock(s string) bool {
	_, err := time.Parse("15:04", s)
	return err == nil && len(s) == 5
}

// validHostPort checks a listen address: a host (may be empty) and a port 1..65535.
// The host is an IP address, "localhost" or a plain host name (letters, digits,
// dots and hyphens). Nothing that could change where a link goes (@ / ? # or
// spaces) is accepted.
func validHostPort(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !validListenHost(host) {
		return errors.New("host must be an IP address or a plain host name")
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strings.Trim(port, "0123456789") != "" {
		return errors.New("port must be 1 to 65535")
	}
	return nil
}

// validListenHost accepts "", an IP address, or a host name of letters, digits,
// dots and hyphens (labels of 1 to 63 characters, 253 in all).
func validListenHost(host string) bool {
	if host == "" || net.ParseIP(host) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// validPath accepts "" or a clean absolute path of reasonable length. It looks
// at the text only; checkUserFile also looks at the file.
func validPath(p string) error {
	switch {
	case p == "":
		return nil
	case len(p) > maxPathLen:
		return fmt.Errorf("must be at most %d characters", maxPathLen)
	case strings.ContainsRune(p, 0):
		return errors.New("must not contain a NUL character")
	case !filepath.IsAbs(p):
		return errors.New("must be an absolute path")
	case filepath.Clean(p) != p:
		return errors.New("must be a clean path (no .. parts, doubled or trailing slashes)")
	}
	return nil
}

// validSDKPath accepts "" (the default folder) or a clean absolute path of at
// most maxSDKPathLen bytes with no control characters. It looks at the text
// only: whether the folder exists or is a directory is checked where the path
// is saved (checkFolder) or used at startup (usableSDKDir). avdPath uses
// the same rule, so it is validated with this function too.
func validSDKPath(p string) error {
	switch {
	case p == "":
		return nil
	case len(p) > maxSDKPathLen:
		return fmt.Errorf("must be at most %d bytes", maxSDKPathLen)
	case strings.IndexFunc(p, unicode.IsControl) >= 0:
		return errors.New("must not contain control characters")
	case !filepath.IsAbs(p):
		return errors.New("must be an absolute path")
	case filepath.Clean(p) != p:
		return errors.New("must be a clean path (no .. parts, doubled or trailing slashes)")
	}
	return nil
}

// cleanNames trims names, drops empty and repeated ones, and always returns a
// non-nil slice so the JSON is [] and not null.
func cleanNames(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, n := range in {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// cleanAgentTemplates keeps the names that pass checkDeviceName, trimmed. A name
// repeated in any letter case is kept once. At most maxAgentTemplates are kept.
// It always returns a non-nil slice so the JSON is [] and not null.
func cleanAgentTemplates(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, n := range in {
		n = strings.TrimSpace(n)
		key := strings.ToLower(n)
		if checkDeviceName(n) != nil || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, n)
		if len(out) == maxAgentTemplates {
			break
		}
	}
	return out
}

// clampMaxRunning replaces a stored value that is out of range. A missing or
// zero value gets the default.
func clampMaxRunning(n int) int {
	switch {
	case n < minMaxRunning:
		return defaultConfig().MaxRunning
	case n > maxMaxRunning:
		return maxMaxRunning
	}
	return n
}
