package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// imageBytes returns size bytes that start with sig.
func imageBytes(sig []byte, size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = 0x5a
	}
	copy(b, sig)
	return b
}

// enrollUpload posts one enrollment image: the id field, then the file part.
func enrollUpload(t *testing.T, m *Manager, id, fileName string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	body, ct := multipartForm(t,
		formPart{name: "id", value: id},
		formPart{name: "file", fileName: fileName, value: string(content)})
	return call(t, m, http.MethodPost, "/api/device/enroll-qr", body, map[string]string{"Content-Type": ct})
}

// enrollFiles lists the names in the enroll folder. A missing folder is empty.
func enrollFiles(t *testing.T, m *Manager) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(m.root, enrollDirName))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// wantEnrollFiles fails unless the enroll folder holds exactly the named files.
func wantEnrollFiles(t *testing.T, m *Manager, want ...string) {
	t.Helper()
	got := enrollFiles(t, m)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("enroll folder holds %v, want %v", got, want)
	}
}

// enrollContent reads the stored image of a device with the given extension.
func enrollContent(t *testing.T, m *Manager, id, ext string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(m.root, enrollDirName, id+ext))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEnrollQRRoutesAreListed(t *testing.T) {
	m := newTestManager(t)
	listed := map[string]bool{}
	for _, r := range m.routeList() {
		listed[r.pattern] = true
	}
	for _, p := range []string{"POST /api/device/enroll-qr", "POST /api/device/enroll-qr/clear"} {
		if !listed[p] {
			t.Errorf("route %q is not in routeList", p)
		}
	}
}

func TestEnrollQRStoresPNGWithOwnerOnlyMode(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-png")
	content := imageBytes(pngSig, 1024)
	// The client's name says .jpg. The content is a PNG, so the file is a .png.
	rec := enrollUpload(t, m, d.ID, "qr.jpg", content)
	wantStatus(t, rec, http.StatusOK)
	var ans enrollAnswer
	decode(t, rec, &ans)
	if !ans.OK || ans.Message != enrollSaved {
		t.Fatalf("answer = %+v, want ok with %q", ans, enrollSaved)
	}
	wantEnrollFiles(t, m, d.ID+".png")
	if got := enrollContent(t, m, d.ID, ".png"); !bytes.Equal(got, content) {
		t.Fatal("stored PNG differs from the upload")
	}
	path := filepath.Join(m.root, enrollDirName, d.ID+".png")
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("image mode: %v %v, want 0600", fi, err)
	}
	if fi, err := os.Stat(filepath.Join(m.root, enrollDirName)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("enroll folder mode: %v %v, want 0700", fi, err)
	}
}

func TestEnrollQRStoresJPEG(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-jpeg")
	content := imageBytes(jpegSig, 2048)
	// The client's name says .png. The content is a JPEG, so the file is a .jpg.
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", content), http.StatusOK)
	wantEnrollFiles(t, m, d.ID+".jpg")
	if got := enrollContent(t, m, d.ID, ".jpg"); !bytes.Equal(got, content) {
		t.Fatal("stored JPEG differs from the upload")
	}
	if fi, err := os.Stat(filepath.Join(m.root, enrollDirName, d.ID+".jpg")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("image mode: %v %v, want 0600", fi, err)
	}
}

func TestEnrollQRReplaceRemovesTheOtherExtension(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-swap")
	png := imageBytes(pngSig, 1024)
	jpg := imageBytes(jpegSig, 2048)
	wantStatus(t, enrollUpload(t, m, d.ID, "a.png", png), http.StatusOK)
	wantStatus(t, enrollUpload(t, m, d.ID, "b.jpg", jpg), http.StatusOK)
	wantEnrollFiles(t, m, d.ID+".jpg")
	if got := enrollContent(t, m, d.ID, ".jpg"); !bytes.Equal(got, jpg) {
		t.Fatal("JPEG replacement not stored")
	}
	wantStatus(t, enrollUpload(t, m, d.ID, "c.png", png), http.StatusOK)
	wantEnrollFiles(t, m, d.ID+".png")
	if got := enrollContent(t, m, d.ID, ".png"); !bytes.Equal(got, png) {
		t.Fatal("PNG replacement not stored")
	}
}

