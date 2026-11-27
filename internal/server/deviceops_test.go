package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"droidyard/internal/adbctl"
)

// fakeCall is one adb call the fake saw.
type fakeCall struct {
	serial string
	args   []string
}

// fakeADB records every adb call. reply answers each call; a nil reply answers
// "Success".
type fakeADB struct {
	mu    sync.Mutex
	calls []fakeCall
	reply func(args []string) (string, error)
}

func (f *fakeADB) Run(ctx context.Context, serial string, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fakeCall{serial: serial, args: append([]string(nil), args...)})
	reply := f.reply
	f.mu.Unlock()
	if reply == nil {
		return "Success\n", nil
	}
	return reply(args)
}

// recorded returns a copy of the calls seen so far.
func (f *fakeADB) recorded() []fakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCall(nil), f.calls...)
}

// joined returns every recorded call as one line each, for substring checks.
func (f *fakeADB) joined() string {
	var lines []string
	for _, c := range f.recorded() {
		lines = append(lines, strings.Join(c.args, " "))
	}
	return strings.Join(lines, "\n")
}

// opsManager returns a Manager with a running device (d-run001, port 5554) and
// a stopped one (d-off001), and a fake adb behind them.
func opsManager(t *testing.T) (*Manager, *fakeADB) {
	t.Helper()
	m := newTestManager(t)
	fake := &fakeADB{}
	m.adbRunner = func(Device) adbctl.Runner { return fake }
	m.devices = []Device{
		{ID: "d-run001", Name: "pixel", State: DeviceRunning, Port: 5554},
		{ID: "d-off001", Name: "stopped", State: DeviceStopped},
	}
	return m, fake
}

// uploadsEmpty fails the test when the uploads folder still holds a file.
func uploadsEmpty(t *testing.T, m *Manager) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(m.root, "uploads"))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("read uploads folder: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("uploads folder holds %d entries, want none", len(entries))
	}
}

// formPart is one part of a test multipart body. A non-empty fileName makes it
// a file part.
type formPart struct {
	name, value, fileName string
}

// multipartForm builds a multipart body with the parts in the order given. It
// returns the body and its Content-Type.
func multipartForm(t *testing.T, parts ...formPart) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for _, p := range parts {
		if p.fileName != "" {
			fw, err := w.CreateFormFile(p.name, p.fileName)
			if err != nil {
				t.Fatalf("form file: %v", err)
			}
			if _, err := fw.Write([]byte(p.value)); err != nil {
				t.Fatalf("form file write: %v", err)
			}
			continue
		}
		if err := w.WriteField(p.name, p.value); err != nil {
			t.Fatalf("form field: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("form close: %v", err)
	}
	return buf.String(), w.FormDataContentType()
}

// errorText decodes the {"error":...} answer.
func errorText(t *testing.T, body []byte) string {
	t.Helper()
	var v map[string]string
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("decode error answer %q: %v", body, err)
	}
	return v["error"]
}

func TestDeviceOpsRoutesAreListed(t *testing.T) {
	m, _ := opsManager(t)
	want := []string{
		"GET /api/device/info", "POST /api/device/exec", "GET /api/device/packages",
		"POST /api/device/uninstall", "POST /api/device/start-app", "POST /api/device/force-stop",
		"POST /api/device/open-url", "POST /api/device/delete-file", "POST /api/device/install",
		"POST /api/device/push", "GET /api/device/pull",
	}
	listed := make(map[string]bool)
	for _, rt := range m.routeList() {
		listed[rt.pattern] = true
	}
	for _, p := range want {
		if !listed[p] {
			t.Errorf("%s is not in routeList", p)
		}
	}
}

func TestDeviceOpsUnknownDeviceIs404(t *testing.T) {
	m, fake := opsManager(t)
	rec := call(t, m, http.MethodGet, "/api/device/info?id=d-nope", "", nil)
	wantStatus(t, rec, http.StatusNotFound)
	if msg := errorText(t, rec.Body.Bytes()); msg == "" {
		t.Errorf("404 answer has no error text")
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/device/packages?id=d-nope", ""},
		{http.MethodPost, "/api/device/exec", `{"id":"d-nope","command":"id"}`},
		{http.MethodPost, "/api/device/uninstall", `{"id":"d-nope","package":"com.a.b"}`},
		{http.MethodPost, "/api/device/delete-file", `{"id":"d-nope","path":"/sdcard/a"}`},
	} {
		wantStatus(t, call(t, m, c.method, c.path, c.body, nil), http.StatusNotFound)
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for an unknown device", n)
	}
}

