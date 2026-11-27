package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"

	"droidyard/internal/sdk"
)

const (
	kindInstallEmulator      = "install-emulator"
	kindInstallPlatformTools = "install-platform-tools"
	kindInstallImage         = "install-image"
)

// spaceFactor estimates the disk space an install needs, as a multiple of the
// archive size: the zip plus its extracted copy. The factor 2 is a guess, not
// measured. sdk.EnoughSpace adds its own 1.5x margin on top.
const spaceFactor = 2

// errNoSpace marks an install refused for lack of free disk space.
var errNoSpace = errors.New("not enough free space")

// toolView is the installed state of one SDK tool.
type toolView struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version"`
}

// prereqView is the body of GET /api/prereq.
type prereqView struct {
	SDKRoot       string   `json:"sdkRoot"`
	Emulator      toolView `json:"emulator"`
	PlatformTools toolView `json:"platformTools"`
	FreeGB        int64    `json:"freeGB"`
}

// handlePrereq serves GET /api/prereq.
func (m *Manager) handlePrereq(w http.ResponseWriter, r *http.Request) {
	free, err := m.freeBytes(m.sdkRoot)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read free space: "+err.Error())
		return
	}
	emu := probeEmulator(m.sdkRoot)
	pt := probePlatformTools(m.sdkRoot)
	writeJSON(w, http.StatusOK, prereqView{
		SDKRoot:       m.sdkRoot,
		Emulator:      toolView{Installed: emu.Installed, Version: emu.Version},
		PlatformTools: toolView{Installed: pt.Installed, Version: pt.Version},
		FreeGB:        free >> 30,
	})
}

// prereqInstallRequest is the optional body of POST /api/prereq/install.
// An empty body is the same as {}.
type prereqInstallRequest struct {
	// Update queues emulator and platform-tools even when they are installed,
	// so the latest versions are fetched.
	Update bool `json:"update"`
}

// handlePrereqInstall serves POST /api/prereq/install. It queues an install for
// each of emulator and platform-tools that is not installed, and returns them.
// With {"update": true} it queues both, installed or not, and refuses with 409
// while any device is not stopped.
func (m *Manager) handlePrereqInstall(w http.ResponseWriter, r *http.Request) {
	var in prereqInstallRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.Update && m.anyDeviceNotStopped() {
		writeError(w, http.StatusConflict, "stop the devices before updating the Android SDK")
		return
	}
	tasks := []Task{}
	if in.Update || !probeEmulator(m.sdkRoot).Installed {
		tasks = append(tasks, m.enqueue(kindInstallEmulator, "Install emulator", kindInstallEmulator,
			m.packageTask((*sdk.Client).Emulator, "emulator")))
	}
	if in.Update || !probePlatformTools(m.sdkRoot).Installed {
		tasks = append(tasks, m.enqueue(kindInstallPlatformTools, "Install platform-tools", kindInstallPlatformTools,
			m.packageTask((*sdk.Client).PlatformTools, "platform-tools")))
	}
	writeJSON(w, http.StatusOK, map[string][]Task{"tasks": tasks})
}

// anyDeviceNotStopped reports whether any device is in a state other than
// stopped. An SDK update must wait for that, because it replaces the emulator
// and platform-tools that a running device uses.
func (m *Manager) anyDeviceNotStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.devices {
		if d.State != DeviceStopped {
			return true
		}
	}
	return false
}

// packageTask returns a task that installs the first package that list returns.
// The index is fetched inside the task, so the POST answers at once and an
// offline error appears on the task.
func (m *Manager) packageTask(list func(*sdk.Client, context.Context) ([]sdk.Package, error), what string) taskFunc {
	return func(ctx context.Context, progress func(string, int64, int64)) error {
		c := m.sdkClient()
		pkgs, err := list(c, ctx)
		if err != nil {
			return err
		}
		if len(pkgs) == 0 {
			return fmt.Errorf("the repository has no %s package", what)
		}
		return m.installPackage(ctx, c, pkgs[0], progress)
	}
}

// installPackage checks the disk and then installs one package into sdkRoot.
func (m *Manager) installPackage(ctx context.Context, c *sdk.Client, pkg sdk.Package, progress func(string, int64, int64)) error {
	archive, err := archiveFor(pkg)
	if err != nil {
		return err
	}
	if err := m.checkSpace(archive.Size); err != nil {
		return err
	}
	return sdk.Install(ctx, c, pkg, m.sdkRoot, progress)
}

// archiveFor returns the archive of pkg for this Mac.
func archiveFor(pkg sdk.Package) (sdk.Archive, error) {
	a, ok := sdk.PickArchive(pkg, hostOSName(), runtime.GOARCH)
	if !ok {
		return sdk.Archive{}, fmt.Errorf("%s has no archive for this Mac", pkg.Path)
	}
	return a, nil
}

// checkSpace returns an error wrapping errNoSpace when the disk that holds
// sdkRoot lacks room for an archive of archiveSize bytes.
func (m *Manager) checkSpace(archiveSize int64) error {
	need := archiveSize * spaceFactor
	ok, err := m.enoughSpace(m.sdkRoot, need)
	if err != nil {
		return fmt.Errorf("check free space: %w", err)
	}
	if !ok {
		return fmt.Errorf("%w: needs about %d MB free", errNoSpace, need>>20)
	}
	return nil
}
