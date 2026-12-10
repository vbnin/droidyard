package server

import (
	"testing"
)

// setRunPID gives a device in the test manager an emulator process id, as a
// real start does. It runs before any goroutine touches the device.
func setRunPID(t *testing.T, m *Manager, id string, pid int) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	if i < 0 {
		t.Fatalf("no device %s", id)
	}
	m.devices[i].PID = pid
}

// TestEmulatorExitCancelsItsEnrollment: when the emulator process ends on its
// own, the enrollment that drives it is cancelled, the same as a stop.
func TestEmulatorExitCancelsItsEnrollment(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	defer fake.letGo()
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	const pid = 4242
	setRunPID(t, m, "d-play01", pid)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered // the run is waiting on the device

	m.onExit("d-play01", "", pid, nil)
	waitForTask(t, m, tk.ID, taskCancelled)
}

// TestEmulatorExitOfAnotherRunKeepsEnrollment: an exit of an old emulator
// process must not cancel the enrollment of a newer run on the same device.
func TestEmulatorExitOfAnotherRunKeepsEnrollment(t *testing.T) {
	fake := newEnrollDeviceFake(enrollSuccessLog, true)
	defer fake.letGo()
	m, dash := enrollDeviceManager(t, fake)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	const pid = 4242
	setRunPID(t, m, "d-play01", pid)

	tk := decodeTask(t, postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`))
	<-fake.entered // the run is waiting on the device

	m.onExit("d-play01", "", pid+1, nil) // an old process, not the current run

	m.mu.Lock()
	d := m.devices[indexOf(m.devices, "d-play01")]
	ti := m.taskIndexLocked(tk.ID)
	taskState := ""
	if ti >= 0 {
		taskState = m.tasks[ti].State
	}
	m.mu.Unlock()
	if d.PID != pid || d.State != DeviceRunning {
		t.Errorf("device after the old exit = state %s pid %d, want running pid %d", d.State, d.PID, pid)
	}
	if taskState != taskRunning {
		t.Errorf("task after the old exit = %q, want %q (not cancelled)", taskState, taskRunning)
	}

	fake.letGo()
	if end := waitTaskEnds(t, m, tk.ID); end.State == taskCancelled {
		t.Errorf("task ended %q (error %q); the old exit cancelled the enrollment", end.State, end.Error)
	}
}
