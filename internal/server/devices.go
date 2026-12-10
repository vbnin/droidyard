package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"droidyard/internal/emulator"
)

const (
	// Emulator console ports are even, 5554 to 5682. adb uses port+1.
	consolePortMin = 5554
	consolePortMax = 5682

	minRAMMB      = 512
	ramCapMB      = 8192 // the most RAM a device gets, whatever the host has
	minDiskGB     = 2
	diskCapGB     = 64
	diskReserveGB = 10 // free space DroidYard always leaves on the disk
	maxCores      = 4

	defaultBootTimeout = 180 * time.Second
	defaultAdoptPoll   = 3 * time.Second

	logDirName   = "logs"
	logTailLines = 5
	logTailBytes = 300
	logReadBytes = 8 << 10 // how much of the end of a log is read for a message
)

var deviceNameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// runHandle is the boot wait of one started emulator. pid tells a stale
// handle from the current one.
type runHandle struct {
	pid    int
	cancel context.CancelFunc
}

// apiError is an error that carries the HTTP status to answer with.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func httpError(status int, format string, args ...any) error {
	return &apiError{status: status, msg: fmt.Sprintf(format, args...)}
}

// writeErr answers with the status of an apiError, or 500 for any other error.
func writeErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeError(w, ae.status, ae.msg)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// createRequest is the body of POST /api/device/create.
type createRequest struct {
	Name    string `json:"name"`
	Image   string `json:"image"`
	Profile string `json:"profile"`
	RAMMB   int    `json:"ramMB"`
	DiskGB  int    `json:"diskGB"`
	// AutoEnroll is an enrollment profile id or Server Name to run at the first
	// boot. Empty means none (autoenroll.go).
	AutoEnroll string `json:"autoEnroll"`
}

