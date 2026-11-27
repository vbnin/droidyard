package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"droidyard/internal/adbctl"
)

// Limits and timeouts of the device operation routes (adb on a running device).
const (
	opJSONBody        = 80 << 10  // JSON body of the device operation routes
	opInstallBody     = 500 << 20 // APK upload
	opPushBody        = 1 << 30   // file upload for push
	opPullBytes       = 1 << 30   // largest file pull will send back
	opUploadSlack     = 1 << 20   // multipart headers on top of the file
	opFieldBytes      = 4 << 10   // one text field of a multipart form
	opDefaultExecSec  = 120
	opMaxExecSec      = 1800
	opExecGrace       = 30 * time.Second // on top of the adb timeout of exec
	opShortTimeout    = 60 * time.Second
	opInstallTimeout  = 10 * time.Minute
	opTransferTimeout = 30 * time.Minute
	opExecLogChars    = 100
	uploadsDirName    = "uploads"
)

// deviceRequest is the JSON body of the device operation routes. Each route
// reads only the fields it needs.
type deviceRequest struct {
	ID         string `json:"id"`
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeoutSec"`
	Package    string `json:"package"`
	URL        string `json:"url"`
	Path       string `json:"path"`
}

// execResponse is the answer of POST /api/device/exec.
type execResponse struct {
	Output     string `json:"output"`
	ExitCode   int    `json:"exitCode"`
	TimedOut   bool   `json:"timedOut"`
	Truncated  bool   `json:"truncated"`
	DurationMs int64  `json:"durationMs"`
}

// ownerJSON is one owner in the device info answer.
type ownerJSON struct {
	User       int    `json:"user"`
	Component  string `json:"component"`
	Kind       string `json:"kind"`
	ParentUser int    `json:"parentUser"`
}

// ownerListJSON converts owners to their API shape. It returns an empty list,
// not nil, so JSON shows [].
func ownerListJSON(owners []adbctl.Owner) []ownerJSON {
	out := make([]ownerJSON, 0, len(owners))
	for _, o := range owners {
		out = append(out, ownerJSON{User: o.User, Component: o.Component, Kind: o.Kind, ParentUser: o.ParentUser})
	}
	return out
}

// deviceRefJSON names a device in the info answer.
type deviceRefJSON struct {
	ID    string      `json:"id"`
	Name  string      `json:"name"`
	State DeviceState `json:"state"`
}

// deviceInfoJSON is the device part of GET /api/device/info. adbctl.Info has
// no JSON tags, so the fields are copied here under their API names.
type deviceInfoJSON struct {
	Model         string      `json:"model"`
	Release       string      `json:"release"`
	SDK           string      `json:"sdk"`
	ABI           string      `json:"abi"`
	Manufacturer  string      `json:"manufacturer"`
	BootCompleted bool        `json:"bootCompleted"`
	GMS           bool        `json:"gms"`
	Owners        []string    `json:"owners"`
	OwnerList     []ownerJSON `json:"ownerList"`
	OwnerSummary  string      `json:"ownerSummary"`
}

// deviceInfoResponse is the answer of GET /api/device/info.
type deviceInfoResponse struct {
	Device deviceRefJSON  `json:"device"`
	Info   deviceInfoJSON `json:"info"`
	// Relay is the device's IPv4 relay setting and the relay's counters.
	Relay relayInfoJSON `json:"relay"`
	// Serial is the saved serial. ReportedSerial is ro.serialno read from the
	// running device, "" when adb cannot say.
	Serial         string `json:"serial"`
	ReportedSerial string `json:"reportedSerial"`
}

// countingRunner counts the adb calls one request makes. adbError uses the
// count to tell a refused request (no adb call) from a failed adb call.
type countingRunner struct {
	r     adbctl.Runner
	calls int
}

func (c *countingRunner) Run(ctx context.Context, serial string, args ...string) (string, error) {
	c.calls++
	return c.r.Run(ctx, serial, args...)
}