func TestDeviceOpsStoppedDeviceIs409(t *testing.T) {
	m, fake := opsManager(t)
	rec := call(t, m, http.MethodGet, "/api/device/info?id=d-off001", "", nil)
	wantStatus(t, rec, http.StatusConflict)
	if msg := errorText(t, rec.Body.Bytes()); msg != "device is not running" {
		t.Errorf("409 message %q, want %q", msg, "device is not running")
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/exec", `{"id":"d-off001","command":"id"}`, nil), http.StatusConflict)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/start-app", `{"id":"d-off001","package":"com.a.b"}`, nil), http.StatusConflict)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for a stopped device", n)
	}
}

func TestDeviceOpsInfoReadsTheDevice(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		switch args[0] {
		case "shell":
			switch args[1] {
			case "getprop":
				return "[ro.product.model]: [Pixel 6]\n[ro.build.version.release]: [15]\n" +
					"[ro.build.version.sdk]: [35]\n[ro.product.cpu.abi]: [arm64-v8a]\n" +
					"[ro.product.manufacturer]: [Google]\n[sys.boot_completed]: [1]\n", nil
			case "pm":
				return "package:com.google.android.gms\n", nil
			}
		}
		return "", nil
	}
	rec := call(t, m, http.MethodGet, "/api/device/info?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Device struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"device"`
		Info map[string]any `json:"info"`
	}
	decode(t, rec, &got)
	if got.Device.ID != "d-run001" || got.Device.Name != "pixel" || got.Device.State != "running" {
		t.Errorf("device: %+v", got.Device)
	}
	if got.Info["model"] != "Pixel 6" || got.Info["sdk"] != "35" || got.Info["abi"] != "arm64-v8a" {
		t.Errorf("info: %v", got.Info)
	}
	if got.Info["gms"] != true || got.Info["bootCompleted"] != true {
		t.Errorf("gms or bootCompleted not true: %v", got.Info)
	}
	if !strings.Contains(rec.Body.String(), `"owners":[]`) {
		t.Errorf("owners is not an empty list: %s", rec.Body.String())
	}
	if calls := fake.recorded(); len(calls) == 0 || calls[0].serial != "emulator-5554" {
		t.Errorf("adb serial: %+v, want emulator-5554", calls)
	}
}

func TestDeviceOpsExecReturnsOutputAndExitCode(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "hello\n__DY_EXIT__3", nil
	}
	rec := call(t, m, http.MethodPost, "/api/device/exec", `{"id":"d-run001","command":"echo hello; exit 3"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Output     string `json:"output"`
		ExitCode   int    `json:"exitCode"`
		TimedOut   bool   `json:"timedOut"`
		Truncated  bool   `json:"truncated"`
		DurationMs int64  `json:"durationMs"`
	}
	decode(t, rec, &got)
	if got.Output != "hello\n" || got.ExitCode != 3 || got.TimedOut || got.Truncated {
		t.Errorf("exec answer: %+v", got)
	}
	calls := fake.recorded()
	// adbctl wraps the command in a subshell so that `exit N` still reaches the marker.
	const wantArg = "(\necho hello; exit 3\n)\necho __DY_EXIT__$?"
	if len(calls) != 1 || calls[0].args[0] != "shell" || len(calls[0].args) != 2 || calls[0].args[1] != wantArg {
		t.Errorf("adb calls: %+v, want shell argument %q", calls, wantArg)
	}
}

func TestDeviceOpsExecRejectsBadInput(t *testing.T) {
	m, fake := opsManager(t)
	for name, body := range map[string]string{
		"timeout above 1800":  `{"id":"d-run001","command":"id","timeoutSec":1801}`,
		"negative timeout":    `{"id":"d-run001","command":"id","timeoutSec":-5}`,
		"blank command":       `{"id":"d-run001","command":"   "}`,
		"command over 64 KiB": `{"id":"d-run001","command":"` + strings.Repeat("a", 65<<10) + `"}`,
		"missing id":          `{"command":"id"}`,
	} {
		rec := call(t, m, http.MethodPost, "/api/device/exec", body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (body %q)", name, rec.Code, rec.Body.String())
		}
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused exec requests", n)
	}
}

func TestDeviceOpsExecBodyIsCapped(t *testing.T) {
	m, fake := opsManager(t)
	body := `{"id":"d-run001","command":"` + strings.Repeat("a", 90<<10) + `"}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/exec", body, nil), http.StatusRequestEntityTooLarge)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for an oversize body", n)
	}
}

