package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// persisted is the on-disk shape of state.json.
type persisted struct {
	Config  Config     `json:"config"`
	Devices []Device   `json:"devices"`
	History []RunEvent `json:"history"`
	// Scheduler is absent in files from before the scheduler existed.
	Scheduler schedState `json:"scheduler"`
}

// load reads state.json into the Manager. A missing file is a first run and
// keeps the defaults. A field missing from the file keeps its default, and
// unknown fields are ignored, so files from older and newer builds both load.
// A file that is not valid JSON is an error: it is never overwritten.
func (m *Manager) load() error {
	m.cfg = defaultConfig()
	m.devices = []Device{}
	m.history = []RunEvent{}
	m.sched = schedState{Active: []SchedStart{}}

	data, err := os.ReadFile(m.statePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read state file: %w", err)
	}

	// Pre-filled values survive for any key the file does not contain.
	p := persisted{Config: defaultConfig()}
	if err := json.Unmarshal(data, &p); err != nil {
		return fmt.Errorf("%s is not valid state, so it was left untouched (move it aside to start fresh): %w", m.statePath, err)
	}
	m.cfg = normalizeConfig(p.Config)
	m.devices = normalizeDevices(p.Devices)
	if p.History != nil {
		m.history = p.History
	}
	m.sched = p.Scheduler
	if m.sched.Active == nil {
		m.sched.Active = []SchedStart{}
	}
	return nil
}

// normalizeDevices fills in defaults that a stored device may lack.
func normalizeDevices(in []Device) []Device {
	out := make([]Device, 0, len(in))
	for _, d := range in {
		if d.State == "" {
			d.State = DeviceStopped
		}
		out = append(out, d)
	}
	return out
}

// saveLocked writes state.json atomically. The caller must hold m.mu.
func (m *Manager) saveLocked() error {
	devices := m.devices
	if devices == nil {
		devices = []Device{}
	}
	m.pruneHistoryLocked()
	data, err := json.MarshalIndent(persisted{Config: m.cfg, Devices: devices, History: m.history, Scheduler: m.sched}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	return writeFileAtomic(m.statePath, append(data, '\n'))
}

// writeFileAtomic replaces path with data. The bytes go to a temp file in the
// same directory, which is synced and then renamed over path, so a crash
// leaves either the old file or the new one. The temp file is created with
// mode 0600, and so is the result.
func writeFileAtomic(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