// RunBounded forwards to the wrapped runner's RunBounded and counts the call.
// A wrapped runner without it (a test hook) runs through Run instead, and the
// answer is split the same way, with killed always false.
func (c *countingRunner) RunBounded(ctx context.Context, serial string, headMax, tailMax int, killAfter int64, args ...string) (head, tail string, total int64, killed bool, err error) {
	c.calls++
	if br, ok := c.r.(adbctl.BoundedRunner); ok {
		return br.RunBounded(ctx, serial, headMax, tailMax, killAfter, args...)
	}
	out, err := c.r.Run(ctx, serial, args...)
	head, tail = adbctl.SplitHeadTail(out, headMax, tailMax)
	return head, tail, int64(len(out)), false, err
}

// adbClient finds a device by id and returns an adbctl client for its emulator
// serial. It answers 404 for an unknown id and 409 for a device that is not
// running. The client's runner is the Manager's emulator environment, or the
// test hook adbRunner when it is set.
func (m *Manager) adbClient(id string) (*adbctl.Client, Device, error) {
	m.mu.Lock()
	i := indexOf(m.devices, id)
	var d Device
	if i >= 0 {
		d = m.devices[i]
	}
	m.mu.Unlock()
	if i < 0 {
		return nil, Device{}, httpError(http.StatusNotFound, "no device with id %q", id)
	}
	if d.State != DeviceRunning {
		return nil, d, httpError(http.StatusConflict, "device is not running")
	}
	var r adbctl.Runner = m.emu
	if m.adbRunner != nil {
		r = m.adbRunner(d)
	}
	serial := "emulator-" + strconv.Itoa(d.Port)
	return adbctl.New(&countingRunner{r: r}, serial), d, nil
}

// adbError answers an error from adbctl. adbctl checks its input before it
// calls adb, so an error with no adb call is a refused request (400). An error
// after an adb call is a failed device operation (502), and its message
// carries adb's output.
func adbError(w http.ResponseWriter, c *adbctl.Client, err error) {
	status := http.StatusBadRequest
	if cr, ok := c.R.(*countingRunner); ok && cr.calls > 0 {
		status = http.StatusBadGateway
	}
	writeError(w, status, err.Error())
}

// readOpJSON reads the JSON body of a device operation route, capped at
// opJSONBody. It writes the answer itself and reports false on an error. An
// empty body is accepted and leaves v as it is.
func readOpJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	limitRead(w)
	r.Body = http.MaxBytesReader(w, r.Body, opJSONBody)
	err := json.NewDecoder(r.Body).Decode(v)
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body is larger than 80 KiB")
		return false
	}
	writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
	return false
}

