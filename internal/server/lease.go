package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

// leaseEvery is how often the lease checker runs. It is a var so tests can
// shorten it.
var leaseEvery = 30 * time.Second

const (
	// leaseStopWait is how long an expired lease waits for its emulator to stop.
	leaseStopWait = 60 * time.Second
	// leasePoll is the pause between two looks at a stopping device.
	leasePoll = 250 * time.Millisecond
)

// errStopTimeout is the cause when a device does not stop within leaseStopWait.
var errStopTimeout = errors.New("the device did not stop in time")

// leaseOwner is the agent token name that holds the device, or "" when the
// device has no lease.
func (d Device) leaseOwner() string {
	if d.Lease == nil {
		return ""
	}
	return d.Lease.Owner
}

// leaseExpired reports whether the device has a lease that ends at or before
// now. A device without a lease never expires: the checker never touches it.
func (d Device) leaseExpired(now time.Time) bool {
	return d.Lease != nil && !now.Before(d.Lease.Expires)
}

// leaseLoop ticks until ctx ends or the server stops. It runs next to the
// status loop and is part of the same shutdown wait.
func (m *Manager) leaseLoop(ctx context.Context) {
	t := time.NewTicker(leaseEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.stopCh:
			return
		case <-t.C:
			m.leaseTick()
		}
	}
}

// leaseTick ends every expired lease. Each one is logged as an agent-expire
// entry. A failure stays in that entry, and the next tick tries again.
func (m *Manager) leaseTick() {
	m.mu.Lock()
	devs := append([]Device(nil), m.devices...)
	m.mu.Unlock()
	now := m.now()
	for _, d := range devs {
		if d.leaseExpired(now) {
			m.expireLease(d.ID)
		}
	}
}

// expireLease ends one expired lease. The decision is taken by markLeaseEnding,
// under the lock. Only a device it marks gets an agent-expire entry and a
// delete. A device that is gone, has no lease, or was extended meanwhile is left
// alone without an entry.
func (m *Manager) expireLease(id string) {
	d, marked, err := m.markLeaseEnding(id)
	if !marked {
		if err != nil {
			log.Printf("agent lease of device %s: %v", id, err)
		}
		return
	}
	act := m.beginActivity(actAgentExpire, d.Name, "agent")
	if err == nil {
		log.Printf("agent lease of %s (owner %s) has ended; deleting the device", d.Name, d.leaseOwner())
		err = m.stopAndDelete(id)
	}
	m.finishActivity(act, err, "", m.emu.AVDHome)
}

// markLeaseEnding sets Lease.Ending on a device whose lease has ended. The check
// and the mark are one commit under mu. It returns the device as marked and true,
// or false with nothing changed when the device is gone, has no lease, or its
// lease is no longer expired (an extend got there first). The lease is replaced
// by a new value, so a failed save restores the old one. Ending already set is
// kept, which lets a failed delete be retried on later ticks. A save error is
// returned with marked true, so the caller can record it.
func (m *Manager) markLeaseEnding(id string) (d Device, marked bool, err error) {
	err = m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return nil
		}
		dev := &(*devs)[i]
		if dev.Lease == nil || !dev.leaseExpired(m.now()) {
			return nil
		}
		if !dev.Lease.Ending {
			lease := *dev.Lease
			lease.Ending = true
			dev.Lease = &lease
		}
		d, marked = *dev, true
		return nil
	})
	return d, marked, err
}

// stopAndDelete stops the device if it runs, waits until it has stopped and
// deletes it. It is shared by lease expiry and the agent destroy route. A device
// that is already gone is not an error. When the device does not stop in time
// the error wraps errStopTimeout.
func (m *Manager) stopAndDelete(id string) error {
	d, ok := m.deviceCopy(id)
	if !ok {
		return nil
	}
	if d.State == DeviceStarting || d.State == DeviceRunning || (d.State == DeviceError && d.PID != 0) {
		if _, err := m.stopDevice(id); err != nil {
			return fmt.Errorf("stop: %w", err)
		}
	}
	if err := m.waitStopped(id); err != nil {
		return err
	}
	if _, ok := m.deviceCopy(id); !ok {
		return nil
	}
	if _, err := m.deleteDevice(id); err != nil {
		return fmt.Errorf("delete: %w", err)
	}
	return nil
}

// waitStopped polls until the device has no emulator process and is not
// starting, running or stopping: the state deleteDevice accepts. A device that
// is gone counts as stopped. It gives up after leaseStopWait, and at once when
// the server stops.
func (m *Manager) waitStopped(id string) error {
	deadline := time.Now().Add(leaseStopWait)
	for {
		d, ok := m.deviceCopy(id)
		if !ok {
			return nil
		}
		busy := d.State == DeviceStarting || d.State == DeviceRunning || d.State == DeviceStopping
		if d.PID == 0 && !busy {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("device %s did not stop within %s (state %s)", d.Name, leaseStopWait, d.State)
		}
		select {
		case <-m.stopCh:
			return errors.New("the server is stopping")
		case <-time.After(leasePoll):
		}
	}
}

// deviceCopy returns a copy of one device, or false if it is gone.
func (m *Manager) deviceCopy(id string) (Device, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	if i < 0 {
		return Device{}, false
	}
	return m.devices[i], true
}
