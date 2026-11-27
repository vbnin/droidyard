package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// editRequest is the body of POST /api/device/edit. Both fields are required
// in this version.
type editRequest struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	RAMMB int    `json:"ramMB"`
}

// handleDeviceEdit serves POST /api/device/edit {"id","name","ramMB"}. It
// changes the name and the memory of a stopped device. See editDevice.
func (m *Manager) handleDeviceEdit(w http.ResponseWriter, r *http.Request) {
	var in editRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	d, err := m.editDevice(in.ID, in.Name, in.RAMMB)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// editDevice changes a stopped device's name and memory. A new name renames the
// AVD folder and its .ini, which is where the emulator finds the AVD. The memory
// is written as hw.ramSize in the AVD config. Nothing is deleted, and the id,
// serial, snapshots and every other config key stay as they are. If any step
// fails, the steps already done are undone.
//
// allocMu is held for the whole change, as create and delete hold it, so a
// create, a launch or a delete cannot race the rename.
func (m *Manager) editDevice(id, name string, ramMB int) (Device, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	m.mu.Lock()
	i := indexOf(m.devices, id)
	if i < 0 {
		m.mu.Unlock()
		return Device{}, httpError(http.StatusNotFound, "no device with id %q", id)
	}
	old := m.devices[i]
	m.mu.Unlock()

	// A launch needs allocMu, so a device seen stopped here stays stopped.
	if old.State != DeviceStopped || old.PID != 0 {
		return Device{}, httpError(http.StatusConflict, "stop the device before changing its name or memory")
	}
	if err := checkDeviceName(name); err != nil {
		return Device{}, err
	}
	if err := m.checkRAM(ramMB); err != nil {
		return Device{}, err
	}
	m.mu.Lock()
	taken := nameTakenByOther(m.devices, id, name)
	m.mu.Unlock()
	if taken {
		return Device{}, httpError(http.StatusConflict, "a device named %q already exists", name)
	}

	home, err := filepath.Abs(m.emu.AVDHome)
	if err != nil {
		return Device{}, fmt.Errorf("AVD home: %w", err)
	}
	oldIni := filepath.Join(home, old.Name+".ini")
	oldDir := filepath.Join(home, old.Name+".avd")
	oldCfg := filepath.Join(oldDir, "config.ini")
	if !fileExists(oldIni) || !fileExists(oldCfg) {
		return Device{}, httpError(http.StatusConflict, "the AVD files of %q are missing on disk: nothing was changed", old.Name)
	}
	renamed := name != old.Name
	newIni := filepath.Join(home, name+".ini")
	newDir := filepath.Join(home, name+".avd")
	if renamed && !avdNameFree(home, old.Name, name) {
		return Device{}, httpError(http.StatusConflict, "an AVD named %q already exists on disk", name)
	}

	iniOld, err := os.ReadFile(oldIni)
	if err != nil {
		return Device{}, fmt.Errorf("read AVD ini: %w", err)
	}
	cfgOld, err := os.ReadFile(oldCfg)
	if err != nil {
		return Device{}, fmt.Errorf("read AVD config: %w", err)
	}
	iniNew := string(iniOld)
	if renamed {
		// The .ini holds the absolute path of the AVD folder, so it must follow the rename.
		iniNew = setINIValue(iniNew, "path", filepath.Join(home, name+".avd"))
	}
	cfgNew := setINIValue(string(cfgOld), "hw.ramSize", strconv.Itoa(ramMB))

	// undo holds the steps done so far, in order. They are run in reverse on failure.
	var undo []func()
	fail := func(err error) (Device, error) {
		for k := len(undo) - 1; k >= 0; k-- {
			undo[k]()
		}
		return Device{}, err
	}

	iniPath, cfgPath := oldIni, oldCfg
	if renamed {
		if err := os.Rename(oldDir, newDir); err != nil {
			return fail(fmt.Errorf("rename AVD folder: %w", err))
		}
		undo = append(undo, func() { logUndo(os.Rename(newDir, oldDir), "rename AVD folder back") })
		if err := os.Rename(oldIni, newIni); err != nil {
			return fail(fmt.Errorf("rename AVD ini: %w", err))
		}
		undo = append(undo, func() { logUndo(os.Rename(newIni, oldIni), "rename AVD ini back") })
		iniPath = newIni
		cfgPath = filepath.Join(newDir, "config.ini")
	}
	if iniNew != string(iniOld) {
		undo = append(undo, func() { logUndo(os.WriteFile(iniPath, iniOld, 0o644), "restore AVD ini") })
		if err := os.WriteFile(iniPath, []byte(iniNew), 0o644); err != nil {
			return fail(fmt.Errorf("write AVD ini: %w", err))
		}
	}
	if cfgNew != string(cfgOld) {
		undo = append(undo, func() { logUndo(os.WriteFile(cfgPath, cfgOld, 0o644), "restore AVD config") })
		if err := os.WriteFile(cfgPath, []byte(cfgNew), 0o644); err != nil {
			return fail(fmt.Errorf("write AVD config: %w", err))
		}
	}

	var out Device
	err = m.commit(func(devs *[]Device) error {
		j := indexOf(*devs, id)
		if j < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		if nameTakenByOther(*devs, id, name) {
			return httpError(http.StatusConflict, "a device named %q already exists", name)
		}
		(*devs)[j].Name = name
		(*devs)[j].RAMMB = ramMB
		out = (*devs)[j]
		return nil
	})
	if err != nil {
		var ae *apiError
		if !errors.As(err, &ae) {
			err = fmt.Errorf("save state: %w", err)
		}
		return fail(err)
	}
	return out, nil
}

// nameTakenByOther reports whether another device than id has this name,
// ignoring case, as createDevice does.
func nameTakenByOther(devs []Device, id, name string) bool {
	for _, d := range devs {
		if d.ID != id && strings.EqualFold(d.Name, name) {
			return true
		}
	}
	return false
}

// avdNameFree reports whether the AVD files for newName can be created over the
// files of oldName. A file that is the same file as the old one counts as free:
// that is a case-only rename on a case-insensitive disk. Any other existing file
// is taken, so a rename never overwrites another AVD.
func avdNameFree(home, oldName, newName string) bool {
	for _, suffix := range []string{".ini", ".avd"} {
		newPath := filepath.Join(home, newName+suffix)
		if !fileExists(newPath) {
			continue
		}
		newInfo, err := os.Stat(newPath)
		if err != nil {
			return false
		}
		oldInfo, err := os.Stat(filepath.Join(home, oldName+suffix))
		if err != nil || !os.SameFile(newInfo, oldInfo) {
			return false
		}
	}
	return true
}

// setINIValue sets key to value in a key=value file. Only the lines with that
// key change, and every other line is kept as it was. A missing key is added
// at the end.
func setINIValue(content, key, value string) string {
	lines := strings.SplitAfter(content, "\n")
	found := false
	for i, line := range lines {
		k, _, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		if ok && k == key {
			lines[i] = key + "=" + value + "\n"
			found = true
		}
	}
	out := strings.Join(lines, "")
	if !found {
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += key + "=" + value + "\n"
	}
	return out
}

// logUndo logs a failed undo step. An undo that fails leaves the AVD in a state
// that needs a person to look at it, so the log says what failed.
func logUndo(err error, what string) {
	if err != nil {
		log.Printf("device edit: could not %s: %v", what, err)
	}
}
