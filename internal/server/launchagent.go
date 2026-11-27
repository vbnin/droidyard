package server

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Launch at login. The PKG postinstall script writes the LaunchAgent below and
// loads it. This file lets the server's own UI check it and turn it on or off.
// Enabling writes the plist when it is missing, then runs `launchctl enable`.
// It never runs bootstrap or bootout, so it does not start a second server now.

// launchLabel is the launchd label. It is the label the PKG script uses.
const launchLabel = "com.droidyard.agent"

// launchctlTimeout bounds one launchctl call.
const launchctlTimeout = 10 * time.Second

// launchAgentMu serializes the POST, which writes the plist and changes the
// launchd override.
var launchAgentMu sync.Mutex

// launchAgentView is the answer to GET /api/server/launchagent.
type launchAgentView struct {
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Plist     string `json:"plist"`
	Binary    string `json:"binary"`
}

// launchAgentAction is the answer to POST /api/server/launchagent.
type launchAgentAction struct {
	OK        bool   `json:"ok"`
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
	Note      string `json:"note"`
}

// launchAgentRequest is the body of POST /api/server/launchagent. A pointer, so
// a body without "enabled" is refused instead of meaning false.
type launchAgentRequest struct {
	Enabled *bool `json:"enabled"`
}

// runLaunchctl runs launchctl. Tests replace it through m.launchctl.
func (m *Manager) runLaunchctl(args ...string) (string, error) {
	if m.launchctl != nil {
		return m.launchctl(args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchctlTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "launchctl", args...).CombinedOutput()
	return string(out), err
}

// launchDomain is the launchd domain of the logged-in user.
func launchDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

// launchTarget is the domain and label that enable and disable take.
func launchTarget() string {
	return launchDomain() + "/" + launchLabel
}

// launchAgentPlist is the path of the login item's plist in the LaunchAgents folder.
func (m *Manager) launchAgentPlist() (string, error) {
	dir := m.agentsDir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home folder: %w", err)
		}
		dir = filepath.Join(home, "Library", "LaunchAgents")
	}
	return filepath.Join(dir, launchLabel+".plist"), nil
}

// launchLogPath is the log file the login item writes to. It is the same file
// the PKG script names.
func launchLogPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder: %w", err)
	}
	return filepath.Join(home, "Library", "Logs", "DroidYard.log"), nil
}

// defaultDataRoot is the data folder the server uses when -root is not given.
// It matches the CLI's default. Empty when the home folder is unknown.
func defaultDataRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "DroidYard")
}

// programPath is the path of this program, with symbolic links resolved when
// the link target exists.
func (m *Manager) programPath() (string, error) {
	var p string
	var err error
	if m.executable != nil {
		p, err = m.executable()
	} else {
		p, err = os.Executable()
	}
	if err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return p, nil
}

// launchDisabled reports whether `launchctl print-disabled` lists the label as
// disabled. A line looks like: "com.droidyard.agent" => disabled. A label that
// is not listed is not disabled. The value format is not confirmed on every
// macOS version, so "disabled" and "true" both count as disabled.
func launchDisabled(out, label string) bool {
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, `"`+label+`"`) {
			continue
		}
		_, value, ok := strings.Cut(line, "=>")
		if !ok {
			continue
		}
		v := strings.Trim(strings.TrimSpace(value), ",;")
		return v == "disabled" || v == "true"
	}
	return false
}

// plistBinary returns the first string of ProgramArguments, which is the
// program the login item starts. It returns "" when it cannot tell.
func plistBinary(data []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	pendingArgs, inArgs := false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch {
		case start.Name.Local == "key":
			var key string
			if dec.DecodeElement(&key, &start) != nil {
				return ""
			}
			pendingArgs = key == "ProgramArguments"
		case pendingArgs && start.Name.Local == "array":
			pendingArgs, inArgs = false, true
		case inArgs && start.Name.Local == "string":
			var s string
			if dec.DecodeElement(&s, &start) != nil {
				return ""
			}
			return s
		}
	}
}

