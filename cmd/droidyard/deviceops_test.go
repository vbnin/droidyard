package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// The device operation commands are tested against a server that records each
// request with its query and body, so the tests can check what was sent.

const testID = "d-aaaaaa"

// opsRoute answers one request. body is the request body.
type opsRoute func(w http.ResponseWriter, r *http.Request, body []byte)

// rec is one request the ops server received.
type rec struct {
	Method, Path, Query, ContentType string
	Body                             []byte
}

// opsServer answers from a route table keyed "METHOD /path" and records every request.
type opsServer struct {
	URL  string
	mu   sync.Mutex
	reqs []rec
}

func newOpsServer(t *testing.T, routes map[string]opsRoute) *opsServer {
	t.Helper()
	s := &opsServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.reqs = append(s.reqs, rec{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Content-Type"), body})
		s.mu.Unlock()
		h, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			writeTestJSON(w, http.StatusNotFound, map[string]string{"error": "no test route for " + r.Method + " " + r.URL.Path})
			return
		}
		h(w, r, body)
	}))
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// sent returns the requests made to key ("METHOD /path").
func (s *opsServer) sent(key string) []rec {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []rec
	for _, r := range s.reqs {
		if r.Method+" "+r.Path == key {
			out = append(out, r)
		}
	}
	return out
}

// total returns the number of requests of any kind.
func (s *opsServer) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.reqs)
}

// answer replies 200 with a JSON body.
func answer(v any) opsRoute {
	return func(w http.ResponseWriter, _ *http.Request, _ []byte) {
		writeTestJSON(w, http.StatusOK, v)
	}
}

// opsRoutes adds the device list, which every command reads first, to extra.
func opsRoutes(extra map[string]opsRoute) map[string]opsRoute {
	m := map[string]opsRoute{
		"GET /api/devices": answer(map[string]any{"devices": []map[string]any{
			{"id": testID, "name": "pixel", "state": "running"},
		}}),
	}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

// jsonBodyOf decodes the last JSON body sent to key.
func jsonBodyOf(t *testing.T, s *opsServer, key string) map[string]any {
	t.Helper()
	reqs := s.sent(key)
	if len(reqs) == 0 {
		t.Fatalf("no request to %s", key)
	}
	var m map[string]any
	if err := json.Unmarshal(reqs[len(reqs)-1].Body, &m); err != nil {
		t.Fatalf("body of %s is not JSON: %v (%q)", key, err, reqs[len(reqs)-1].Body)
	}
	return m
}

// formParts reads a multipart/form-data body into its parts, in order.
type formPartRead struct {
	name, filename string
	data           []byte
}

func formPartsOf(t *testing.T, r rec) []formPartRead {
	t.Helper()
	mt, params, err := mime.ParseMediaType(r.ContentType)
	if err != nil || mt != "multipart/form-data" {
		t.Fatalf("content type %q is not multipart/form-data: %v", r.ContentType, err)
	}
	mr := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
	var parts []formPartRead
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return parts
		}
		if err != nil {
			t.Fatalf("reading multipart body: %v", err)
		}
		data, err := io.ReadAll(p)
		if err != nil {
			t.Fatalf("reading part %s: %v", p.FormName(), err)
		}
		parts = append(parts, formPartRead{name: p.FormName(), filename: p.FileName(), data: data})
	}
}

func TestExecSendsCommandAndPropagatesExitCode(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/exec": answer(map[string]any{"output": "hi\n", "exitCode": 3}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "exec", "pixel", "--", "sh", "-c", "echo a b")
	expectCode(t, code, 3, errOut)
	if out != "hi\n" {
		t.Errorf("stdout = %q, want the remote output", out)
	}
	body := jsonBodyOf(t, s, "POST /api/device/exec")
	if body["id"] != testID || body["command"] != "sh -c 'echo a b'" || body["timeoutSec"] != float64(120) {
		t.Errorf("exec body = %v", body)
	}
}

func TestExecExitCodeCapsTimeoutsAndTruncation(t *testing.T) {
	cases := []struct {
		name    string
		reply   map[string]any
		code    int
		errPart string
	}{
		{"zero", map[string]any{"exitCode": 0}, 0, ""},
		{"three", map[string]any{"exitCode": 3}, 3, ""},
		{"capped", map[string]any{"exitCode": 200}, 125, ""},
		{"timed out", map[string]any{"exitCode": -1, "timedOut": true}, 124, "stopped after 120 s"},
		{"truncated", map[string]any{"exitCode": 0, "truncated": true, "output": "x"}, 0, "cut off"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newOpsServer(t, opsRoutes(map[string]opsRoute{
				"POST /api/device/exec": answer(c.reply),
			}))
			code, _, errOut := runCLI(t, "", "--addr", s.URL, "exec", "pixel", "--", "true")
			expectCode(t, code, c.code, errOut)
			if c.errPart != "" && !strings.Contains(errOut, c.errPart) {
				t.Errorf("stderr = %q, want it to contain %q", errOut, c.errPart)
			}
		})
	}
}

