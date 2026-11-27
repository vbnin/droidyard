package server

import (
	"context"
	"log"

	"droidyard/internal/emulator"
)

// Keyboard and handwriting for a device. Both steps are best effort: a failure
// is logged and the start goes on.

// enableKeyboardConfig sets hw.keyboard=yes in an AVD written before that
// default changed. It runs before the emulator starts, because the emulator
// reads config.ini at start. It logs one line when it changes the file.
func (m *Manager) enableKeyboardConfig(name string) {
	changed, err := emulator.EnableKeyboard(m.emu, name)
	if err != nil {
		log.Printf("device %s: set hw.keyboard=yes in config.ini: %v", name, err)
		return
	}
	if changed {
		log.Printf("device %s: changed hw.keyboard=no to hw.keyboard=yes in config.ini", name)
	}
}

// applyStylusHandwriting sets the secure setting stylus_handwriting_enabled to
// 0 after a boot. UNCONFIRMED: it is not measured whether this stops the
// handwriting prompt that the user sees on some devices. Failures are logged, not
// returned, and the boot is not affected.
func (m *Manager) applyStylusHandwriting(id string) {
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var d Device
	if i >= 0 {
		d = m.devices[i]
	}
	m.mu.Unlock()
	if i < 0 || d.State != DeviceRunning {
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		log.Printf("device %s: turn off stylus handwriting: %v", d.Name, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opShortTimeout)
	defer cancel()
	if err := c.PutSetting(ctx, "secure", "stylus_handwriting_enabled", "0"); err != nil {
		log.Printf("device %s: turn off stylus handwriting: %v", d.Name, err)
	}
}
