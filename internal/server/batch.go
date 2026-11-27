package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"droidyard/internal/emulator"
)

// Batch modes for POST /api/device/batch.
const (
	batchModeCreate = "create"
	batchModeClone  = "clone"
)

// batchRequest is the body of POST /api/device/batch. Source and RandomSerial
// are used by clone only. Source is an id or an exact name. Image, Profile, RAMMB
// and DiskGB are used by create only. Count 0 means 1. AutoEnroll is an
// enrollment profile id or Server Name that every device runs at its first boot
// (autoenroll.go). It is checked against the image the devices will use.
type batchRequest struct {
	Mode         string `json:"mode"`
	Source       string `json:"source"`
	Image        string `json:"image"`
	Profile      string `json:"profile"`
	RAMMB        int    `json:"ramMB"`
	DiskGB       int    `json:"diskGB"`
	NameTemplate string `json:"nameTemplate"`
	Count        int    `json:"count"`
	// RandomSerial is a pointer so that an absent field can be told from false.
	RandomSerial *bool  `json:"randomSerial"`
	AutoEnroll   string `json:"autoEnroll"`
}

// randomSerial reports whether each clone gets a new serial. An absent field
// means true; false keeps the source's serial.
func (in batchRequest) randomSerial() bool {
	return in.RandomSerial == nil || *in.RandomSerial
}

// handleDeviceBatch serves POST /api/device/batch. It checks the request and
// plans the names, then answers 202 and creates the devices in the background,
// one at a time. Every check that can refuse the batch runs before the answer.
func (m *Manager) handleDeviceBatch(w http.ResponseWriter, r *http.Request) {
	var in batchRequest
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.Mode != batchModeCreate && in.Mode != batchModeClone {
		writeError(w, http.StatusBadRequest, `mode must be "create" or "clone"`)
		return
	}
	if in.Count == 0 {
		in.Count = 1
	}
	srcID, image := "", in.Image
	var err error
	if in.Mode == batchModeClone {
		srcID, image, err = m.batchSource(in.Source)
	} else {
		err = m.checkBatchCreate(in)
	}
	if err == nil {
		// A clone has its source's image, so that image is the one checked.
		in.AutoEnroll, err = m.checkAutoEnroll(in.AutoEnroll, image)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	names, err := m.planBatchNames(in.NameTemplate, in.Count)
	if err != nil {
		writeErr(w, err)
		return
	}

	batch := "b" + strconv.FormatInt(time.Now().UnixNano(), 10)
	m.batchWG.Add(1)
	go m.runBatch(in, srcID, names)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"batch": batch,
		"names": names,
		"count": len(names),
	})
}

// batchSource finds the clone source by id, or by exact name when no id
// matches. It answers 404 when there is none and 409 unless the device is
// stopped with no process. It returns the source id and its image.
func (m *Manager) batchSource(ref string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, ref)
	if i < 0 {
		for j := range m.devices {
			if m.devices[j].Name == ref {
				i = j
				break
			}
		}
	}
	if i < 0 {
		return "", "", httpError(http.StatusNotFound, "no device with id or name %q", ref)
	}
	src := m.devices[i]
	if src.State != DeviceStopped || src.PID != 0 {
		return "", "", httpError(http.StatusConflict, "device %s is %s: stop it before cloning it", src.Name, src.State)
	}
	return src.ID, src.Image, nil
}

// checkBatchCreate answers 400 for a create batch whose image, profile, RAM or
// disk the server would refuse. It mirrors the checks in createDevice, which
// still runs for every device.
func (m *Manager) checkBatchCreate(in batchRequest) error {
	if !installedImage(m.sdkRoot, in.Image) {
		return httpError(http.StatusBadRequest, "image %q is not installed: install it first", in.Image)
	}
	if _, ok := emulator.ProfileByID(in.Profile); !ok {
		return httpError(http.StatusBadRequest, "unknown device profile %q", in.Profile)
	}
	if err := m.checkRAM(in.RAMMB); err != nil {
		return err
	}
	free, err := m.freeBytes(m.root)
	if err != nil {
		return fmt.Errorf("could not read free space: %w", err)
	}
	diskMax := diskLimitGB(free)
	if diskMax < minDiskGB {
		return httpError(http.StatusBadRequest, "not enough free disk space for a device: %d GB is kept free", diskReserveGB)
	}
	if in.DiskGB < minDiskGB || in.DiskGB > diskMax {
		return httpError(http.StatusBadRequest, "diskGB must be between %d and %d", minDiskGB, diskMax)
	}
	return nil
}

// planBatchNames allocates count device names for tpl and reserves them, so a
// batch planned later does not pick the same names before these devices exist.
// A name is taken when a device has it, its AVD is on disk, or another batch
// has reserved it (all case-insensitive). allocMu, mu and resMu are held for
// the whole plan and reserve step, so no other plan can interleave with it.
func (m *Manager) planBatchNames(tpl string, count int) ([]string, error) {
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	m.resMu.Lock()
	defer m.resMu.Unlock()

	used := make(map[string]bool, len(m.devices))
	for _, d := range m.devices {
		used[strings.ToLower(d.Name)] = true
	}
	taken := func(name string) bool {
		key := strings.ToLower(name)
		return used[key] || m.reservedNames[key] || avdOnDisk(m.emu, name)
	}
	names, err := allocDeviceNames(tpl, count, taken, newRand8)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		m.reservedNames[strings.ToLower(n)] = true
	}
	return names, nil
}

// releaseNames drops the reservations that planBatchNames made for names. A
// name that now has a device is still taken by that device.
func (m *Manager) releaseNames(names ...string) {
	m.resMu.Lock()
	defer m.resMu.Unlock()
	for _, n := range names {
		delete(m.reservedNames, strings.ToLower(n))
	}
}

// batchStopping reports whether the server has begun to stop.
func (m *Manager) batchStopping() bool {
	select {
	case <-m.stopCh:
		return true
	default:
		return false
	}
}

// runBatch creates the planned devices one after another. A failed device is
// logged in the Activity list and the loop goes on. It stops starting devices
// once the server is stopping, and it releases the names it never started. The
// caller has added 1 to batchWG.
func (m *Manager) runBatch(in batchRequest, srcID string, names []string) {
	defer m.batchWG.Done()
	for i, name := range names {
		if m.batchStopping() {
			m.releaseNames(names[i:]...)
			break
		}
		m.runBatchDevice(in, srcID, name)
	}
	m.hub.Publish("state", struct{}{})
}

// runBatchDevice creates or clones one device of a batch and logs it. Its name
// is released when this returns, whether the device was made or not.
func (m *Manager) runBatchDevice(in batchRequest, srcID, name string) {
	defer m.releaseNames(name)
	if in.Mode == batchModeClone {
		act := m.beginActivity(actDeviceClone, name, "")
		_, err := m.cloneDeviceAuto(srcID, name, in.randomSerial(), in.AutoEnroll)
		m.finishActivity(act, err, "")
		return
	}
	act := m.beginActivity(actDeviceCreate, name, "")
	_, err := m.createDevice(createRequest{
		Name:       name,
		Image:      in.Image,
		Profile:    in.Profile,
		RAMMB:      in.RAMMB,
		DiskGB:     in.DiskGB,
		AutoEnroll: in.AutoEnroll,
	})
	m.finishActivity(act, err, "")
}