// handleDeviceCreate serves POST /api/device/create. The new device is stopped.
func (m *Manager) handleDeviceCreate(w http.ResponseWriter, r *http.Request) {
	var in createRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	act := m.beginActivity(actDeviceCreate, in.Name, "")
	d, err := m.createDevice(in)
	m.finishActivity(act, err, "")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// checkDeviceName answers 400 unless name is a valid device name. Create and
// edit both use it.
func checkDeviceName(name string) error {
	if !deviceNameRE.MatchString(name) {
		return httpError(http.StatusBadRequest, "name must be 1 to 40 ASCII letters, digits, dash or underscore")
	}
	return nil
}

// checkRAM answers 400 unless ramMB is within the limits for this Mac. Create
// and edit both use it.
func (m *Manager) checkRAM(ramMB int) error {
	ramMax := ramLimitMB(m.hostMem())
	if ramMax < minRAMMB {
		return httpError(http.StatusBadRequest, "this Mac has too little RAM for a device")
	}
	if ramMB < minRAMMB || ramMB > ramMax {
		return httpError(http.StatusBadRequest, "ramMB must be between %d and %d", minRAMMB, ramMax)
	}
	return nil
}

// avdFolderPendingMsg is the answer while the saved virtual devices folder
// differs from the one in use. Create, clone and agent create all send it.
const avdFolderPendingMsg = "Restart the server to use the new virtual devices folder, then create the device."

// avdIgnoredReasonLocked returns why the saved virtual devices folder was not
// used at startup, while the saved value is still that folder. Otherwise it
// returns "". The caller holds mu.
func (m *Manager) avdIgnoredReasonLocked() string {
	if m.avdIgnoredErr == "" || m.cfg.AVDPath != m.avdIgnoredPath {
		return ""
	}
	return m.avdIgnoredErr
}

// avdFolderRefusal returns the answer for a create, clone or agent create while
// the virtual devices folder is not the one a new device can use, or "" when
// the create may go ahead. A saved folder that could not be used at startup is
// refused with its reason. A usable saved folder that differs from the folder in
// use applies only after a restart. An empty saved folder means Root/avd. Every
// path that writes a new AVD checks this first.
func (m *Manager) avdFolderRefusal() string {
	m.mu.Lock()
	saved := m.cfg.AVDPath
	reason := m.avdIgnoredReasonLocked()
	m.mu.Unlock()
	if reason != "" {
		return fmt.Sprintf("The virtual devices folder %s cannot be used (%s). Change it in Configuration, Android SDK Settings.", saved, reason)
	}
	want := saved
	if want == "" {
		want = filepath.Join(m.root, "avd")
	}
	if filepath.Clean(want) != filepath.Clean(m.emu.AVDHome) {
		return avdFolderPendingMsg
	}
	return ""
}

// createDevice checks the request, writes the AVD and adds the device.
func (m *Manager) createDevice(in createRequest) (Device, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	// The name is reserved before the folder check, not after it. A config save
	// checks the reservations under mu, and the folder check reads the saved
	// folder under mu too. So a save either lands before that read (and this
	// create is refused) or sees the reservation (and is refused). The
	// reservation is dropped when the device is in m.devices, or when the
	// create fails. Batches reserve the same way (planBatchNames).
	m.resMu.Lock()
	m.reservedNames[strings.ToLower(in.Name)] = true
	m.resMu.Unlock()
	defer m.releaseNames(in.Name)

	if msg := m.avdFolderRefusal(); msg != "" {
		return Device{}, httpError(http.StatusConflict, "%s", msg)
	}

	if err := checkDeviceName(in.Name); err != nil {
		return Device{}, err
	}
	if !installedImage(m.sdkRoot, in.Image) {
		return Device{}, httpError(http.StatusBadRequest, "image %q is not installed: install it first", in.Image)
	}
	if _, ok := emulator.ProfileByID(in.Profile); !ok {
		return Device{}, httpError(http.StatusBadRequest, "unknown device profile %q", in.Profile)
	}
	autoEnroll, err := m.checkAutoEnroll(in.AutoEnroll, in.Image)
	if err != nil {
		return Device{}, err
	}
	if err := m.checkRAM(in.RAMMB); err != nil {
		return Device{}, err
	}
	free, err := m.freeBytes(m.root)
	if err != nil {
		return Device{}, fmt.Errorf("could not read free space: %w", err)
	}
	diskMax := diskLimitGB(free)
	if diskMax < minDiskGB {
		return Device{}, httpError(http.StatusBadRequest, "not enough free disk space for a device: %d GB is kept free", diskReserveGB)
	}
	if in.DiskGB < minDiskGB || in.DiskGB > diskMax {
		return Device{}, httpError(http.StatusBadRequest, "diskGB must be between %d and %d", minDiskGB, diskMax)
	}

	m.mu.Lock()
	dup := deviceNamed(m.devices, in.Name)
	m.mu.Unlock()
	if dup {
		return Device{}, httpError(http.StatusBadRequest, "a device named %q already exists", in.Name)
	}
	if avdOnDisk(m.emu, in.Name) {
		return Device{}, httpError(http.StatusConflict, "an AVD named %q already exists on disk", in.Name)
	}

	id, err := newDeviceID()
	if err != nil {
		return Device{}, fmt.Errorf("make device id: %w", err)
	}
	spec := emulator.AVDSpec{
		Name:    in.Name,
		Image:   in.Image,
		Profile: in.Profile,
		RAMMB:   in.RAMMB,
		DiskGB:  in.DiskGB,
		Cores:   coresFor(runtime.NumCPU()),
	}
	if err := emulator.WriteAVD(m.emu, spec); err != nil {
		return Device{}, httpError(http.StatusBadRequest, "could not create the AVD: %v", err)
	}
	d := Device{
		ID:         id,
		Name:       in.Name,
		Image:      in.Image,
		Profile:    in.Profile,
		RAMMB:      in.RAMMB,
		DiskGB:     in.DiskGB,
		State:      DeviceStopped,
		CreatedAt:  time.Now().UTC(),
		AutoEnroll: autoEnroll,
	}
	err = m.commit(func(devs *[]Device) error {
		if indexOf(*devs, id) >= 0 {
			return errors.New("device id collision, try again")
		}
		if deviceNamed(*devs, in.Name) {
			return httpError(http.StatusBadRequest, "a device named %q already exists", in.Name)
		}
		serial, err := freshSerial(*devs)
		if err != nil {
			return err
		}
		d.Serial = serial
		*devs = append(*devs, d)
		return nil
	})
	if err != nil {
		// The AVD was written by this call, so it is removed again.
		if rmErr := emulator.DeleteAVD(m.emu, in.Name); rmErr != nil {
			log.Printf("remove AVD %s after failed save: %v", in.Name, rmErr)
		}
		return Device{}, fmt.Errorf("save state: %w", err)
	}
	return d, nil
}

// runRequest is the body of POST /api/device/run and POST /api/device/restart.
// Window is a pointer so that an absent field can be told from false. Each
// handler says what an absent field means (see windowOr).
type runRequest struct {
	ID     string `json:"id"`
	Window *bool  `json:"window"`
}

// windowOr returns the requested window mode, or def when the field was absent.
func (r runRequest) windowOr(def bool) bool {
	if r.Window == nil {
		return def
	}
	return *r.Window
}

// readRunRequest reads a runRequest. It writes the 400 answer itself and
// reports false when the id is missing.
func readRunRequest(w http.ResponseWriter, r *http.Request) (runRequest, bool) {
	var in runRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return runRequest{}, false
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return runRequest{}, false
	}
	return in, true
}