func TestDeviceOpsExecLogsOnlyTheCommandStart(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "OUTPUTMARK\n__DY_EXIT__0", nil
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	command := strings.Repeat("x", 150) + "SECRETTAIL"
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/exec", `{"id":"d-run001","command":"`+command+`"}`, nil), http.StatusOK)
	logged := buf.String()
	if !strings.Contains(logged, "pixel") || !strings.Contains(logged, strings.Repeat("x", 100)) {
		t.Errorf("log line lacks the device name or the command start: %q", logged)
	}
	if strings.Contains(logged, strings.Repeat("x", 101)) || strings.Contains(logged, "SECRETTAIL") {
		t.Errorf("log line has more than 100 characters of the command: %q", logged)
	}
	if strings.Contains(logged, "OUTPUTMARK") {
		t.Errorf("log line has the output: %q", logged)
	}
}

func TestDeviceOpsPackagesListSortedAndThirdParty(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "package:com.b.two\npackage:com.a.one\npackage:com.a.one\n", nil
	}
	rec := call(t, m, http.MethodGet, "/api/device/packages?id=d-run001&thirdParty=1", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Packages []string `json:"packages"`
	}
	decode(t, rec, &got)
	if strings.Join(got.Packages, ",") != "com.a.one,com.b.two" {
		t.Errorf("packages: %v", got.Packages)
	}
	if !strings.Contains(fake.joined(), "-3") {
		t.Errorf("thirdParty=1 did not pass -3: %s", fake.joined())
	}
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/packages?id=d-run001&thirdParty=yes", "", nil), http.StatusBadRequest)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/packages", "", nil), http.StatusBadRequest)

	fake.reply = func(args []string) (string, error) { return "", nil }
	rec = call(t, m, http.MethodGet, "/api/device/packages?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"packages":[]`) {
		t.Errorf("no packages is not an empty list: %s", rec.Body.String())
	}
}

func TestDeviceOpsAppRoutesRunTheRightCommand(t *testing.T) {
	cases := []struct {
		name, path, body, want string
	}{
		{"uninstall", "/api/device/uninstall", `{"id":"d-run001","package":"com.a.app"}`, "uninstall com.a.app"},
		{"start-app", "/api/device/start-app", `{"id":"d-run001","package":"com.a.app"}`, "monkey -p 'com.a.app'"},
		{"force-stop", "/api/device/force-stop", `{"id":"d-run001","package":"com.a.app"}`, "am force-stop 'com.a.app'"},
		{"open-url", "/api/device/open-url", `{"id":"d-run001","url":"https://example.com/a"}`, "-d 'https://example.com/a'"},
		{"delete-file", "/api/device/delete-file", `{"id":"d-run001","path":"/sdcard/Download/a.txt"}`, "rm -f '/sdcard/Download/a.txt'"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, fake := opsManager(t)
			wantStatus(t, call(t, m, http.MethodPost, c.path, c.body, nil), http.StatusOK)
			if got := fake.joined(); !strings.Contains(got, c.want) {
				t.Errorf("adb calls %q do not contain %q", got, c.want)
			}
		})
	}
}

func TestDeviceOpsAppRoutesRefuseBadInput(t *testing.T) {
	m, fake := opsManager(t)
	for _, c := range []struct{ path, body string }{
		{"/api/device/uninstall", `{"id":"d-run001","package":"bad;rm -rf"}`},
		{"/api/device/start-app", `{"id":"d-run001","package":""}`},
		{"/api/device/force-stop", `{"id":"d-run001"}`},
		{"/api/device/open-url", `{"id":"d-run001","url":"file:///etc/passwd"}`},
		{"/api/device/delete-file", `{"id":"d-run001","path":"/data/local/x"}`},
		{"/api/device/delete-file", `{"id":"d-run001","path":"/sdcard/Download/"}`},
		{"/api/device/uninstall", `{"command":"x"}`},
	} {
		rec := call(t, m, http.MethodPost, c.path, c.body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s %s: status %d, want 400 (body %q)", c.path, c.body, rec.Code, rec.Body.String())
		}
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused requests", n)
	}
}