func TestExecNeedsDashDashAndValidTimeout(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/exec": answer(map[string]any{"exitCode": 0}),
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "exec", "pixel", "getprop")
	expectCode(t, code, 2, errOut)
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "exec", "pixel", "--timeout", "9999", "--", "true")
	expectCode(t, code, 2, errOut)
	if n := s.total(); n != 0 {
		t.Errorf("refused exec sent %d requests", n)
	}
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "exec", "pixel", "--timeout", "300", "--", "true")
	expectCode(t, code, 0, errOut)
	if got := jsonBodyOf(t, s, "POST /api/device/exec")["timeoutSec"]; got != float64(300) {
		t.Errorf("timeoutSec = %v, want 300", got)
	}
}

func TestExecOneWordIsSentVerbatim(t *testing.T) {
	// One quoted argument is already a shell command line, so it must reach the
	// device unchanged. Quoting it would turn it into a single program name.
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/exec": answer(map[string]any{"output": "", "exitCode": 0}),
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "exec", "pixel", "--", "echo hi; id | cat")
	expectCode(t, code, 0, errOut)
	if got := jsonBodyOf(t, s, "POST /api/device/exec")["command"]; got != "echo hi; id | cat" {
		t.Errorf("command = %q, want the one argument verbatim", got)
	}
}

func TestExecSeveralWordsAreStillQuoted(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/exec": answer(map[string]any{"output": "", "exitCode": 0}),
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "exec", "pixel", "--", "ls", "/sdcard/My Files")
	expectCode(t, code, 0, errOut)
	if got := jsonBodyOf(t, s, "POST /api/device/exec")["command"]; got != "ls '/sdcard/My Files'" {
		t.Errorf("command = %q, want each word quoted", got)
	}
}

func TestInstallUploadsAPKAsMultipartWithIDFirst(t *testing.T) {
	dir := t.TempDir()
	apk := filepath.Join(dir, "app.apk")
	content := []byte("PK\x03\x04 fake apk bytes")
	if err := os.WriteFile(apk, content, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/install": answer(map[string]any{"ok": true, "output": "Success"}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "install", "pixel", apk)
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Installed app.apk on pixel") || !strings.Contains(out, "Success") {
		t.Errorf("stdout = %q", out)
	}
	reqs := s.sent("POST /api/device/install")
	if len(reqs) != 1 {
		t.Fatalf("install requests = %d, want 1", len(reqs))
	}
	parts := formPartsOf(t, reqs[0])
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2 (id, file)", len(parts))
	}
	if parts[0].name != "id" || string(parts[0].data) != testID {
		t.Errorf("first part = %q %q, want id %s", parts[0].name, parts[0].data, testID)
	}
	if parts[1].name != "file" || parts[1].filename != "app.apk" || !bytes.Equal(parts[1].data, content) {
		t.Errorf("file part = %q %q (%d bytes)", parts[1].name, parts[1].filename, len(parts[1].data))
	}
}

func TestInstallAndPushRefuseBadLocalFiles(t *testing.T) {
	dir := t.TempDir()
	txt := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txt, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newOpsServer(t, opsRoutes(nil))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "install", "pixel", txt)
	expectCode(t, code, 2, errOut)
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "install", "pixel", filepath.Join(dir, "missing.apk"))
	expectCode(t, code, 1, errOut)
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "push", "pixel", dir, "/sdcard/x")
	expectCode(t, code, 2, errOut)
	if n := s.total(); n != 0 {
		t.Errorf("refused commands sent %d requests", n)
	}
}