func TestEnrollQRRejectsWrongSignature(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-bad")
	cases := map[string][]byte{
		"text":            []byte("this is not an image"),
		"gif":             []byte("GIF89a\x01\x00\x01\x00"),
		"short png start": []byte("\x89PNG"),
		"empty":           {},
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			rec := enrollUpload(t, m, d.ID, "qr.png", content)
			wantStatus(t, rec, http.StatusBadRequest)
			if !strings.Contains(errorText(t, rec.Body.Bytes()), "PNG or JPEG") {
				t.Fatalf("error %q does not name the allowed types", rec.Body.String())
			}
		})
	}
	// Nothing was written: no image and no temp file.
	wantEnrollFiles(t, m)
}

func TestEnrollQRFailedUploadKeepsTheOldImage(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-keep")
	good := imageBytes(pngSig, 512)
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", good), http.StatusOK)
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", []byte("junk")), http.StatusBadRequest)
	wantEnrollFiles(t, m, d.ID+".png")
	if got := enrollContent(t, m, d.ID, ".png"); !bytes.Equal(got, good) {
		t.Fatal("a rejected upload changed the stored image")
	}
}

func TestEnrollQRSizeLimitIs2MiB(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-size")
	exact := imageBytes(pngSig, enrollQRMax)
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", exact), http.StatusOK)
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", imageBytes(pngSig, enrollQRMax+1)), http.StatusRequestEntityTooLarge)
	// The oversize upload left the earlier image in place and no temp file.
	wantEnrollFiles(t, m, d.ID+".png")
	if got := enrollContent(t, m, d.ID, ".png"); !bytes.Equal(got, exact) {
		t.Fatal("an oversize upload changed the stored image")
	}
}

func TestEnrollQRNeedsKnownDeviceIDBeforeFile(t *testing.T) {
	m, _ := newTestServer(t)
	wantStatus(t, enrollUpload(t, m, "d-nope01", "qr.png", imageBytes(pngSig, 64)), http.StatusNotFound)
	wantEnrollFiles(t, m)

	d := createViaAPI(t, m, "qr-order")
	body, ct := multipartForm(t,
		formPart{name: "file", fileName: "qr.png", value: string(imageBytes(pngSig, 64))},
		formPart{name: "id", value: d.ID})
	rec := call(t, m, http.MethodPost, "/api/device/enroll-qr", body, map[string]string{"Content-Type": ct})
	wantStatus(t, rec, http.StatusBadRequest)

	body, ct = multipartForm(t, formPart{name: "id", value: d.ID})
	rec = call(t, m, http.MethodPost, "/api/device/enroll-qr", body, map[string]string{"Content-Type": ct})
	wantStatus(t, rec, http.StatusBadRequest)
	wantEnrollFiles(t, m)
}