func TestDeviceOpsFailedAdbIs502(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "Failure [DELETE_FAILED_INTERNAL_ERROR]\n", nil
	}
	rec := call(t, m, http.MethodPost, "/api/device/uninstall", `{"id":"d-run001","package":"com.a.app"}`, nil)
	wantStatus(t, rec, http.StatusBadGateway)
	if msg := errorText(t, rec.Body.Bytes()); !strings.Contains(msg, "DELETE_FAILED") {
		t.Errorf("502 message does not carry adb's output: %q", msg)
	}
}

func TestDeviceOpsInstallStreamsTheAPKAndRemovesIt(t *testing.T) {
	m, fake := opsManager(t)
	var seen string
	var seenPath string
	var seenMode os.FileMode
	fake.reply = func(args []string) (string, error) {
		if args[0] != "install" {
			return "", nil
		}
		seenPath = args[len(args)-1]
		b, err := os.ReadFile(seenPath)
		if err != nil {
			return "", err
		}
		seen = string(b)
		if fi, err := os.Stat(seenPath); err == nil {
			seenMode = fi.Mode().Perm()
		}
		return "Success\n", nil
	}
	body, ct := multipartForm(t,
		formPart{name: "id", value: "d-run001"},
		formPart{name: "file", value: "APKBYTES", fileName: "my app.apk"},
	)
	rec := call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct})
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	}
	decode(t, rec, &got)
	if !got.OK || !strings.Contains(got.Output, "Success") {
		t.Errorf("install answer: %+v", got)
	}
	if seen != "APKBYTES" {
		t.Errorf("adb read %q, want the uploaded bytes", seen)
	}
	if filepath.Dir(seenPath) != filepath.Join(m.root, "uploads") || filepath.Base(seenPath) == "my app.apk" {
		t.Errorf("install path %q: want a new temp file in the uploads folder", seenPath)
	}
	if !strings.HasSuffix(seenPath, ".apk") {
		t.Errorf("temp file %q does not end in .apk", seenPath)
	}
	if seenMode != 0o600 {
		t.Errorf("temp file mode %o, want 0600", seenMode)
	}
	if calls := fake.recorded(); len(calls) == 0 || calls[0].serial != "emulator-5554" {
		t.Errorf("adb serial: %+v", calls)
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsInstallRejectsNonAPK(t *testing.T) {
	m, fake := opsManager(t)
	body, ct := multipartForm(t,
		formPart{name: "id", value: "d-run001"},
		formPart{name: "file", value: "not an apk", fileName: "notes.txt"},
	)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct}), http.StatusBadRequest)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for a non-APK", n)
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsInstallFailureRemovesTheTempFile(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "Failure [INSTALL_FAILED_OLDER_SDK]\n", nil
	}
	body, ct := multipartForm(t,
		formPart{name: "id", value: "d-run001"},
		formPart{name: "file", value: "APK", fileName: "app.apk"},
	)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct}), http.StatusBadGateway)
	uploadsEmpty(t, m)
}

func TestDeviceOpsUploadsNeedTheDeviceBeforeTheFile(t *testing.T) {
	m, fake := opsManager(t)
	cases := map[string]string{"d-nope": "404", "d-off001": "409"}
	for id, want := range cases {
		body, ct := multipartForm(t,
			formPart{name: "id", value: id},
			formPart{name: "file", value: "APK", fileName: "app.apk"},
		)
		rec := call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct})
		if got := rec.Code; (want == "404" && got != 404) || (want == "409" && got != 409) {
			t.Errorf("%s: status %d, want %s", id, got, want)
		}
	}
	body, ct := multipartForm(t,
		formPart{name: "file", value: "APK", fileName: "app.apk"},
		formPart{name: "id", value: "d-run001"},
	)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/install", body, map[string]string{"Content-Type": ct}), http.StatusBadRequest)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times before the device check passed", n)
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsUploadNeedsMultipart(t *testing.T) {
	m, _ := opsManager(t)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/install", `{"id":"d-run001"}`, map[string]string{"Content-Type": "application/json"}), http.StatusBadRequest)
	uploadsEmpty(t, m)
}