// plistWellFormed returns an error when data is not well-formed XML.
func plistWellFormed(data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// xmlText escapes s for use as XML text.
func xmlText(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// buildLaunchPlist returns the plist the login item uses. It matches the one
// the PKG postinstall script writes. root is passed as -root, or "" for the
// default data folder. -sdk and -listen are never passed: the saved config
// applies.
func buildLaunchPlist(bin, root, logPath string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	fmt.Fprintf(&b, "    <key>Label</key>\n    <string>%s</string>\n", xmlText(launchLabel))
	b.WriteString("    <key>ProgramArguments</key>\n    <array>\n")
	fmt.Fprintf(&b, "        <string>%s</string>\n", xmlText(bin))
	b.WriteString("        <string>serve</string>\n")
	if root != "" {
		fmt.Fprintf(&b, "        <string>-root</string>\n        <string>%s</string>\n", xmlText(root))
	}
	b.WriteString("    </array>\n")
	b.WriteString("    <key>RunAtLoad</key>\n    <true/>\n")
	b.WriteString("    <key>KeepAlive</key>\n    <dict>\n        <key>SuccessfulExit</key>\n        <false/>\n    </dict>\n")
	fmt.Fprintf(&b, "    <key>StandardOutPath</key>\n    <string>%s</string>\n", xmlText(logPath))
	fmt.Fprintf(&b, "    <key>StandardErrorPath</key>\n    <string>%s</string>\n", xmlText(logPath))
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

// inTempFolder reports whether path is inside a temporary folder. A login item
// must not point at a throwaway build.
func inTempFolder(path string) bool {
	for _, dir := range []string{os.TempDir(), "/tmp", "/var/folders", "/private/var/folders", "/private/tmp"} {
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// launchctlFailure names the failed launchctl call and its output.
func launchctlFailure(verb string, out string, err error) error {
	return fmt.Errorf("launchctl %s failed: %v %s", verb, err, strings.TrimSpace(out))
}

// launchAgentState reads the login item: whether its plist exists, whether
// launchd has it disabled, and what binary it starts. When the launchctl check
// fails, the item counts as enabled.
func (m *Manager) launchAgentState() (launchAgentView, error) {
	plist, err := m.launchAgentPlist()
	if err != nil {
		return launchAgentView{}, err
	}
	v := launchAgentView{Enabled: true, Plist: plist}
	if _, err := os.Stat(plist); err == nil {
		v.Installed = true
		if data, err := os.ReadFile(plist); err == nil {
			v.Binary = plistBinary(data)
		}
	}
	if out, err := m.runLaunchctl("print-disabled", launchDomain()); err == nil {
		v.Enabled = !launchDisabled(out, launchLabel)
	}
	return v, nil
}

// GET /api/server/launchagent -> {installed, enabled, plist, binary}.
func (m *Manager) handleLaunchAgentGet(w http.ResponseWriter, r *http.Request) {
	v, err := m.launchAgentState()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// POST /api/server/launchagent {enabled} -> {ok, installed, enabled, note}.
func (m *Manager) handleLaunchAgentPost(w http.ResponseWriter, r *http.Request) {
	var in launchAgentRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	if in.Enabled == nil {
		writeError(w, http.StatusBadRequest, "enabled is required: true or false")
		return
	}
	launchAgentMu.Lock()
	defer launchAgentMu.Unlock()
	plist, err := m.launchAgentPlist()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var note string
	if *in.Enabled {
		bin, err := m.ensureLaunchAgent(plist)
		if err != nil {
			writeErr(w, err)
			return
		}
		if out, err := m.runLaunchctl("enable", launchTarget()); err != nil {
			writeError(w, http.StatusInternalServerError, launchctlFailure("enable", out, err).Error())
			return
		}
		log.Printf("launch at login: enabled (plist %s, starts %s)", plist, bin)
		note = fmt.Sprintf("Takes effect at your next login. The login item starts %s. Turning it on does not start a second server now.", bin)
	} else {
		if out, err := m.runLaunchctl("disable", launchTarget()); err != nil {
			writeError(w, http.StatusInternalServerError, launchctlFailure("disable", out, err).Error())
			return
		}
		log.Printf("launch at login: disabled (plist %s kept)", plist)
		note = "Takes effect at your next login. The login item stays in place but is turned off. The running server is not stopped."
	}
	_, statErr := os.Stat(plist)
	writeJSON(w, http.StatusOK, launchAgentAction{
		OK:        true,
		Installed: statErr == nil,
		Enabled:   *in.Enabled,
		Note:      note,
	})
}

// ensureLaunchAgent writes the plist when it is missing and returns the binary
// the login item starts. An existing plist is kept as it is. A binary in a
// temporary folder is refused with 409.
func (m *Manager) ensureLaunchAgent(plist string) (string, error) {
	exe, err := m.programPath()
	if err != nil {
		return "", httpError(http.StatusInternalServerError, "find this program: %v", err)
	}
	if inTempFolder(exe) {
		return "", httpError(http.StatusConflict, "this program runs from a temporary folder (%s), so a login item would start a throwaway build. Install DroidYard first, then turn this on again.", exe)
	}
	data, err := os.ReadFile(plist)
	switch {
	case err == nil:
		// The plist exists. Check the binary it already starts.
		if bin := plistBinary(data); inTempFolder(bin) {
			return "", httpError(http.StatusConflict, "the login item %s starts %s, which is in a temporary folder. Reinstall DroidYard, then turn this on again.", plist, bin)
		}
		return plistBinary(data), nil
	case !os.IsNotExist(err):
		return "", httpError(http.StatusInternalServerError, "read %s: %v", plist, err)
	}

	logPath, err := launchLogPath()
	if err != nil {
		return "", httpError(http.StatusInternalServerError, "%v", err)
	}
	root := ""
	if m.root != defaultDataRoot() {
		root = m.root
	}
	content := buildLaunchPlist(exe, root, logPath)
	// The path must survive escaping unchanged, or the plist would start another program.
	if err := plistWellFormed(content); err != nil || plistBinary(content) != exe {
		return "", httpError(http.StatusConflict, "the program path %q cannot be written into a login item safely", exe)
	}
	dir := filepath.Dir(plist)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", httpError(http.StatusInternalServerError, "create %s: %v", dir, err)
	}
	if err := writeFileAtomic(plist, content); err != nil {
		return "", httpError(http.StatusInternalServerError, "write %s: %v", plist, err)
	}
	// The plist is a normal readable file, as the PKG one is.
	if err := os.Chmod(plist, 0o644); err != nil {
		return "", httpError(http.StatusInternalServerError, "set the mode of %s: %v", plist, err)
	}
	log.Printf("launch at login: wrote %s (starts %s)", plist, exe)
	return exe, nil
}
