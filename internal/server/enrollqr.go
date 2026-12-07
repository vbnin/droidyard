package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Enrollment QR images. The Jamf console makes the QR code. DroidYard keeps one
// image per device and shows it to the emulator's virtual camera at the device's
// next start (emulator.StartOptions.Poster). Files live in <root>/enroll.
const (
	enrollDirName = "enroll"
	enrollQRMax   = 2 << 20                     // largest image: 2 MiB
	enrollQRBody  = enrollQRMax + opUploadSlack // whole multipart body
	enrollSaved   = "saved; applies at next start"
	enrollRemoved = "removed; applies at next start"
)

// enrollExts are the extensions an enrollment image can have. The extension
// follows the content, never the client's file name.
var enrollExts = []string{".png", ".jpg"}

// pngSig is the PNG file signature. jpegSig is the start of every JPEG file.
var (
	pngSig  = []byte("\x89PNG\r\n\x1a\n")
	jpegSig = []byte{0xff, 0xd8, 0xff}
)

// enrollExtFor returns the extension of an image whose first bytes are head, or
// "" when head is neither a PNG nor a JPEG signature.
func enrollExtFor(head []byte) string {
	switch {
	case bytes.HasPrefix(head, pngSig):
		return ".png"
	case bytes.HasPrefix(head, jpegSig):
		return ".jpg"
	}
	return ""
}

// enrollAnswer is the answer of the enrollment image routes. Message says when
// the change takes effect.
type enrollAnswer struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// enrollDir returns <root>/enroll, created with mode 0700.
func (m *Manager) enrollDir() (string, error) {
	dir := filepath.Join(m.root, enrollDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create enroll folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("set enroll folder mode: %w", err)
	}
	return dir, nil
}

// deviceExists reports whether a device with this id is known.
func (m *Manager) deviceExists(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return indexOf(m.devices, id) >= 0
}

// enrollQRFile returns the path of the device's enrollment image, or "" when it
// has none. Launch passes this path as the poster.
func (m *Manager) enrollQRFile(id string) string {
	dir := filepath.Join(m.root, enrollDirName)
	for _, ext := range enrollExts {
		p := filepath.Join(dir, id+ext)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

// hasEnrollQR reports whether the device has an enrollment image on disk.
func (m *Manager) hasEnrollQR(id string) bool {
	return m.enrollQRFile(id) != ""
}

// removeEnrollQR deletes the device's enrollment image, whichever extension it
// has. Files that are already gone are not an error.
func (m *Manager) removeEnrollQR(id string) error {
	dir := filepath.Join(m.root, enrollDirName)
	var first error
	for _, ext := range enrollExts {
		err := os.Remove(filepath.Join(dir, id+ext))
		if err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

// deviceViews adds the enrollQR flag to each device for the device list. The
// flag is read from disk here and is never saved in state.json. A device also
// gets its cached status, when it has one (devstatus.go), running or not. A
// device that is not running gets stale: true, so its values read as last known.
// lastRun maps a device name to the start of its newest run (see handleDevices);
// a device missing from it gets no lastRun field.
func (m *Manager) deviceViews(devs []Device, lastRun map[string]time.Time) []deviceView {
	out := make([]deviceView, 0, len(devs))
	for _, d := range devs {
		v := deviceView{Device: d, EnrollQR: m.hasEnrollQR(d.ID)}
		if s, ok := m.shownStatus(d.ID); ok {
			if d.State != DeviceRunning {
				s.Stale = true
			}
			v.Status = &s
		}
		if t, ok := lastRun[d.Name]; ok {
			v.LastRun = &t
		}
		out = append(out, v)
	}
	return out
}

// handleEnrollQR serves POST /api/device/enroll-qr, a multipart form with the
// fields id (first) and file: a PNG or JPEG image of at most 2 MiB. The file
// name and the client's content type are ignored; the content decides. The
// image is shown the next time the device starts.
func (m *Manager) handleEnrollQR(w http.ResponseWriter, r *http.Request) {
	if err := m.readEnrollQR(w, r); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, enrollAnswer{OK: true, Message: enrollSaved})
}

// readEnrollQR reads the form. The id field must come before the file, so the
// device is checked before any image byte is written.
func (m *Manager) readEnrollQR(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, enrollQRBody)
	mr, err := r.MultipartReader()
	if err != nil {
		return httpError(http.StatusBadRequest, "send the request as multipart/form-data")
	}
	var id string
	stored := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return uploadReadErr(err)
		}
		name := part.FormName()
		if name != "file" {
			text, err := io.ReadAll(io.LimitReader(part, opFieldBytes+1))
			if err != nil {
				return uploadReadErr(err)
			}
			if len(text) > opFieldBytes {
				return httpError(http.StatusBadRequest, "field %s is too long", name)
			}
			if name == "id" {
				id = string(text)
			}
			continue
		}
		if stored {
			return httpError(http.StatusBadRequest, "send one file")
		}
		if id == "" {
			return httpError(http.StatusBadRequest, "send the id field before the file")
		}
		if err := m.storeEnrollQR(id, part); err != nil {
			return err
		}
		stored = true
	}
	if !stored {
		return httpError(http.StatusBadRequest, "file is required")
	}
	return nil
}