func TestPushSendsDevicePathAfterTheFile(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(local, []byte("from the Mac"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/push": answer(map[string]any{"ok": true}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "push", "pixel", local, "/sdcard/Download/note.txt")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Pushed note.txt to /sdcard/Download/note.txt on pixel") {
		t.Errorf("stdout = %q", out)
	}
	parts := formPartsOf(t, s.sent("POST /api/device/push")[0])
	if len(parts) != 3 || parts[0].name != "id" || parts[1].name != "file" || parts[2].name != "devicePath" {
		t.Fatalf("parts out of order: %+v", parts)
	}
	if string(parts[2].data) != "/sdcard/Download/note.txt" || string(parts[1].data) != "from the Mac" {
		t.Errorf("devicePath or file wrong: %q / %q", parts[2].data, parts[1].data)
	}
}

func TestSimpleDeviceActionsSendTheirFields(t *testing.T) {
	cases := []struct {
		args  []string
		route string
		field string
		value string
	}{
		{[]string{"uninstall", "pixel", "com.example.app"}, "/api/device/uninstall", "package", "com.example.app"},
		{[]string{"start-app", "pixel", "com.example.app"}, "/api/device/start-app", "package", "com.example.app"},
		{[]string{"open-url", "pixel", "https://example.com"}, "/api/device/open-url", "url", "https://example.com"},
	}
	for _, c := range cases {
		t.Run(c.args[0], func(t *testing.T) {
			s := newOpsServer(t, opsRoutes(map[string]opsRoute{
				"POST " + c.route: answer(map[string]any{"ok": true}),
			}))
			code, _, errOut := runCLI(t, "", append([]string{"--addr", s.URL}, c.args...)...)
			expectCode(t, code, 0, errOut)
			body := jsonBodyOf(t, s, "POST "+c.route)
			if body["id"] != testID || body[c.field] != c.value {
				t.Errorf("body = %v", body)
			}
		})
	}
}

func TestPackagesFilterIsThirdPartyUnlessAll(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/device/packages": answer(map[string]any{"packages": []string{"com.a.one", "com.b.two"}}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "packages", "pixel")
	expectCode(t, code, 0, errOut)
	if out != "com.a.one\ncom.b.two\n" {
		t.Errorf("stdout = %q", out)
	}
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "packages", "pixel", "--all")
	expectCode(t, code, 0, errOut)

	reqs := s.sent("GET /api/device/packages")
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	q0, _ := url.ParseQuery(reqs[0].Query)
	q1, _ := url.ParseQuery(reqs[1].Query)
	if q0.Get("thirdParty") != "1" || q1.Get("thirdParty") != "0" || q0.Get("id") != testID {
		t.Errorf("queries = %q and %q", reqs[0].Query, reqs[1].Query)
	}
}

func TestInfoShowsDetailsAndJSON(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/device/info": answer(map[string]any{
			"device": map[string]any{"id": testID, "name": "pixel", "state": "running"},
			"info": map[string]any{
				"model": "Pixel 6", "release": "15", "sdk": "35", "abi": "arm64-v8a",
				"manufacturer": "Google", "bootCompleted": true, "gms": true, "owners": []string{},
			},
		}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "info", "pixel")
	expectCode(t, code, 0, errOut)
	for _, want := range []string{"Pixel 6", "15", "35", "arm64-v8a", "Boot completed", "yes", "none"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q: %s", want, out)
		}
	}
	code, out, errOut = runCLI(t, "", "--addr", s.URL, "--json", "info", "pixel")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, `"model": "Pixel 6"`) {
		t.Errorf("--json output lacks the model: %s", out)
	}
}

func TestPullWritesFileAndNeverOverwrites(t *testing.T) {
	t.Chdir(t.TempDir())
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/device/pull": func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("hello device"))
		},
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "pull", "pixel", "/sdcard/Download/note.txt")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Pulled /sdcard/Download/note.txt") {
		t.Errorf("stdout = %q", out)
	}
	got, err := os.ReadFile("note.txt")
	if err != nil || string(got) != "hello device" {
		t.Fatalf("note.txt = %q, %v", got, err)
	}
	q, _ := url.ParseQuery(s.sent("GET /api/device/pull")[0].Query)
	if q.Get("path") != "/sdcard/Download/note.txt" || q.Get("id") != testID {
		t.Errorf("pull query = %q", s.sent("GET /api/device/pull")[0].Query)
	}

	if err := os.WriteFile("note.txt", []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "pull", "pixel", "/sdcard/Download/note.txt")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "already exists") {
		t.Errorf("stderr = %q, want a refusal", errOut)
	}
	got, _ = os.ReadFile("note.txt")
	if string(got) != "mine" {
		t.Errorf("existing file was overwritten: %q", got)
	}
	if n := len(s.sent("GET /api/device/pull")); n != 1 {
		t.Errorf("pull requests = %d, want 1 (the refused pull must not download)", n)
	}

	code, _, errOut = runCLI(t, "", "--addr", s.URL, "pull", "pixel", "/sdcard/Download/note.txt", "-o", "copy.bin")
	expectCode(t, code, 0, errOut)
	if got, _ := os.ReadFile("copy.bin"); string(got) != "hello device" {
		t.Errorf("copy.bin = %q", got)
	}
}

func TestDeviceErrorLeavesNoFile(t *testing.T) {
	t.Chdir(t.TempDir())
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/device/pull": func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeTestJSON(w, http.StatusConflict, map[string]string{"error": "device is not running"})
		},
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "pull", "pixel", "/sdcard/x.txt")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "device is not running") {
		t.Errorf("stderr = %q", errOut)
	}
	if _, err := os.Stat("x.txt"); !os.IsNotExist(err) {
		t.Errorf("a failed pull left x.txt behind: %v", err)
	}
}