// handleDeviceRun serves POST /api/device/run {"id","window"}. It answers at
// once, with the device in state starting. An absent window starts a window;
// an explicit false starts headless.
func (m *Manager) handleDeviceRun(w http.ResponseWriter, r *http.Request) {
	in, ok := readRunRequest(w, r)
	if !ok {
		return
	}
	d, err := m.startDevice(in.ID, in.windowOr(true))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// handleDeviceRestart serves POST /api/device/restart {"id","window"}. A running
// or starting device is stopped, then started again in the requested mode; the
// answer is the device in state stopping. A stopped or failed device is simply
// run. An absent window restarts headless, as it always has. It answers 409
// while the device is stopping and 404 for an unknown id.
func (m *Manager) handleDeviceRestart(w http.ResponseWriter, r *http.Request) {
	in, ok := readRunRequest(w, r)
	if !ok {
		return
	}
	d, err := m.restartDevice(in.ID, in.windowOr(false))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// restartDevice starts the restart of one device. The stop runs in a goroutine
// (finishRestart), so the answer does not wait for the emulator to exit.
func (m *Manager) restartDevice(id string, window bool) (Device, error) {
	m.mu.Lock()
	i := indexOf(m.devices, id)
	if i < 0 {
		m.mu.Unlock()
		return Device{}, httpError(http.StatusNotFound, "no device with id %q", id)
	}
	state := m.devices[i].State
	m.mu.Unlock()

	switch state {
	case DeviceStopped, DeviceError:
		return m.startDevice(id, window)
	case DeviceStopping:
		return Device{}, httpError(http.StatusConflict, "device %s is stopping: restart it once it has stopped", m.nameOf(id))
	}

	var out Device
	var port, pid int
	noProcess := false
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		d := &(*devs)[i]
		if d.State != DeviceStarting && d.State != DeviceRunning {
			return httpError(http.StatusConflict, "device %s is %s: only a starting or running device can be restarted", d.Name, d.State)
		}
		d.Error = ""
		if d.PID == 0 {
			// No process to stop, so the device is simply run again.
			d.State = DeviceStopped
			clearRun(d)
			noProcess = true
		} else {
			d.State = DeviceStopping
			port, pid = d.Port, d.PID
		}
		out = *d
		return nil
	})
	if err != nil {
		return Device{}, err
	}
	m.markStatusStale(id)
	if noProcess {
		return m.startDevice(id, window)
	}
	m.cancelBoot(id)
	go m.finishRestart(id, port, pid, window)
	return out, nil
}

// finishRestart stops the old emulator and starts it again in the requested
// mode. If the stop fails, the device is left in state error with its pid, as
// finishStop does. If the start fails, the device is left in state error.
func (m *Manager) finishRestart(id string, port, pid int, window bool) {
	if err := emulator.Stop(context.Background(), m.emu, port, pid); err != nil {
		log.Printf("device %s: restart: %v", id, err)
		msg := "could not stop the emulator for restart: " + err.Error()
		m.updateLogged(id, func(d *Device) {
			if d.PID == pid {
				d.State = DeviceError
				d.Error = msg
			}
		})
		return
	}
	if _, err := m.launch(id, window, pid, TriggerManual); err != nil {
		log.Printf("device %s: restart: %v", id, err)
		msg := "restart failed: " + err.Error()
		m.updateLogged(id, func(d *Device) {
			if d.State == DeviceStopping || d.State == DeviceStopped {
				d.State = DeviceError
				d.Error = msg
				clearRun(d)
			}
		})
	}
}

// nameOf returns the name of a device for an error message, or its id.
func (m *Manager) nameOf(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := indexOf(m.devices, id); i >= 0 {
		return m.devices[i].Name
	}
	return id
}

// startDevice starts the emulator for a stopped or failed device, in a window
// when window is true. The lowest free port pair is chosen, and the emulator is
// recorded as starting before this returns. Boot and exit are watched in
// goroutines. The duplicate-serial rule is enforced by launch.
func (m *Manager) startDevice(id string, window bool) (Device, error) {
	return m.launch(id, window, 0, TriggerManual)
}