// deviceOp handles a route that takes {"id", ...} and answers {"ok":true}. run
// makes the adb call under a context with the given timeout.
func (m *Manager) deviceOp(w http.ResponseWriter, r *http.Request, timeout time.Duration,
	run func(ctx context.Context, c *adbctl.Client, in deviceRequest) error) {
	var in deviceRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	c, _, err := m.adbClient(in.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	if err := run(ctx, c, in); err != nil {
		adbError(w, c, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeviceInfo serves GET /api/device/info?id=.
func (m *Manager) handleDeviceInfo(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	c, d, err := m.adbClient(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), opShortTimeout)
	defer cancel()
	info, err := c.Info(ctx)
	if err != nil {
		adbError(w, c, err)
		return
	}
	owners := info.Owners
	if owners == nil {
		owners = []string{}
	}
	writeJSON(w, http.StatusOK, deviceInfoResponse{
		Device:         deviceRefJSON{ID: d.ID, Name: d.Name, State: d.State},
		Relay:          m.relayInfo(d.IPv4Relay),
		Serial:         d.Serial,
		ReportedSerial: reportedSerial(ctx, c),
		Info: deviceInfoJSON{
			Model:         info.Model,
			Release:       info.Release,
			SDK:           info.SDK,
			ABI:           info.ABI,
			Manufacturer:  info.Manufacturer,
			BootCompleted: info.BootCompleted,
			GMS:           info.GMS,
			Owners:        owners,
			OwnerList:     ownerListJSON(info.OwnerList),
			OwnerSummary:  info.OwnerSummary,
		},
	})
}

// handleDeviceExec serves POST /api/device/exec {"id","command","timeoutSec"}.
// timeoutSec is 0 for the default of 120 s and at most 1800 s. A non-zero
// remote exit code is an answer, not an error. The log gets the device name and
// the first 100 characters of the command, never the output.
func (m *Manager) handleDeviceExec(w http.ResponseWriter, r *http.Request) {
	var in deviceRequest
	if !readOpJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	if in.TimeoutSec < 0 || in.TimeoutSec > opMaxExecSec {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("timeoutSec must be 0 to %d", opMaxExecSec))
		return
	}
	c, d, err := m.adbClient(in.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if in.TimeoutSec == 0 {
		in.TimeoutSec = opDefaultExecSec
	}
	timeout := time.Duration(in.TimeoutSec) * time.Second
	log.Printf("device %s: exec %q", d.Name, truncateRunes(in.Command, opExecLogChars))
	ctx, cancel := context.WithTimeout(r.Context(), timeout+opExecGrace)
	defer cancel()
	res, err := c.Exec(ctx, in.Command, timeout)
	if err != nil {
		adbError(w, c, err)
		return
	}
	writeJSON(w, http.StatusOK, execResponse{
		Output:     res.Output,
		ExitCode:   res.ExitCode,
		TimedOut:   res.TimedOut,
		Truncated:  res.Truncated,
		DurationMs: res.DurationMs,
	})
}

// truncateRunes returns the first n characters of s.
func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// handleDevicePackages serves GET /api/device/packages?id=&thirdParty=1.
// thirdParty=1 lists only the non-system packages; 0 or no value lists all.
func (m *Manager) handleDevicePackages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	thirdParty := false
	switch q.Get("thirdParty") {
	case "", "0":
	case "1":
		thirdParty = true
	default:
		writeError(w, http.StatusBadRequest, "thirdParty must be 1 or 0")
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), opShortTimeout)
	defer cancel()
	pkgs, err := c.ListPackages(ctx, thirdParty)
	if err != nil {
		adbError(w, c, err)
		return
	}
	if pkgs == nil {
		pkgs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string][]string{"packages": pkgs})
}

// handleDeviceUninstall serves POST /api/device/uninstall {"id","package"}.
func (m *Manager) handleDeviceUninstall(w http.ResponseWriter, r *http.Request) {
	m.deviceOp(w, r, opShortTimeout, func(ctx context.Context, c *adbctl.Client, in deviceRequest) error {
		act := m.beginActivity(actDeviceUninstall, m.nameOf(in.ID), "")
		err := c.Uninstall(ctx, in.Package)
		m.finishActivity(act, err, "")
		return err
	})
}

// handleDeviceStartApp serves POST /api/device/start-app {"id","package"}. It
// opens the package's launcher activity.
func (m *Manager) handleDeviceStartApp(w http.ResponseWriter, r *http.Request) {
	m.deviceOp(w, r, opShortTimeout, func(ctx context.Context, c *adbctl.Client, in deviceRequest) error {
		return c.StartApp(ctx, in.Package)
	})
}

// handleDeviceForceStop serves POST /api/device/force-stop {"id","package"}.
func (m *Manager) handleDeviceForceStop(w http.ResponseWriter, r *http.Request) {
	m.deviceOp(w, r, opShortTimeout, func(ctx context.Context, c *adbctl.Client, in deviceRequest) error {
		return c.ForceStop(ctx, in.Package)
	})
}

// handleDeviceOpenURL serves POST /api/device/open-url {"id","url"}. Only the
// schemes http, https, mailto, tel, geo and market are accepted. An Android
// Enterprise enrollment link turns the IPv4 relay on first, because the device
// needs it to reach Google. A failed relay does not stop the link from opening.
func (m *Manager) handleDeviceOpenURL(w http.ResponseWriter, r *http.Request) {
	m.deviceOp(w, r, opShortTimeout, func(ctx context.Context, c *adbctl.Client, in deviceRequest) error {
		if isEnrollmentLink(in.URL) {
			m.relayForEnrollmentLink(ctx, c, in.ID)
		}
		return c.OpenURL(ctx, in.URL)
	})
}