func TestDeviceOpsPushSendsTheFileAndRemovesIt(t *testing.T) {
	m, fake := opsManager(t)
	var seen string
	fake.reply = func(args []string) (string, error) {
		if args[0] == "push" {
			b, err := os.ReadFile(args[1])
			if err != nil {
				return "", err
			}
			seen = string(b)
		}
		return "", nil
	}
	body, ct := multipartForm(t,
		formPart{name: "id", value: "d-run001"},
		formPart{name: "file", value: "PUSHED", fileName: "data.bin"},
		formPart{name: "devicePath", value: "/sdcard/Download/data.bin"},
	)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/push", body, map[string]string{"Content-Type": ct}), http.StatusOK)
	if seen != "PUSHED" {
		t.Errorf("adb push read %q, want the uploaded bytes", seen)
	}
	if got := fake.joined(); !strings.Contains(got, "push ") || !strings.HasSuffix(got, " /sdcard/Download/data.bin") {
		t.Errorf("push call: %q", got)
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsPushRefusesPathOutsideTheAllowedFolders(t *testing.T) {
	m, fake := opsManager(t)
	body, ct := multipartForm(t,
		formPart{name: "id", value: "d-run001"},
		formPart{name: "file", value: "PUSHED", fileName: "data.bin"},
		formPart{name: "devicePath", value: "/data/local/x.bin"},
	)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/push", body, map[string]string{"Content-Type": ct}), http.StatusBadRequest)
	if strings.Contains(fake.joined(), "push") {
		t.Errorf("adb push ran for a refused path: %s", fake.joined())
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsPullStreamsTheFileAndRemovesIt(t *testing.T) {
	m, fake := opsManager(t)
	var pulledTo string
	fake.reply = func(args []string) (string, error) {
		if args[0] == "pull" {
			pulledTo = args[2]
			return "1 file pulled", os.WriteFile(args[2], []byte("PULLED BYTES"), 0o600)
		}
		return "", nil
	}
	q := url.Values{"id": {"d-run001"}, "path": {"/sdcard/Download/my file (1).txt"}}
	rec := call(t, m, http.MethodGet, "/api/device/pull?"+q.Encode(), "", nil)
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != "PULLED BYTES" {
		t.Errorf("body %q, want the pulled bytes", rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="my_file__1_.txt"` {
		t.Errorf("Content-Disposition %q", got)
	}
	if filepath.Dir(filepath.Dir(pulledTo)) != filepath.Join(m.root, "uploads") {
		t.Errorf("pull target %q is not under the uploads folder", pulledTo)
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsPullRefusesPathOutsideTheAllowedFolders(t *testing.T) {
	m, fake := opsManager(t)
	q := url.Values{"id": {"d-run001"}, "path": {"/data/app/com.a/base.apk"}}
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/pull?"+q.Encode(), "", nil), http.StatusBadRequest)
	if strings.Contains(fake.joined(), "pull") {
		t.Errorf("adb pull ran for a refused path: %s", fake.joined())
	}
	uploadsEmpty(t, m)
}

func TestDeviceOpsPullFailureRemovesTheTempFile(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		return "", os.ErrNotExist
	}
	q := url.Values{"id": {"d-run001"}, "path": {"/sdcard/Download/missing.txt"}}
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/pull?"+q.Encode(), "", nil), http.StatusBadGateway)
	uploadsEmpty(t, m)
}

func TestDeviceOpsPullNeedsAnID(t *testing.T) {
	m, _ := opsManager(t)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/pull?path=/sdcard/a.txt", "", nil), http.StatusBadRequest)
}

func TestDeviceOpsDownloadNameIsSafe(t *testing.T) {
	cases := map[string]string{
		"/sdcard/Download/a.txt":   "a.txt",
		"/sdcard/my file (1).txt":  "my_file__1_.txt",
		"/sdcard/Download/":        "Download",
		"/sdcard/..":               "download",
		"/sdcard/a;rm -rf/b-c_d.x": "b-c_d.x",
	}
	for in, want := range cases {
		if got := downloadName(in); got != want {
			t.Errorf("downloadName(%q) = %q, want %q", in, got, want)
		}
	}
}