// launch starts an emulator. restartOf is 0 for a plain run, which needs a
// stopped or failed device with no process. For a restart it is the pid that
// finishRestart just stopped: the device must still be stopping, or already
// stopped by its exit watcher, and must hold no other process. trigger is
// recorded in the run history.
//
// Every start goes through here, so the duplicate-serial check lives here too:
// it answers 409 when another device that is starting or running has the same
// serial (compared without case). The check and the state write happen under
// allocMu, so two starts of the same serial cannot both get past it.
func (m *Manager) launch(id string, window bool, restartOf int, trigger string) (Device, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	m.mu.Lock()
	i := indexOf(m.devices, id)
	if i < 0 {
		m.mu.Unlock()
		return Device{}, httpError(http.StatusNotFound, "no device with id %q", id)
	}
	d := m.devices[i]
	active := 0
	taken := make(map[int]bool)
	clashName, clashSerial := "", ""
	for _, o := range m.devices {
		if o.State == DeviceStarting || o.State == DeviceRunning {
			active++
			if clashName == "" && o.ID != id && d.Serial != "" && strings.EqualFold(o.Serial, d.Serial) {
				clashName, clashSerial = o.Name, o.Serial
			}
		}
		if o.ID != id && o.Port != 0 {
			taken[o.Port] = true
		}
	}
	limit := m.cfg.MaxRunning
	m.mu.Unlock()

	if clashName != "" {
		return Device{}, httpError(http.StatusConflict,
			"serial %s is already used by device %s, which is running or starting", clashSerial, clashName)
	}

	if restartOf == 0 {
		if d.State != DeviceStopped && d.State != DeviceError {
			return Device{}, httpError(http.StatusConflict, "device %s is %s: only a stopped or failed device can be run", d.Name, d.State)
		}
		if d.PID != 0 {
			return Device{}, httpError(http.StatusConflict, "device %s still has emulator process %d: stop it first", d.Name, d.PID)
		}
	} else {
		if (d.State != DeviceStopping && d.State != DeviceStopped) || (d.PID != 0 && d.PID != restartOf) {
			return Device{}, httpError(http.StatusConflict, "device %s changed while it was restarting (now %s)", d.Name, d.State)
		}
	}
	if active >= limit {
		return Device{}, httpError(http.StatusConflict, "limit of %d running devices reached (change it in config)", limit)
	}

	// The run is logged from here on. fail ends its entry with the error.
	act := m.beginActivity(runActivityKind(d, restartOf), d.Name, trigger)
	fail := func(err error) (Device, error) {
		m.finishActivity(act, err, "")
		return Device{}, err
	}
	logPath, err := m.prepareLog(d.Name)
	if err != nil {
		return fail(err)
	}
	if err := emulator.EnsureKeys(m.emu); err != nil {
		return fail(fmt.Errorf("prepare adb keys: %w", err))
	}
	m.enableKeyboardConfig(d.Name)
	port, err := freePort(taken)
	if err != nil {
		return fail(httpError(http.StatusServiceUnavailable, "%v", err))
	}
	serial := d.Serial
	if serial == "" {
		// A device from an older state file: it gets its serial here, saved
		// before the emulator starts.
		if serial, err = m.ensureSerial(id); err != nil {
			return fail(err)
		}
	}
	proc, err := emulator.Start(context.Background(), m.emu, emulator.StartOptions{
		Name:      d.Name,
		Port:      port,
		Window:    window,
		LogPath:   logPath,
		WipeData:  d.WipeNext,
		ExtraArgs: d.Args,
		Serial:    serial,
		// The enrollment image, if the device has one. It applies at this start.
		Poster: m.enrollQRFile(id),
	})
	if err != nil {
		return fail(fmt.Errorf("start emulator: %w", err))
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.setRun(id, proc.PID, cancel)
	var started Device
	err = m.commitWith(func(devs *[]Device) error {
		j := indexOf(*devs, id)
		if j < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		x := &(*devs)[j]
		x.State = DeviceStarting
		x.Port = port
		x.PID = proc.PID
		x.Window = window
		x.Error = ""
		// The wipe is spent once the emulator has launched. If the save fails,
		// the change is rolled back and the wipe is still pending.
		x.WipeNext = false
		started = *x
		return nil
	}, func() { m.openRunLocked(started.Name, trigger) })
	if err != nil {
		m.endRun(id, proc.PID)
		if serr := emulator.Stop(context.Background(), m.emu, port, proc.PID); serr != nil {
			log.Printf("device %s: stop after failed save: %v", id, serr)
		}
		return fail(fmt.Errorf("save state: %w", err))
	}
	// The boot watcher and the exit watcher end this run by process id.
	m.activity.link(id, proc.PID, act)
	m.supervise(ctx, id, logPath, port, proc.PID, spawnedWaiter(proc.Done))
	return started, nil
}

// handleDeviceStop serves POST /api/device/stop {"id"}. It answers at once, with
// the device in state stopping. The stop itself finishes in a goroutine.
func (m *Manager) handleDeviceStop(w http.ResponseWriter, r *http.Request) {
	id, ok := readDeviceID(w, r)
	if !ok {
		return
	}
	d, err := m.stopDevice(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// errRunChanged is returned by stopDeviceIfPID when the device no longer runs
// the emulator process the caller meant.
var errRunChanged = errors.New("the device runs another emulator process")

func (m *Manager) stopDevice(id string) (Device, error) {
	return m.stopDeviceIfPID(id, 0)
}

// stopDeviceIfPID is stopDevice for a caller that owns one emulator run: when
// pid is not 0 and the device's pid differs (it was stopped and started again),
// nothing is stopped and the error is errRunChanged.
func (m *Manager) stopDeviceIfPID(id string, wantPID int) (Device, error) {
	var out Device
	var port, pid int
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		d := &(*devs)[i]
		if wantPID != 0 && d.PID != wantPID {
			return errRunChanged
		}
		// A device in error that still has an emulator process (a failed
		// restart check or stop) can be stopped, which clears the process.
		stuck := d.State == DeviceError && d.PID != 0
		if d.State != DeviceStarting && d.State != DeviceRunning && !stuck {
			return httpError(http.StatusConflict, "device %s is %s: only a starting or running device can be stopped", d.Name, d.State)
		}
		if d.PID == 0 {
			// No process to stop. This can only come from a record with no pid.
			d.State = DeviceStopped
			clearRun(d)
		} else {
			d.State = DeviceStopping
			port, pid = d.Port, d.PID
		}
		d.Error = ""
		out = *d
		return nil
	})
	if err != nil {
		return Device{}, err
	}
	m.markStatusStale(id)
	m.cancelBoot(id)
	m.cancelEnrollTask(id)
	act := m.beginActivity(actDeviceStop, out.Name, "")
	if pid != 0 {
		go m.finishStop(id, port, pid, act)
	} else {
		m.finishActivity(act, nil, "")
	}
	return out, nil
}

// finishStop shuts the emulator down and records the result. If the stop fails,
// the device stays in state error with its pid, so nothing starts on top of it.
// act is the device-stop entry, which ends here.
func (m *Manager) finishStop(id string, port, pid int, act string) {
	if err := emulator.Stop(context.Background(), m.emu, port, pid); err != nil {
		log.Printf("device %s: %v", id, err)
		msg := "could not stop the emulator: " + err.Error()
		m.updateLogged(id, func(d *Device) {
			if d.PID == pid {
				d.State = DeviceError
				d.Error = msg
			}
		})
		m.markStatusStale(id)
		m.finishActivity(act, err, "")
		return
	}
	m.updateLogged(id, func(d *Device) {
		if d.PID == pid {
			d.State = DeviceStopped
			d.Error = ""
			clearRun(d)
		}
	})
	m.markStatusStale(id)
	m.finishActivity(act, nil, "")
}

// handleDeviceDelete serves POST /api/device/delete {"id"}. It removes the AVD
// files, the log and the device record, and answers with the removed device.
func (m *Manager) handleDeviceDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := readDeviceID(w, r)
	if !ok {
		return
	}
	act := m.beginActivity(actDeviceDelete, m.nameOf(id), "")
	d, err := m.deleteDevice(id)
	m.finishActivity(act, err, "")
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (m *Manager) deleteDevice(id string) (Device, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	m.mu.Lock()
	i := indexOf(m.devices, id)
	if i < 0 {
		m.mu.Unlock()
		return Device{}, httpError(http.StatusNotFound, "no device with id %q", id)
	}
	d := m.devices[i]
	m.mu.Unlock()

	switch {
	case d.State == DeviceStarting || d.State == DeviceRunning || d.State == DeviceStopping:
		return Device{}, httpError(http.StatusConflict, "device %s is %s: stop it before deleting it", d.Name, d.State)
	case d.PID != 0:
		return Device{}, httpError(http.StatusConflict, "device %s still has emulator process %d: stop it before deleting it", d.Name, d.PID)
	}
	m.cancelEnrollTask(id)
	if avdOnDisk(m.emu, d.Name) {
		if err := emulator.DeleteAVD(m.emu, d.Name); err != nil {
			return Device{}, fmt.Errorf("delete AVD files: %w", err)
		}
	}
	err := m.commit(func(devs *[]Device) error {
		if j := indexOf(*devs, id); j >= 0 {
			*devs = append((*devs)[:j], (*devs)[j+1:]...)
		}
		return nil
	})
	if err != nil {
		return Device{}, fmt.Errorf("save state: %w", err)
	}
	if d.IPv4Relay {
		// The relay is stopped when no device uses it any more.
		m.relayMu.Lock()
		m.releaseRelayLocked()
		m.relayMu.Unlock()
	}
	if err := m.removeEnrollQR(id); err != nil {
		log.Printf("remove enrollment image of %s: %v", d.Name, err)
	}
	if err := os.Remove(m.logPath(d.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("remove log of %s: %v", d.Name, err)
	}
	return d, nil
}

// argsRequest is the body of POST /api/device/args. Args must be present: an
// empty list clears the stored args.
type argsRequest struct {
	ID   string    `json:"id"`
	Args *[]string `json:"args"`
}

// argsAnswer is the device after an args change, with a note on when it applies.
// The device fields are flattened into the JSON, as in the other device routes.
type argsAnswer struct {
	Device
	Message string `json:"message"`
}

// handleDeviceArgs serves POST /api/device/args {"id","args"}. The args are
// checked with emulator.ValidateArgs (400 with the reason) and saved. They apply
// at the next start, so a running emulator keeps the args it started with. Any
// device state is accepted.
func (m *Manager) handleDeviceArgs(w http.ResponseWriter, r *http.Request) {
	var in argsRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.Args == nil {
		writeError(w, http.StatusBadRequest, "args is required: send an empty list to clear them")
		return
	}
	if err := emulator.ValidateArgs(*in.Args); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	d, err := m.setArgs(in.ID, *in.Args)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, argsAnswer{Device: d, Message: "saved; applies at next start"})
}

// setArgs stores the args of one device. An empty list is stored as nil, so the
// device has no args field in the state file.
func (m *Manager) setArgs(id string, args []string) (Device, error) {
	var stored []string
	if len(args) > 0 {
		stored = append([]string(nil), args...)
	}
	return m.update(id, func(d *Device) { d.Args = stored })
}

// wipeRequest is the body of POST /api/device/wipe. Confirm must be true,
// because a wipe erases the device's user data. Window is a pointer, as in
// runRequest: an absent window starts a window, an explicit false headless.
type wipeRequest struct {
	ID      string `json:"id"`
	Confirm bool   `json:"confirm"`
	Window  *bool  `json:"window"`
}

// handleDeviceWipe serves POST /api/device/wipe {"id","confirm":true,"window"}.
// It answers 400 unless confirm is true. See wipeDevice for what it starts.
func (m *Manager) handleDeviceWipe(w http.ResponseWriter, r *http.Request) {
	var in wipeRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if !in.Confirm {
		writeError(w, http.StatusBadRequest, "confirm must be true: a wipe erases all data on the device")
		return
	}
	window := runRequest{Window: in.Window}.windowOr(true)
	d, err := m.wipeDevice(in.ID, window)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// forgetEnrollmentOnWipe ends the enrollment record of a device that is wiped:
// its cached status and overlay, then the profile name. The order matters. An
// enrollment that finishes meanwhile checks its overlay before it writes the name
// (setEnrollProfile), so the overlay must be gone before the name is cleared.
// It also sets WipeNext, which wipeDevice needs.
func (m *Manager) forgetEnrollmentOnWipe(id string) (Device, error) {
	m.clearStatus(id)
	return m.update(id, func(d *Device) {
		d.WipeNext = true
		d.EnrollProfile = ""
	})
}

// wipeDevice sets WipeNext, so the next start erases the device's data, then
// starts the device in the window mode asked for. A running or starting device
// is restarted, as restartDevice does, in that mode too: the window mode of the
// previous run is not kept. WipeNext stays set when that start fails.
func (m *Manager) wipeDevice(id string, window bool) (Device, error) {
	marked, err := m.forgetEnrollmentOnWipe(id)
	if err != nil {
		return Device{}, err
	}
	switch marked.State {
	case DeviceRunning, DeviceStarting:
		return m.restartDevice(id, window)
	}
	return m.startDevice(id, window)
}

// supervise watches one emulator. The exit watcher records how the process
// ended. The boot watcher marks the device running once adb reports boot
// complete, or fails it after the boot timeout. ctx ends the boot watcher.
func (m *Manager) supervise(ctx context.Context, id, logPath string, port, pid int, waitExit func() error) {
	go func() {
		m.onExit(id, logPath, pid, waitExit())
	}()
	go func() {
		err := emulator.WaitBoot(ctx, m.emu, port, m.bootTimeout, nil)
		if ctx.Err() != nil {
			return // stopped, or the process exited first
		}
		if err != nil {
			m.bootFailed(id, logPath, port, pid, err)
			return
		}
		m.markRunning(id, pid)
	}()
}

// markRunning sets state running once the emulator has booted.
func (m *Manager) markRunning(id string, pid int) {
	m.updateLogged(id, func(d *Device) {
		if d.PID == pid && d.State == DeviceStarting {
			d.State = DeviceRunning
			d.Error = ""
		}
	})
	// The relay proxy is set again here, before the run is closed, so the run's
	// entry covers it. Every start (run, restart, wipe, adoption) passes here.
	m.applyRelayProxy(id)
	m.applyFreshAndroidID(id)
	m.applyStylusHandwriting(id)
	m.applyAutoEnroll(id)
	m.finishRun(id, pid, activitySuccess, "")
}

// bootFailed records a boot timeout, then stops the emulator that did not boot.
func (m *Manager) bootFailed(id, logPath string, port, pid int, bootErr error) {
	log.Printf("device %s: %v", id, bootErr)
	msg := withLog(fmt.Sprintf("did not finish booting within %s", m.bootTimeout), logTail(logPath))
	m.updateLogged(id, func(d *Device) {
		if d.PID == pid && d.State == DeviceStarting {
			d.State = DeviceError
			d.Error = msg
		}
	})
	m.finishRun(id, pid, activityError, msg)
	if err := emulator.Stop(context.Background(), m.emu, port, pid); err != nil {
		log.Printf("device %s: stop after failed boot: %v", id, err)
		return // the exit watcher clears the pid when the process ends
	}
	m.updateLogged(id, func(d *Device) {
		if d.PID == pid {
			clearRun(d)
		}
	})
}

// onExit records that an emulator process ended on its own (or was stopped).
// A device that was still starting is failed, with the end of its log.
func (m *Manager) onExit(id, logPath string, pid int, exitErr error) {
	m.endRun(id, pid)
	reason := exitReason(exitErr)
	tail := logTail(logPath)
	// A run still waiting for its boot ends here: an exit before boot fails it,
	// and a stop during boot cancels it.
	status, errText := activityCancelled, ""
	owned := false // the device record still has this process
	m.updateLogged(id, func(d *Device) {
		if d.PID != pid {
			return
		}
		owned = true
		switch d.State {
		case DeviceStarting:
			d.State = DeviceError
			d.Error = withLog("emulator exited before it finished booting: "+reason, tail)
			status, errText = activityError, d.Error
		case DeviceRunning, DeviceStopping:
			d.State = DeviceStopped
			d.Error = ""
		}
		clearRun(d)
	})
	m.markStatusStale(id)
	m.finishRun(id, pid, status, errText)
	if owned {
		// The emulator is gone, so an enrollment that drives it cannot finish.
		// Called after the update: cancelEnrollTask takes m.mu.
		m.cancelEnrollTask(id)
	}
}

// reconcile runs once at startup. It adopts the emulators that an earlier
// DroidYard started and that are still running. A device with no live
// emulator is set to stopped. Emulators are never stopped here: they have
// their own process group and outlive DroidYard.
func (m *Manager) reconcile() {
	m.mu.Lock()
	var live []Device
	for _, d := range m.devices {
		if d.State == DeviceStarting || d.State == DeviceRunning || d.State == DeviceStopping || d.PID != 0 {
			live = append(live, d)
		}
	}
	m.mu.Unlock()
	if len(live) == 0 {
		m.closeStaleRuns(nil)
		return
	}

	running, err := emulator.FindRunning(m.emu)
	if err != nil {
		// The emulators may still be alive, so their runs stay open.
		keep := make(map[string]bool)
		for _, d := range live {
			keep[d.Name] = true
		}
		m.closeStaleRuns(keep)
		log.Printf("restart check: %v", err)
		msg := "could not check for a running emulator after restart: " + err.Error()
		for _, d := range live {
			m.updateLogged(d.ID, func(x *Device) {
				x.State = DeviceError
				x.Error = msg
			})
		}
		return
	}

	keep := make(map[string]bool)
	for _, d := range live {
		for _, r := range running {
			if r.Name == d.Name && r.Port == d.Port {
				keep[d.Name] = true
			}
		}
	}
	m.closeStaleRuns(keep)

	matched := make(map[int]bool)
	for _, d := range live {
		idx := -1
		for j, r := range running {
			if r.Name == d.Name && r.Port == d.Port {
				idx = j
				break
			}
		}
		if idx < 0 {
			m.updateLogged(d.ID, func(x *Device) {
				x.State = DeviceStopped
				x.Error = ""
				clearRun(x)
			})
			m.markStatusStale(d.ID)
			continue
		}
		r := running[idx]
		matched[idx] = true
		ctx, cancel := context.WithCancel(context.Background())
		m.setRun(d.ID, r.PID, cancel)
		var started Device
		err := m.commitWith(func(devs *[]Device) error {
			j := indexOf(*devs, d.ID)
			if j < 0 {
				return httpError(http.StatusNotFound, "no device with id %q", d.ID)
			}
			x := &(*devs)[j]
			x.State = DeviceStarting
			x.Port = r.Port
			x.PID = r.PID
			x.Window = r.Window
			x.Error = ""
			started = *x
			return nil
		}, func() {
			// An adopted emulator keeps its open run. One with no run
			// (state from before the history existed) gets one.
			if !m.hasOpenRunLocked(d.Name) {
				m.openRunLocked(d.Name, TriggerManual)
			}
		})
		if err != nil {
			m.endRun(d.ID, r.PID)
			log.Printf("device %s: adopt emulator: %v", d.Name, err)
			continue
		}
		log.Printf("adopted emulator %s on port %d (pid %d)", started.Name, started.Port, started.PID)
		m.supervise(ctx, d.ID, m.logPath(d.Name), r.Port, r.PID, pollExit(r.PID, m.adoptPoll))
	}
	for j, r := range running {
		if !matched[j] {
			log.Printf("emulator %s on port %d has no device record and was left alone", r.Name, r.Port)
		}
	}
}

// closeStaleRuns closes the open runs left by an earlier server, except those
// of the devices in keep, whose emulators are still alive.
func (m *Manager) closeStaleRuns(keep map[string]bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closeStaleLocked(keep) {
		return
	}
	if err := m.saveLocked(); err != nil {
		log.Printf("close stale runs: %v", err)
	}
}

// commit applies change to the device list under mu, saves state.json and
// publishes "state". If change or the save fails, the list and the run history
// are restored.
func (m *Manager) commit(change func(devs *[]Device) error) error {
	return m.commitWith(change, nil)
}

// commitWith is commit with a hook. after runs under mu once change has
// succeeded and the run of any device whose emulator process ended or changed
// has been closed, so it sees the history as it stands then.
func (m *Manager) commitWith(change func(devs *[]Device) error, after func()) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	prev := append([]Device(nil), m.devices...)
	prevHistory := append([]RunEvent(nil), m.history...)
	restore := func() {
		m.devices = prev
		m.history = prevHistory
	}
	if err := change(&m.devices); err != nil {
		restore()
		return err
	}
	// A device that had an emulator process and now has none, or another one,
	// ends its run.
	for _, p := range prev {
		if p.PID == 0 {
			continue
		}
		if i := indexOf(m.devices, p.ID); i < 0 || m.devices[i].PID != p.PID {
			m.closeRunLocked(p.Name)
		}
	}
	if after != nil {
		after()
	}
	if err := m.saveLocked(); err != nil {
		restore()
		return err
	}
	m.hub.Publish("state", struct{}{})
	return nil
}

// update changes one device through commit and returns its new value. It is
// the only way a device's state changes.
func (m *Manager) update(id string, fn func(d *Device)) (Device, error) {
	var out Device
	err := m.commit(func(devs *[]Device) error {
		i := indexOf(*devs, id)
		if i < 0 {
			return httpError(http.StatusNotFound, "no device with id %q", id)
		}
		fn(&(*devs)[i])
		out = (*devs)[i]
		return nil
	})
	return out, err
}

// updateLogged is update for the background goroutines, which have no caller
// to answer. A failure is logged.
func (m *Manager) updateLogged(id string, fn func(d *Device)) {
	if _, err := m.update(id, fn); err != nil {
		log.Printf("device %s: %v", id, err)
	}
}

func (m *Manager) setRun(id string, pid int, cancel context.CancelFunc) {
	m.mu.Lock()
	m.runs[id] = runHandle{pid: pid, cancel: cancel}
	m.mu.Unlock()
	// The cached status of the run before is kept but marked stale, until the
	// next probe of this run replaces it.
	m.markStatusStale(id)
}

// endRun ends the boot wait of one run. A newer run of the same device is left
// alone.
func (m *Manager) endRun(id string, pid int) {
	m.mu.Lock()
	h, ok := m.runs[id]
	match := ok && h.pid == pid
	if match {
		delete(m.runs, id)
	}
	m.mu.Unlock()
	if match {
		h.cancel()
	}
}

// cancelBoot ends the boot wait of a device, whichever run it belongs to.
func (m *Manager) cancelBoot(id string) {
	m.mu.Lock()
	h, ok := m.runs[id]
	delete(m.runs, id)
	m.mu.Unlock()
	if ok {
		h.cancel()
	}
}

// prepareLog makes the log folder and returns the log path for a device.
func (m *Manager) prepareLog(name string) (string, error) {
	if err := os.MkdirAll(filepath.Join(m.root, logDirName), 0o700); err != nil {
		return "", fmt.Errorf("create log folder: %w", err)
	}
	return m.logPath(name), nil
}

func (m *Manager) logPath(name string) string {
	return filepath.Join(m.root, logDirName, name+".log")
}

// readDeviceID reads the {"id"} body of the run, stop and delete endpoints.
// It writes the 400 answer itself and reports false when the id is missing.
func readDeviceID(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return "", false
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return "", false
	}
	return in.ID, true
}