func TestScreenshotWritesPNG(t *testing.T) {
	t.Chdir(t.TempDir())
	png := append([]byte("\x89PNG\r\n\x1a\n"), []byte("pixels")...)
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/device/screenshot": func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		},
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "screenshot", "pixel", "-o", "shot.png")
	expectCode(t, code, 0, errOut)
	if got, _ := os.ReadFile("shot.png"); !bytes.Equal(got, png) {
		t.Errorf("shot.png has %d bytes, want %d", len(got), len(png))
	}

	code, _, errOut = runCLI(t, "", "--addr", s.URL, "screenshot", "pixel")
	expectCode(t, code, 0, errOut)
	matches, _ := filepath.Glob("droidyard-pixel-*.png")
	if len(matches) != 1 {
		t.Fatalf("default screenshot files = %v, want one droidyard-pixel-<time>.png", matches)
	}
}

func TestPowerValidatesActionBeforeSending(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/power": answer(map[string]any{"ok": true}),
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "power", "pixel", "explode")
	expectCode(t, code, 2, errOut)
	if n := s.total(); n != 0 {
		t.Errorf("a bad action sent %d requests", n)
	}
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "power", "pixel", "wake")
	expectCode(t, code, 0, errOut)
	if got := jsonBodyOf(t, s, "POST /api/device/power")["action"]; got != "wake" {
		t.Errorf("action = %v", got)
	}
}

func TestWipeNeedsYesAndSendsNothingWithout(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/wipe": answer(map[string]any{"id": testID, "name": "pixel", "state": "stopping"}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "wipe", "pixel")
	expectCode(t, code, 2, errOut)
	if !strings.Contains(errOut, "--yes") || out != "" {
		t.Errorf("out=%q err=%q: want the --yes hint on stderr only", out, errOut)
	}
	if n := s.total(); n != 0 {
		t.Errorf("wipe without --yes sent %d requests", n)
	}

	code, out, errOut = runCLI(t, "", "--addr", s.URL, "wipe", "pixel", "--yes")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Wiping pixel") {
		t.Errorf("stdout = %q", out)
	}
	body := jsonBodyOf(t, s, "POST /api/device/wipe")
	if body["confirm"] != true || body["id"] != testID {
		t.Errorf("wipe body = %v", body)
	}
}

func TestArgsStoresFlagsAndClears(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/args": answer(map[string]any{"id": testID, "name": "pixel", "message": "saved; applies at next start"}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "args", "pixel", "-gpu", "host")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "-gpu host") || !strings.Contains(out, "applies at next start") {
		t.Errorf("stdout = %q", out)
	}
	got, _ := jsonBodyOf(t, s, "POST /api/device/args")["args"].([]any)
	if len(got) != 2 || got[0] != "-gpu" || got[1] != "host" {
		t.Errorf("args sent = %v, want [-gpu host]", got)
	}

	code, _, errOut = runCLI(t, "", "--addr", s.URL, "args", "pixel", "--clear")
	expectCode(t, code, 0, errOut)
	reqs := s.sent("POST /api/device/args")
	if last := string(reqs[len(reqs)-1].Body); !strings.Contains(last, `"args":[]`) {
		t.Errorf("clear body = %s, want an empty list (not null)", last)
	}

	before := s.total()
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "args", "pixel")
	expectCode(t, code, 2, errOut)
	code, _, errOut = runCLI(t, "", "--addr", s.URL, "args", "pixel", "--clear", "-gpu", "host")
	expectCode(t, code, 2, errOut)
	if s.total() != before {
		t.Errorf("refused args sent requests")
	}
}

func TestShellJoinQuotesWords(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"getprop", "ro.build.version.sdk"}, "getprop ro.build.version.sdk"},
		{[]string{"echo", "a b"}, "echo 'a b'"},
		{[]string{"echo", "it's"}, `echo 'it'\''s'`},
		{[]string{""}, "''"},
		{[]string{"a;rm"}, "'a;rm'"},
	}
	for _, c := range cases {
		if got := shellJoin(c.in); got != c.want {
			t.Errorf("shellJoin(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRemoteExitMapsCodes(t *testing.T) {
	cases := map[int]int{0: 0, 3: 3, 125: 125, 126: 125, 200: 125, -1: 1}
	for in, want := range cases {
		err := remoteExit(in)
		got := 0
		var ce *codeError
		if errors.As(err, &ce) {
			got = ce.code
		}
		if got != want {
			t.Errorf("remoteExit(%d) = %d, want %d", in, got, want)
		}
	}
}