// handleDeviceDeleteFile serves POST /api/device/delete-file {"id","path"}. The
// path must be under /sdcard/, /storage/emulated/0/ or /data/local/tmp/.
func (m *Manager) handleDeviceDeleteFile(w http.ResponseWriter, r *http.Request) {
	m.deviceOp(w, r, opShortTimeout, func(ctx context.Context, c *adbctl.Client, in deviceRequest) error {
		return c.DeleteFile(ctx, in.Path)
	})
}

// uploadReadErr maps an error from reading the request body. A body over its
// cap is 413. Anything else is a bad upload.
func uploadReadErr(err error) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return httpError(http.StatusRequestEntityTooLarge, "upload is larger than its limit")
	}
	return httpError(http.StatusBadRequest, "could not read the upload: %v", err)
}

// uploadDir returns <root>/uploads, created with mode 0700. The temp files of
// installs, pushes and pulls live here and are removed when each request ends.
func (m *Manager) uploadDir() (string, error) {
	dir := filepath.Join(m.root, uploadsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create uploads folder: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("set uploads folder mode: %w", err)
	}
	return dir, nil
}

// upload reads one multipart form. Text parts are kept in fields. The file part
// is streamed into a new temp file in the uploads folder. The client's file name
// is only checked, never used as a path.
type upload struct {
	m       *Manager
	dir     string
	ext     string // required suffix of the client's file name, "" for any
	pattern string // os.CreateTemp pattern for the temp file
	fields  map[string]string
	tmp     string // the temp file, "" until the file part is read
	client  *adbctl.Client
}

// readUpload reads the multipart body of one request of at most maxBody bytes
// (plus slack for the headers). On success the caller removes u.tmp. On error
// nothing is left behind.
func (m *Manager) readUpload(w http.ResponseWriter, r *http.Request, maxBody int64, ext, pattern string) (*upload, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody+opUploadSlack)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, httpError(http.StatusBadRequest, "send the request as multipart/form-data")
	}
	dir, err := m.uploadDir()
	if err != nil {
		return nil, err
	}
	u := &upload{m: m, dir: dir, ext: ext, pattern: pattern, fields: map[string]string{}}
	if err := u.read(mr); err != nil {
		removeUpload(u.tmp)
		return nil, err
	}
	return u, nil
}

// read goes through the parts in order. The id field must come before the file,
// so the device is checked before any byte is written. The other fields may
// come in any order, because nothing is done with them until the form is read.
func (u *upload) read(mr *multipart.Reader) error {
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return uploadReadErr(err)
		}
		if part.FormName() != "file" {
			text, err := io.ReadAll(io.LimitReader(part, opFieldBytes+1))
			if err != nil {
				return uploadReadErr(err)
			}
			if len(text) > opFieldBytes {
				return httpError(http.StatusBadRequest, "field %s is too long", part.FormName())
			}
			u.fields[part.FormName()] = string(text)
			continue
		}
		if err := u.file(part); err != nil {
			return err
		}
	}
	if u.tmp == "" {
		return httpError(http.StatusBadRequest, "file is required")
	}
	return nil
}

// file checks the device and the client's file name, then streams the part
// into a new temp file.
func (u *upload) file(part *multipart.Part) error {
	if u.tmp != "" {
		return httpError(http.StatusBadRequest, "send one file")
	}
	if u.fields["id"] == "" {
		return httpError(http.StatusBadRequest, "send the id field before the file")
	}
	name := part.FileName()
	if name == "" {
		return httpError(http.StatusBadRequest, "the file must be sent as a file part")
	}
	if u.ext != "" && !strings.HasSuffix(strings.ToLower(name), u.ext) {
		return httpError(http.StatusBadRequest, "the file name must end in %s", u.ext)
	}
	c, _, err := u.m.adbClient(u.fields["id"])
	if err != nil {
		return err
	}
	u.client = c
	f, err := os.CreateTemp(u.dir, u.pattern)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	u.tmp = f.Name()
	_, err = io.Copy(f, part)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return uploadReadErr(err)
	}
	return nil
}

