package server

import (
	"net/http"
	"os"
	"runtime"
)

// recommendedFreeBytes is the free space the Setup Wizard asks for on the
// volume that holds the DroidYard data folder: 10 GiB. It is a guess, not
// measured: the emulator and platform-tools are a few hundred MB, one system
// image is about 2 GB to download and more once extracted, and one device
// defaults to a 6 GB disk. Falling short is a warning in the wizard, never a
// block (installs and device creation enforce their own limits).
const recommendedFreeBytes int64 = 10 << 30

// setupHost is the host part of GET /api/setup/check.
type setupHost struct {
	Arch      string `json:"arch"`      // runtime.GOARCH: "arm64" or "amd64"
	OSVersion string `json:"osVersion"` // macOS product version, "" when unknown
}

// setupStorage is the storage part of GET /api/setup/check. Path is the data
// folder (state, AVDs and logs live there), and free space is measured on its
// volume. On an error FreeBytes is 0, Enough is false and Error says why.
type setupStorage struct {
	Path          string `json:"path"`
	SDKPath       string `json:"sdkPath"`
	AVDPath       string `json:"avdPath"`
	RequiredBytes int64  `json:"requiredBytes"`
	FreeBytes     int64  `json:"freeBytes"`
	Enough        bool   `json:"enough"`
	Exists        bool   `json:"exists"`
	Error         string `json:"error,omitempty"`
}

// setupPrereq summarises the SDK tools. GET /api/prereq has the versions.
type setupPrereq struct {
	Emulator      bool `json:"emulator"`
	PlatformTools bool `json:"platformTools"`
	Ready         bool `json:"ready"`
}

// setupView is the body of GET /api/setup/check.
type setupView struct {
	Host    setupHost    `json:"host"`
	Storage setupStorage `json:"storage"`
	Prereq  setupPrereq  `json:"prereq"`
}

// handleSetupCheck serves GET /api/setup/check: what the Setup Wizard needs
// that the other endpoints do not already carry. It never fails on a bad
// folder: the problem is reported in storage.error.
func (m *Manager) handleSetupCheck(w http.ResponseWriter, r *http.Request) {
	st := setupStorage{
		Path:          m.root,
		SDKPath:       m.sdkRoot,
		AVDPath:       m.emu.AVDHome,
		RequiredBytes: recommendedFreeBytes,
	}
	_, statErr := os.Stat(m.root)
	st.Exists = statErr == nil
	if free, err := m.freeBytes(m.root); err != nil {
		st.Error = err.Error()
	} else {
		st.FreeBytes = free
		st.Enough = free >= st.RequiredBytes
	}
	emu := probeEmulator(m.sdkRoot).Installed
	pt := probePlatformTools(m.sdkRoot).Installed
	writeJSON(w, http.StatusOK, setupView{
		Host:    setupHost{Arch: runtime.GOARCH, OSVersion: hostOSVersion()},
		Storage: st,
		Prereq:  setupPrereq{Emulator: emu, PlatformTools: pt, Ready: emu && pt},
	})
}
