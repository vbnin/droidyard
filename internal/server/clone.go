package server

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"droidyard/internal/emulator"
)

// dirSize returns the total size of the regular files under dir.
func dirSize(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// cloneDevice is cloneDeviceSerial with a new random serial. The agent API uses
// it, so an agent's clone always has its own serial.
func (m *Manager) cloneDevice(srcID, name string) (Device, error) {
	return m.cloneDeviceSerial(srcID, name, true)
}

// cloneDeviceSerial copies the AVD of the stopped device srcID to a new device
// called name. The copy takes the source's image, profile, RAM, disk and extra
// emulator args. It does not take tags, notes, relay setting, wipe flag or
// enrolment image. With randomSerial the new device gets a new serial. Without
// it the copy keeps the source's serial, and a source with no serial gets a new
// one. A kept serial is shared with the source, so startDevice refuses to run
// the two together. FreshID makes the first boot of the copy give it a new
// Android ID. The source is not changed. Like createDevice, it holds allocMu for
// the whole change.
func (m *Manager) cloneDeviceSerial(srcID, name string, randomSerial bool) (Device, error) {
	return m.cloneDeviceAuto(srcID, name, randomSerial, "")
}

// cloneDeviceAuto is cloneDeviceSerial with the copy's auto-enroll profile id.
// The caller has checked it (checkAutoEnroll). The source's own AutoEnroll is
// not copied: it belongs to the source's first boot, which a stopped source may
// not have had.
func (m *Manager) cloneDeviceAuto(srcID, name string, randomSerial bool, autoEnroll string) (Device, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	// Reserved before the folder check, as in createDevice (devices.go). A name
	// the caller already reserved (batch.go, agentStartClone) is set again here.
	// The release below drops it on success too, when the device is already in
	// m.devices, and on failure the caller's own release is still correct.
	m.resMu.Lock()
	m.reservedNames[strings.ToLower(name)] = true
	m.resMu.Unlock()
	defer m.releaseNames(name)

	if msg := m.avdFolderRefusal(); msg != "" {
		return Device{}, httpError(http.StatusConflict, "%s", msg)
	}

	m.mu.Lock()
	i := indexOf(m.devices, srcID)
	if i < 0 {
		m.mu.Unlock()
		return Device{}, httpError(http.StatusNotFound, "no device with id %q", srcID)
	}
	src := m.devices[i]
	m.mu.Unlock()

	if src.State != DeviceStopped || src.PID != 0 {
		return Device{}, httpError(http.StatusConflict, "device %s is %s: stop it before cloning it", src.Name, src.State)
	}
	if err := checkDeviceName(name); err != nil {
		return Device{}, err
	}

	m.mu.Lock()
	dup := deviceNamed(m.devices, name)
	m.mu.Unlock()
	if dup {
		return Device{}, httpError(http.StatusBadRequest, "a device named %q already exists", name)
	}
	if avdOnDisk(m.emu, name) {
		return Device{}, httpError(http.StatusConflict, "an AVD named %q already exists on disk", name)
	}

	size, err := dirSize(filepath.Join(m.emu.AVDHome, src.Name+".avd"))
	if err != nil {
		return Device{}, fmt.Errorf("could not measure the AVD of %s: %w", src.Name, err)
	}
	free, err := m.freeBytes(m.root)
	if err != nil {
		return Device{}, fmt.Errorf("could not read free space: %w", err)
	}
	if free < size+(int64(diskReserveGB)<<30) {
		return Device{}, httpError(http.StatusBadRequest, "not enough free disk space to clone")
	}

	id, err := newDeviceID()
	if err != nil {
		return Device{}, fmt.Errorf("make device id: %w", err)
	}
	if err := emulator.CloneAVD(m.emu, src.Name, name); err != nil {
		return Device{}, fmt.Errorf("could not clone the AVD: %w", err)
	}
	d := Device{
		ID:         id,
		Name:       name,
		Image:      src.Image,
		Profile:    src.Profile,
		RAMMB:      src.RAMMB,
		DiskGB:     src.DiskGB,
		Args:       append([]string(nil), src.Args...),
		State:      DeviceStopped,
		CreatedAt:  time.Now().UTC(),
		FreshID:    true,
		AutoEnroll: autoEnroll,
	}
	err = m.commit(func(devs *[]Device) error {
		if indexOf(*devs, id) >= 0 {
			return errors.New("device id collision, try again")
		}
		if deviceNamed(*devs, name) {
			return httpError(http.StatusBadRequest, "a device named %q already exists", name)
		}
		// allocMu is held, so the source's serial cannot change before this commit.
		serial := src.Serial
		if randomSerial || serial == "" {
			fresh, err := freshSerial(*devs)
			if err != nil {
				return err
			}
			serial = fresh
		}
		d.Serial = serial
		*devs = append(*devs, d)
		return nil
	})
	if err != nil {
		// The AVD was copied by this call, so it is removed again.
		if rmErr := emulator.DeleteAVD(m.emu, name); rmErr != nil {
			log.Printf("remove AVD %s after failed save: %v", name, rmErr)
		}
		return Device{}, fmt.Errorf("save state: %w", err)
	}
	return d, nil
}