// removeUpload deletes one temp file of the uploads folder. An empty name or a
// file that is already gone is not an error.
func removeUpload(p string) {
	if p == "" {
		return
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		log.Printf("remove upload %s: %v", filepath.Base(p), err)
	}
}

// handleDeviceInstall serves POST /api/device/install, a multipart form with the
// fields id (first) and file (an .apk). The APK goes through adb install -r -g.
func (m *Manager) handleDeviceInstall(w http.ResponseWriter, r *http.Request) {
	u, err := m.readUpload(w, r, opInstallBody, ".apk", "upload-*.apk")
	if err != nil {
		writeErr(w, err)
		return
	}
	defer removeUpload(u.tmp)
	ctx, cancel := context.WithTimeout(r.Context(), opInstallTimeout)
	defer cancel()
	act := m.beginActivity(actDeviceInstallAPK, m.nameOf(u.fields["id"]), "")
	out, err := u.client.InstallAPK(ctx, u.tmp)
	m.finishActivity(act, err, out, u.tmp)
	if err != nil {
		adbError(w, u.client, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out})
}

// handleDevicePush serves POST /api/device/push, a multipart form with the fields
// id (first), file and devicePath. The file is pushed to devicePath.
func (m *Manager) handleDevicePush(w http.ResponseWriter, r *http.Request) {
	u, err := m.readUpload(w, r, opPushBody, "", "upload-*.bin")
	if err != nil {
		writeErr(w, err)
		return
	}
	defer removeUpload(u.tmp)
	ctx, cancel := context.WithTimeout(r.Context(), opTransferTimeout)
	defer cancel()
	act := m.beginActivity(actDevicePush, m.nameOf(u.fields["id"]), "")
	err = u.client.Push(ctx, u.tmp, u.fields["devicePath"])
	m.finishActivity(act, err, "", u.tmp, u.fields["devicePath"])
	if err != nil {
		adbError(w, u.client, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDevicePull serves GET /api/device/pull?id=&path=. The file is pulled to
// a new folder under the uploads folder and sent back as an attachment. The
// folder is removed when the request ends.
func (m *Manager) handleDevicePull(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	c, _, err := m.adbClient(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	devicePath := q.Get("path")
	uploads, err := m.uploadDir()
	if err != nil {
		writeErr(w, err)
		return
	}
	dir, err := os.MkdirTemp(uploads, "pull-")
	if err != nil {
		writeErr(w, fmt.Errorf("create temp folder: %w", err))
		return
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			log.Printf("remove pull folder: %v", err)
		}
	}()
	name := downloadName(devicePath)
	local := filepath.Join(dir, name)
	ctx, cancel := context.WithTimeout(r.Context(), opTransferTimeout)
	defer cancel()
	if err := c.Pull(ctx, devicePath, local); err != nil {
		adbError(w, c, err)
		return
	}
	fi, err := os.Stat(local)
	if err != nil {
		writeError(w, http.StatusBadGateway, "the pulled file is missing: "+err.Error())
		return
	}
	if fi.IsDir() {
		writeError(w, http.StatusBadRequest, devicePath+" is a folder: only a file can be downloaded")
		return
	}
	if fi.Size() > opPullBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "the file is larger than 1 GiB")
		return
	}
	f, err := os.Open(local)
	if err != nil {
		writeErr(w, fmt.Errorf("open pulled file: %w", err))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// downloadName is the base of the device path with every character other than
// ASCII letters, digits, '.', '_' and '-' replaced by '_'. It is the name the
// browser saves the file under. It is never empty or made of dots only.
func downloadName(devicePath string) string {
	var b strings.Builder
	for _, r := range path.Base(devicePath) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := b.String()
	if strings.Trim(name, ".") == "" {
		return "download"
	}
	return name
}