// storeEnrollQR puts one image in place for a known device. The image is sniffed
// before anything is written. It goes to a temp file in the enroll folder, is
// renamed over the old image, and the image with the other extension is removed.
func (m *Manager) storeEnrollQR(id string, img io.Reader) error {
	if !m.deviceExists(id) {
		return httpError(http.StatusNotFound, "no device with id %q", id)
	}
	dir, err := m.enrollDir()
	if err != nil {
		return err
	}
	head := make([]byte, len(pngSig))
	n, err := io.ReadFull(img, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return uploadReadErr(err)
	}
	head = head[:n]
	ext := enrollExtFor(head)
	if ext == "" {
		return httpError(http.StatusBadRequest, "the file must be a PNG or JPEG image")
	}
	f, err := os.CreateTemp(dir, "enroll-*.tmp") // mode 0600
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmp := f.Name()
	// Once the rename has moved the file, this removes nothing.
	defer func() { _ = os.Remove(tmp) }()
	size, err := io.Copy(f, io.LimitReader(io.MultiReader(bytes.NewReader(head), img), enrollQRMax+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return uploadReadErr(err)
	}
	if size > enrollQRMax {
		return httpError(http.StatusRequestEntityTooLarge, "the image is larger than 2 MiB")
	}
	if err := os.Rename(tmp, filepath.Join(dir, id+ext)); err != nil {
		return fmt.Errorf("save image: %w", err)
	}
	for _, other := range enrollExts {
		if other == ext {
			continue
		}
		if err := os.Remove(filepath.Join(dir, id+other)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("remove old enrollment image of %s: %v", id, err)
		}
	}
	// The device may have been deleted while the image was read. Its own removal
	// may have run before the rename, so the image is removed here.
	if !m.deviceExists(id) {
		if err := m.removeEnrollQR(id); err != nil {
			log.Printf("remove enrollment image of %s: %v", id, err)
		}
		return httpError(http.StatusNotFound, "no device with id %q", id)
	}
	return nil
}

// handleEnrollQRClear serves POST /api/device/enroll-qr/clear {"id"}. It removes
// the device's enrollment image. A device with no image is not an error.
func (m *Manager) handleEnrollQRClear(w http.ResponseWriter, r *http.Request) {
	id, ok := readDeviceID(w, r)
	if !ok {
		return
	}
	if !m.deviceExists(id) {
		writeErr(w, httpError(http.StatusNotFound, "no device with id %q", id))
		return
	}
	if err := m.removeEnrollQR(id); err != nil {
		writeErr(w, fmt.Errorf("remove enrollment image: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, enrollAnswer{OK: true, Message: enrollRemoved})
}