// spawnedWaiter waits for a process that DroidYard started.
func spawnedWaiter(done <-chan error) func() error {
	return func() error { return <-done }
}

// pollExit waits for an adopted process, which has no exit channel. It checks
// the pid at once, then every interval.
func pollExit(pid int, every time.Duration) func() error {
	return func() error {
		for processAlive(pid) {
			time.Sleep(every)
		}
		return nil
	}
}

// processAlive reports whether pid exists. An unreaped zombie counts as alive.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// freePort returns the lowest even console port in range that no other device
// holds and whose port and port+1 can both be listened on right now.
func freePort(taken map[int]bool) (int, error) {
	for port := consolePortMin; port <= consolePortMax; port += 2 {
		if taken[port] {
			continue
		}
		if portFree(port) && portFree(port+1) {
			return port, nil
		}
	}
	return 0, fmt.Errorf("no free emulator port between %d and %d", consolePortMin, consolePortMax)
}

func portFree(port int) bool {
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// ramLimitMB is the most RAM a device may get: half the host RAM, capped at
// ramCapMB. A host whose RAM cannot be read gets the cap.
func ramLimitMB(hostBytes uint64) int {
	if hostBytes == 0 {
		return ramCapMB
	}
	half := int(hostBytes >> 21) // bytes to MB, then halved
	if half > ramCapMB {
		return ramCapMB
	}
	return half
}

// diskLimitGB is the most disk a device may get: the free space less the
// reserve, capped at diskCapGB. It can be negative for a nearly full disk.
func diskLimitGB(freeBytes int64) int {
	gb := int(freeBytes>>30) - diskReserveGB
	if gb > diskCapGB {
		return diskCapGB
	}
	return gb
}

// coresFor is the CPU count of a new device: the host's, capped, at least 1.
func coresFor(n int) int {
	if n > maxCores {
		n = maxCores
	}
	if n < 1 {
		n = 1
	}
	return n
}

// installedImage reports whether the image id is installed under sdkRoot, of any variant.
func installedImage(sdkRoot, id string) bool {
	for _, img := range scanLocalImages(sdkRoot) {
		if img.ID == id {
			return true
		}
	}
	return false
}

// avdOnDisk reports whether an AVD of this name has files in the AVD home.
func avdOnDisk(env emulator.Env, name string) bool {
	return fileExists(filepath.Join(env.AVDHome, name+".ini")) ||
		fileExists(filepath.Join(env.AVDHome, name+".avd"))
}

func indexOf(devs []Device, id string) int {
	for i := range devs {
		if devs[i].ID == id {
			return i
		}
	}
	return -1
}

// deviceNamed reports whether a device has this name, ignoring case.
func deviceNamed(devs []Device, name string) bool {
	for _, d := range devs {
		if strings.EqualFold(d.Name, name) {
			return true
		}
	}
	return false
}

// clearRun forgets the emulator process, its port and its window mode.
func clearRun(d *Device) {
	d.PID = 0
	d.Port = 0
	d.Window = false
}

// exitReason describes how an emulator process ended.
func exitReason(err error) string {
	if err == nil {
		return "exit status 0"
	}
	return err.Error()
}

// withLog adds the end of the emulator log to a message, when there is one.
func withLog(msg, tail string) string {
	if tail == "" {
		return msg
	}
	return msg + ". Log: " + tail
}

// logTail returns the last few non-empty lines of a log, joined by " | " and
// cut to logTailBytes. It returns "" when the log cannot be read.
func logTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	start := fi.Size() - logReadBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, fi.Size()-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	var keep []string
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			keep = append(keep, line)
		}
	}
	if len(keep) > logTailLines {
		keep = keep[len(keep)-logTailLines:]
	}
	out := strings.Join(keep, " | ")
	if len(out) > logTailBytes {
		out = out[:logTailBytes] + "..."
	}
	return out
}

// newDeviceID returns an id such as d-1a2b3c.
func newDeviceID() (string, error) {
	var b [3]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "d-" + hex.EncodeToString(b[:]), nil
}
