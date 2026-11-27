package server

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"strings"

	"droidyard/internal/adbctl"
	"droidyard/internal/emulator"
)

const (
	serialPrefix     = "DY"
	serialRandLen    = 10
	serialAlphabet   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	serialRandomWord = "random"
	// serialSkipFrom is the first byte value newSerial throws away. 252 is 36 * 7,
	// so every byte below it maps to a letter or digit with no bias.
	serialSkipFrom = 252
	// serialTries is how often a new serial is drawn to find one no device has.
	serialTries = 8
)

// serialRandom is where newSerial reads its random bytes. Tests replace it.
var serialRandom io.Reader = rand.Reader

// newSerial returns a serial such as DY7K2QZ9M4: "DY" and ten random capital
// letters or digits.
func newSerial() (string, error) {
	var b strings.Builder
	b.WriteString(serialPrefix)
	one := make([]byte, 1)
	for b.Len() < len(serialPrefix)+serialRandLen {
		if _, err := io.ReadFull(serialRandom, one); err != nil {
			return "", err
		}
		if one[0] >= serialSkipFrom {
			continue
		}
		b.WriteByte(serialAlphabet[int(one[0])%len(serialAlphabet)])
	}
	return b.String(), nil
}

// serialTaken reports whether a device other than exceptID has serial. Serials
// are compared without case, so two devices cannot differ only by case.
func serialTaken(devs []Device, serial, exceptID string) bool {
	for _, d := range devs {
		if d.ID != exceptID && d.Serial != "" && strings.EqualFold(d.Serial, serial) {
			return true
		}
	}
	return false
}

// freshSerial returns a serial that no device in devs has.
func freshSerial(devs []Device) (string, error) {
	for i := 0; i < serialTries; i++ {
		s, err := newSerial()
		if err != nil {
			return "", err
		}
		if !serialTaken(devs, s, "") {
			return s, nil
		}
	}
	return "", errors.New("could not make a serial that no other device uses")
}

// serialRequest is the body of POST /api/device/serial. An empty serial, or
// "random", gives the device a new one.
type serialRequest struct {
	ID     string `json:"id"`
	Serial string `json:"serial"`
}

// serialAnswer is the device after a serial change, with a note on when it
// applies. The device fields are flattened into the JSON, as in argsAnswer.
type serialAnswer struct {
	Device
	Message string `json:"message"`
}

// handleDeviceSerial serves POST /api/device/serial {"id","serial"}. The serial
// is checked with emulator.ValidSerial (400 with the reason). It is refused with
// 409 when another device has it. Any device state is accepted. The new serial
// applies at the next start.
func (m *Manager) handleDeviceSerial(w http.ResponseWriter, r *http.Request) {
	var in serialRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.Serial != "" && in.Serial != serialRandomWord {
		if err := emulator.ValidSerial(in.Serial); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	d, err := m.setSerial(in.ID, in.Serial)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, serialAnswer{Device: d, Message: "saved; applies at next start"})
}

// setSerial gives a device the serial, or a new random one when serial is "" or
// "random". It holds allocMu, so a start cannot read the old serial while this
// changes it.
func (m *Manager) setSerial(id, serial string) (Device, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	var out Device
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		s := serial
		if s == "" || s == serialRandomWord {
			fresh, err := freshSerial(*devs)
			if err != nil {
				return err
			}
			s = fresh
		}
		if serialTaken(*devs, s, id) {
			return httpError(http.StatusConflict, "serial %s is already used by another device", s)
		}
		(*devs)[i].Serial = s
		out = (*devs)[i]
		return nil
	})
	return out, err
}

// ensureSerial returns the serial of a device that has none. Such a device comes
// from a state file older than serials. The new serial is saved before the
// emulator starts, so the emulator never runs with a serial the state file lacks.
// The caller holds allocMu.
func (m *Manager) ensureSerial(id string) (string, error) {
	var serial string
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		if (*devs)[i].Serial == "" {
			s, err := freshSerial(*devs)
			if err != nil {
				return err
			}
			(*devs)[i].Serial = s
		}
		serial = (*devs)[i].Serial
		return nil
	})
	return serial, err
}

// reportedSerial reads ro.serialno from the running device. It is "" when adb
// cannot say.
func reportedSerial(ctx context.Context, c *adbctl.Client) string {
	out, err := c.R.Run(ctx, c.Serial, "shell", "getprop", "ro.serialno")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}