func TestEnrollQRNeedsMultipart(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-json")
	rec := call(t, m, http.MethodPost, "/api/device/enroll-qr", `{"id":"`+d.ID+`"}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
}

func TestEnrollQRClear(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-clear")
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", imageBytes(pngSig, 64)), http.StatusOK)

	rec := postID(t, m, "/api/device/enroll-qr/clear", d.ID)
	wantStatus(t, rec, http.StatusOK)
	var ans enrollAnswer
	decode(t, rec, &ans)
	if !ans.OK || ans.Message != enrollRemoved {
		t.Fatalf("clear answer = %+v", ans)
	}
	wantEnrollFiles(t, m)

	// Clearing a device with no image is not an error.
	wantStatus(t, postID(t, m, "/api/device/enroll-qr/clear", d.ID), http.StatusOK)
	wantStatus(t, postID(t, m, "/api/device/enroll-qr/clear", "d-nope01"), http.StatusNotFound)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/enroll-qr/clear", `{}`, nil), http.StatusBadRequest)
}

// listedFlags decodes the device list as the UI would: the id and enrollQR of
// each device, from the JSON that deviceViews produces.
func listedFlags(t *testing.T, m *Manager) map[string]bool {
	t.Helper()
	m.mu.Lock()
	devs := append([]Device{}, m.devices...)
	m.mu.Unlock()
	raw, err := json.Marshal(map[string]any{"devices": m.deviceViews(devs, nil)})
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Devices []struct {
			ID       string `json:"id"`
			EnrollQR *bool  `json:"enrollQR"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	flags := map[string]bool{}
	for _, d := range out.Devices {
		if d.EnrollQR == nil {
			t.Fatalf("device %s has no enrollQR key in %s", d.ID, raw)
		}
		flags[d.ID] = *d.EnrollQR
	}
	return flags
}

func TestEnrollQRDeviceListFlag(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-flag")
	other := createViaAPI(t, m, "qr-flag-2")
	if f := listedFlags(t, m); f[d.ID] || f[other.ID] {
		t.Fatalf("flags before any upload = %v, want false", f)
	}
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", imageBytes(pngSig, 64)), http.StatusOK)
	if f := listedFlags(t, m); !f[d.ID] || f[other.ID] {
		t.Fatalf("flags after upload = %v, want only %s", f, d.ID)
	}
	wantStatus(t, postID(t, m, "/api/device/enroll-qr/clear", d.ID), http.StatusOK)
	if f := listedFlags(t, m); f[d.ID] {
		t.Fatalf("flag after clear = %v, want false", f)
	}
}

// TestEnrollQRDeviceListOverHTTP checks the route itself: GET /api/devices
// carries enrollQR for every device, true with an image and false without.
func TestEnrollQRDeviceListOverHTTP(t *testing.T) {
	m, _ := newTestServer(t)
	withQR := createViaAPI(t, m, "http-qr")
	plain := createViaAPI(t, m, "http-plain")
	wantStatus(t, enrollUpload(t, m, withQR.ID, "qr.png", imageBytes(pngSig, 64)), http.StatusOK)

	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Devices []struct {
			ID       string `json:"id"`
			EnrollQR *bool  `json:"enrollQR"`
		} `json:"devices"`
	}
	decode(t, rec, &out)
	if len(out.Devices) != 2 {
		t.Fatalf("got %d devices, want 2: %s", len(out.Devices), rec.Body.String())
	}
	flags := map[string]bool{}
	for _, d := range out.Devices {
		if d.EnrollQR == nil {
			t.Fatalf("device %s has no enrollQR key in %s", d.ID, rec.Body.String())
		}
		flags[d.ID] = *d.EnrollQR
	}
	if !flags[withQR.ID] {
		t.Fatalf("device with an image: enrollQR = false, want true: %s", rec.Body.String())
	}
	if flags[plain.ID] {
		t.Fatalf("device without an image: enrollQR = true, want false: %s", rec.Body.String())
	}
}

func TestEnrollQRFlagIsNotSaved(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-state")
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", imageBytes(pngSig, 64)), http.StatusOK)
	state, err := os.ReadFile(filepath.Join(m.root, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(state), "enrollQR") {
		t.Fatalf("state.json holds the enrollQR flag: %s", state)
	}
}

func TestEnrollQRLaunchPassesThePoster(t *testing.T) {
	m, ctl := newTestServer(t)
	withQR := createViaAPI(t, m, "withqr")
	plain := createViaAPI(t, m, "plain")
	wantStatus(t, enrollUpload(t, m, withQR.ID, "qr.png", imageBytes(pngSig, 512)), http.StatusOK)
	poster := filepath.Join(m.root, enrollDirName, withQR.ID+".png")

	runViaAPI(t, m, withQR.ID)
	waitFor(t, m, withQR.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	runViaAPI(t, m, plain.ID)
	waitFor(t, m, plain.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	b, err := os.ReadFile(filepath.Join(ctl, "emulator.args"))
	if err != nil {
		t.Fatal(err)
	}
	var sawQR, sawPlain bool
	for _, line := range strings.Split(string(b), "\n") {
		switch {
		case strings.Contains(line, "-avd withqr "):
			sawQR = true
			if !strings.Contains(line, "-camera-back virtualscene -virtualscene-poster wall="+poster) {
				t.Errorf("start with a QR image: %q lacks the poster", line)
			}
		case strings.Contains(line, "-avd plain "):
			sawPlain = true
			if strings.Contains(line, "virtualscene") {
				t.Errorf("start without a QR image: %q has a poster", line)
			}
		}
	}
	if !sawQR || !sawPlain {
		t.Fatalf("emulator.args lacks a start (qr %v, plain %v): %s", sawQR, sawPlain, b)
	}
}

func TestEnrollQRDeleteDeviceRemovesImage(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "qr-gone")
	wantStatus(t, enrollUpload(t, m, d.ID, "qr.png", imageBytes(pngSig, 64)), http.StatusOK)
	wantStatus(t, postID(t, m, "/api/device/delete", d.ID), http.StatusOK)
	wantEnrollFiles(t, m)
}
