package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log"
)

// A clone copies its template's disk, and with it the template's Android ID
// (the secure setting android_id). Two devices with one Android ID are not
// told apart by servers, so a clone gets a new ID at its first boot. The clone
// is saved with FreshID set. applyFreshAndroidID runs at every boot (markRunning)
// and does nothing until FreshID is set. The first successful write clears the
// flag. A failed write keeps it, so the next boot retries.
// See docs/dev/notes/clone.md.

// androidIDBytes is the number of random bytes in an Android ID. Eight bytes
// are sixteen hex characters.
const androidIDBytes = 8

// androidIDRandom is where newAndroidID reads its random bytes. Tests replace it.
var androidIDRandom io.Reader = rand.Reader

// newAndroidID returns a new Android ID: 16 lowercase hex characters from
// crypto/rand.
func newAndroidID() (string, error) {
	b := make([]byte, androidIDBytes)
	if _, err := io.ReadFull(androidIDRandom, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// applyFreshAndroidID gives a clone its own Android ID. It returns at once
// unless the device is running and has FreshID set. Failures are logged, not
// returned: the boot has already happened, and FreshID stays set for the next one.
func (m *Manager) applyFreshAndroidID(id string) {
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var d Device
	if i >= 0 {
		d = m.devices[i]
	}
	m.mu.Unlock()
	if i < 0 || d.State != DeviceRunning || !d.FreshID {
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		log.Printf("device %s: fresh Android ID not set: %v", d.Name, err)
		return
	}
	newID, err := newAndroidID()
	if err != nil {
		log.Printf("device %s: fresh Android ID not set: %v", d.Name, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opShortTimeout)
	defer cancel()
	if err := c.PutSetting(ctx, "secure", "android_id", newID); err != nil {
		log.Printf("device %s: set fresh Android ID: %v (the next boot retries)", d.Name, err)
		return
	}
	m.updateLogged(id, func(x *Device) { x.FreshID = false })
}
