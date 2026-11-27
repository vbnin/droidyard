package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"droidyard"
)

// route answers one request. body is the request body as text.
type route func(w http.ResponseWriter, body string)

// reply answers with a fixed status and JSON body.
func reply(code int, v any) route {
	return func(w http.ResponseWriter, _ string) { writeTestJSON(w, code, v) }
}

func writeTestJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// fakeAPI is a fake server. It records every request as "METHOD /path" and
// answers from a route table. Unknown routes get a 404 with an error body.
type fakeAPI struct {
	URL    string
	mu     sync.Mutex
	calls  []string
	bodies map[string]string
}

func newFakeAPI(t *testing.T, routes map[string]route) *fakeAPI {
	t.Helper()
	f := &fakeAPI{bodies: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, key)
		f.bodies[key] = string(raw)
		f.mu.Unlock()
		h, ok := routes[key]
		if !ok {
			writeTestJSON(w, http.StatusNotFound, map[string]string{"error": "no test route for " + key})
			return
		}
		h(w, string(raw))
	}))
	t.Cleanup(srv.Close)
	f.URL = srv.URL
	return f
}

// count returns how many requests were made to key.
func (f *fakeAPI) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == key {
			n++
		}
	}
	return n
}

// bodyField returns one top-level field of the last body sent to key.
func bodyField(t *testing.T, f *fakeAPI, key, field string) any {
	t.Helper()
	f.mu.Lock()
	raw := f.bodies[key]
	f.mu.Unlock()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("body of %s is not JSON: %v (%q)", key, err, raw)
	}
	return m[field]
}

// runCLI runs the CLI with the given stdin and returns the exit code and both streams.
func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("DROIDYARD_ADDR", "")
	// The default data folder lives under HOME: never read the real one.
	t.Setenv("HOME", t.TempDir())
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut, strings.NewReader(stdin))
	return code, out.String(), errOut.String()
}

// api runs the CLI against a fake server.
func api(t *testing.T, f *fakeAPI, args ...string) (int, string, string) {
	t.Helper()
	return runCLI(t, "", append([]string{"--addr", f.URL}, args...)...)
}

func fastPolls(t *testing.T) {
	t.Helper()
	old := pollInterval
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = old })
}

func expectCode(t *testing.T, code, want int, errOut string) {
	t.Helper()
	if code != want {
		t.Fatalf("exit code = %d, want %d; stderr: %q", code, want, errOut)
	}
}

func TestParseArgsAllowsFlagsBetweenPositionals(t *testing.T) {
	fs := newFlagSet("create")
	image := fs.String("image", "", "")
	ram := fs.Int("ram", 0, "")
	pos, err := parseArgs(fs, []string{"pixel", "--image", "35", "--ram", "4096", "extra"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pos, ",") != "pixel,extra" {
		t.Errorf("positionals = %q, want pixel,extra", pos)
	}
	if *image != "35" || *ram != 4096 {
		t.Errorf("flags: image=%q ram=%d", *image, *ram)
	}
	_, err = parseArgs(fs, []string{"pixel", "--nope"})
	var ue usageError
	if !errors.As(err, &ue) {
		t.Errorf("unknown flag: got %v, want a usage error", err)
	}
}

func TestParseAddr(t *testing.T) {
	good := map[string]string{
		"http://127.0.0.1:9001": "http://127.0.0.1:9001",
		"127.0.0.1:9055":        "http://127.0.0.1:9055",
		"localhost:9001":        "http://localhost:9001",
		"http://[::1]:9001":     "http://[::1]:9001",
		"http://127.0.0.1":      "http://127.0.0.1:9001",
	}
	for in, want := range good {
		got, err := parseAddr(in)
		if err != nil || got != want {
			t.Errorf("parseAddr(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"http://example.com:9001",
		"http://192.168.1.10:9001",
		"http://127.0.0.1.nip.io:9001",
		"http://user@127.0.0.1:9001",
		"http://127.0.0.1:0",
		"http://127.0.0.1:99999",
		"http://127.0.0.1:9001/api",
		"http://:9001",
		"",
	}
	for _, in := range bad {
		if got, err := parseAddr(in); err == nil {
			t.Errorf("parseAddr(%q) = %q; want a refusal", in, got)
		}
	}
}

func TestRefusesNonLoopbackAddr(t *testing.T) {
	code, _, errOut := runCLI(t, "", "--addr", "http://example.com:9001", "list")
	expectCode(t, code, 2, errOut)
	if !strings.Contains(errOut, "loopback") {
		t.Errorf("stderr = %q, want the loopback refusal", errOut)
	}
}

func TestListPrintsDevicesAndEmptyMessage(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{{
			"id": "d-1a2b3c", "name": "pixel-test", "image": "system-images;android-35;google_apis;arm64-v8a",
			"profile": "pixel_6", "ramMB": 2048, "diskGB": 6, "port": 5570, "state": "running", "error": "",
		}}}),
	})
	code, out, errOut := api(t, f, "list")
	expectCode(t, code, 0, errOut)
	for _, want := range []string{"NAME", "pixel-test", "d-1a2b3c", "running", "5570"} {
		if !strings.Contains(out, want) {
			t.Errorf("list output lacks %q:\n%s", want, out)
		}
	}

	empty := newFakeAPI(t, map[string]route{"GET /api/devices": reply(200, map[string]any{"devices": []any{}})})
	code, out, errOut = api(t, empty, "list")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "No devices") {
		t.Errorf("empty list output = %q", out)
	}
}

func TestServerErrorTextPassesThrough(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"POST /api/device/create": reply(409, map[string]string{"error": `name "pixel" is already used`}),
	})
	code, _, errOut := api(t, f, "create", "pixel", "--image", "system-images;android-35;google_apis;arm64-v8a")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, `name "pixel" is already used`) {
		t.Errorf("stderr = %q, want the server's error text", errOut)
	}
	if strings.Contains(errOut, `{"error"`) {
		t.Errorf("stderr shows raw JSON: %q", errOut)
	}
}

func TestResolveDeviceByNameIDAndAmbiguity(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{
			{"id": "d-1", "name": "Pixel-Test", "state": "stopped"},
			{"id": "d-2", "name": "d-1", "state": "stopped"},
		}}),
		"POST /api/device/run":  reply(200, map[string]any{}),
		"POST /api/device/stop": reply(200, map[string]any{}),
	})

	// Name match ignores case.
	code, out, errOut := api(t, f, "run", "pixel-test")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/run", "id"); got != "d-1" {
		t.Errorf("run sent id %v, want d-1", got)
	}
	if !strings.Contains(out, "Starting Pixel-Test") {
		t.Errorf("run output = %q", out)
	}

	// Id match, on the device whose name is another device's id.
	code, _, errOut = api(t, f, "stop", "d-2")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/stop", "id"); got != "d-2" {
		t.Errorf("stop sent id %v, want d-2", got)
	}

	// "d-1" is the id of one device and the name of another.
	code, _, errOut = api(t, f, "run", "d-1")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "matches 2 devices") {
		t.Errorf("ambiguous stderr = %q", errOut)
	}

	code, _, errOut = api(t, f, "run", "nope")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "no device named or with id") {
		t.Errorf("missing stderr = %q", errOut)
	}
}

func TestCreateResolvesAPILevel(t *testing.T) {
	const id35 = "system-images;android-35;google_apis;arm64-v8a"
	f := newFakeAPI(t, map[string]route{
		"GET /api/images": reply(200, map[string]any{"images": []map[string]any{
			{"id": id35, "apiLevel": 35, "installed": true},
			{"id": "system-images;android-34;google_apis;arm64-v8a", "apiLevel": 34, "installed": false},
			{"id": "system-images;android-36;google_apis;arm64-v8a", "apiLevel": 36, "installed": true},
			{"id": "system-images;android-36;other;arm64-v8a", "apiLevel": 36, "installed": true},
		}}),
		"POST /api/device/create": reply(201, map[string]any{"id": "d-9", "name": "pixel"}),
	})

	code, out, errOut := api(t, f, "create", "pixel", "--image", "35", "--ram", "4096", "--disk", "10")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/create", "image"); got != id35 {
		t.Errorf("image sent = %v, want %s", got, id35)
	}
	if got := bodyField(t, f, "POST /api/device/create", "profile"); got != "pixel_6" {
		t.Errorf("default profile = %v, want pixel_6", got)
	}
	if got := bodyField(t, f, "POST /api/device/create", "ramMB"); got != float64(4096) {
		t.Errorf("ramMB = %v, want 4096", got)
	}
	if got := bodyField(t, f, "POST /api/device/create", "diskGB"); got != float64(10) {
		t.Errorf("diskGB = %v, want 10", got)
	}
	if !strings.Contains(out, "Created pixel (d-9)") {
		t.Errorf("create output = %q", out)
	}

	code, _, errOut = api(t, f, "create", "pixel", "--image", "34")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "droidyard images install system-images;android-34") {
		t.Errorf("not-installed stderr = %q", errOut)
	}

	code, _, errOut = api(t, f, "create", "pixel", "--image", "33")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "no image for API level 33") {
		t.Errorf("missing level stderr = %q", errOut)
	}

	code, _, errOut = api(t, f, "create", "pixel", "--image", "36")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "full image id") {
		t.Errorf("ambiguous level stderr = %q", errOut)
	}

	code, _, errOut = api(t, f, "create", "pixel")
	expectCode(t, code, 2, errOut)
	if got := f.count("POST /api/device/create"); got != 1 {
		t.Errorf("create requests = %d, want 1", got)
	}
}

// With a Google Play and a Google APIs image of one API level installed, a bare
// level picks Google Play and says which image it used. The full id still wins.
func TestCreatePrefersGooglePlayWhenBothInstalled(t *testing.T) {
	const play35 = "system-images;android-35;google_apis_playstore;arm64-v8a"
	const apis35 = "system-images;android-35;google_apis;arm64-v8a"
	f := newFakeAPI(t, map[string]route{
		"GET /api/images": reply(200, map[string]any{"images": []map[string]any{
			{"id": apis35, "apiLevel": 35, "variant": "google_apis", "installed": true},
			{"id": play35, "apiLevel": 35, "variant": "google_apis_playstore", "installed": true},
		}}),
		"POST /api/device/create": reply(201, map[string]any{"id": "d-9", "name": "pixel"}),
	})

	code, out, errOut := api(t, f, "create", "pixel", "--image", "35")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/create", "image"); got != play35 {
		t.Errorf("image sent = %v, want %s", got, play35)
	}
	if !strings.Contains(out, "using "+play35) || !strings.Contains(out, "Google Play") {
		t.Errorf("create output does not say which image was chosen: %q", out)
	}

	code, _, errOut = api(t, f, "create", "pixel", "--image", apis35)
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/create", "image"); got != apis35 {
		t.Errorf("full id sent = %v, want %s", got, apis35)
	}
}

func TestDeleteAsksForConfirmation(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{
			{"id": "d-1", "name": "pixel", "state": "stopped"},
		}}),
		"POST /api/device/delete": reply(200, map[string]any{}),
	})
	const del = "POST /api/device/delete"

	code, out, errOut := runCLI(t, "n\n", "--addr", f.URL, "delete", "pixel")
	expectCode(t, code, 1, "")
	if !strings.Contains(errOut, "not deleted") || !strings.Contains(out, "Type y to confirm") {
		t.Errorf("declined: out=%q err=%q", out, errOut)
	}
	if n := f.count(del); n != 0 {
		t.Errorf("declined delete sent %d requests", n)
	}

	code, out, errOut = runCLI(t, "y\n", "--addr", f.URL, "delete", "pixel")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "Deleted pixel") || f.count(del) != 1 {
		t.Errorf("confirmed: out=%q deletes=%d", out, f.count(del))
	}

	code, _, errOut = runCLI(t, "", "--addr", f.URL, "delete", "pixel", "--yes")
	expectCode(t, code, 0, errOut)
	if f.count(del) != 2 {
		t.Errorf("--yes did not delete: deletes=%d", f.count(del))
	}

	code, _, errOut = runCLI(t, "", "--addr", f.URL, "--json", "delete", "pixel")
	expectCode(t, code, 2, errOut)
	if f.count(del) != 2 {
		t.Errorf("--json without --yes deleted the device")
	}
}

func TestJSONOutput(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{{"id": "d-1", "name": "pixel", "ramMB": 2048}}}),
	})
	code, out, errOut := api(t, f, "--json", "list")
	expectCode(t, code, 0, errOut)
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("list --json is not JSON: %v\n%s", err, out)
	}
	if _, ok := v["devices"]; !ok {
		t.Errorf("list --json lacks devices: %s", out)
	}

	code, out, errOut = runCLI(t, "", "--json", "version")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, droidyard.Version) {
		t.Errorf("version --json = %q", out)
	}
}

func TestPrereqShowsStatus(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/prereq": reply(200, map[string]any{
			"sdkRoot":       "/tmp/sdk",
			"emulator":      map[string]any{"installed": true, "version": "36.5.11"},
			"platformTools": map[string]any{"installed": false},
			"freeGB":        120,
		}),
	})
	code, out, errOut := api(t, f, "prereq")
	expectCode(t, code, 0, errOut)
	for _, want := range []string{"/tmp/sdk", "installed 36.5.11", "not installed", "120 GB"} {
		if !strings.Contains(out, want) {
			t.Errorf("prereq output lacks %q:\n%s", want, out)
		}
	}
}

func TestInstallImageShowsProgressUntilDone(t *testing.T) {
	fastPolls(t)
	var polls atomic.Int32
	f := newFakeAPI(t, map[string]route{
		"POST /api/images/install": reply(200, task{ID: "t-1", Kind: "install-image", Label: "Downloading image", State: "running"}),
		"GET /api/tasks": func(w http.ResponseWriter, _ string) {
			if polls.Add(1) == 1 {
				writeTestJSON(w, 200, map[string]any{"tasks": []task{{ID: "t-1", Label: "Downloading image", State: "running", Percent: 40}}})
				return
			}
			writeTestJSON(w, 200, map[string]any{"tasks": []task{{ID: "t-1", Label: "Downloading image", State: "done", Percent: 100}}})
		},
	})
	code, out, errOut := api(t, f, "images", "install", "system-images;android-35;google_apis;arm64-v8a")
	expectCode(t, code, 0, errOut)
	for _, want := range []string{"Downloading image: 40%", "Done: Downloading image"} {
		if !strings.Contains(out, want) {
			t.Errorf("install output lacks %q:\n%s", want, out)
		}
	}
}

func TestInstallReportsFailedTask(t *testing.T) {
	fastPolls(t)
	f := newFakeAPI(t, map[string]route{
		"POST /api/prereq/install": reply(200, map[string]any{"tasks": []task{{ID: "t-2", Label: "Downloading emulator", State: "running"}}}),
		"GET /api/tasks": reply(200, map[string]any{"tasks": []task{
			{ID: "t-2", Label: "Downloading emulator", State: "error", Error: "disk full"},
		}}),
	})
	code, _, errOut := api(t, f, "prereq", "install")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "disk full") {
		t.Errorf("stderr = %q, want the task error", errOut)
	}
}

func TestUsageAndVersion(t *testing.T) {
	code, _, errOut := runCLI(t, "")
	expectCode(t, code, 2, errOut)
	if !strings.Contains(errOut, "Usage:") {
		t.Errorf("no-argument stderr lacks usage: %q", errOut)
	}

	code, _, _ = runCLI(t, "", "bogus")
	if code != 2 {
		t.Errorf("unknown command exit = %d, want 2", code)
	}

	code, _, _ = runCLI(t, "", "run")
	if code != 2 {
		t.Errorf("run without a name exit = %d, want 2", code)
	}

	code, _, _ = runCLI(t, "", "list", "--bogus")
	if code != 2 {
		t.Errorf("unknown flag exit = %d, want 2", code)
	}

	code, out, _ := runCLI(t, "", "-v")
	if code != 0 || out != droidyard.Version+"\n" {
		t.Errorf("-v = %d %q, want %q", code, out, droidyard.Version+"\n")
	}

	code, out, _ = runCLI(t, "", "help")
	if code != 0 || !strings.Contains(out, "Usage:") {
		t.Errorf("help = %d, output lacks usage", code)
	}
}

func TestRunAndRestartSendWindowChoice(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{
			{"id": "d-1", "name": "pixel", "state": "stopped"},
		}}),
		"POST /api/device/run":     reply(200, map[string]any{}),
		"POST /api/device/restart": reply(200, map[string]any{}),
	})

	code, out, errOut := api(t, f, "run", "pixel")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/run", "window"); got != true {
		t.Errorf("run without flags sent window %v, want true", got)
	}
	if !strings.Contains(out, "in a window") {
		t.Errorf("run output = %q", out)
	}

	code, out, errOut = api(t, f, "run", "pixel", "--window")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/run", "window"); got != true {
		t.Errorf("run --window sent window %v, want true", got)
	}
	if !strings.Contains(out, "in a window") {
		t.Errorf("run --window output = %q", out)
	}

	code, out, errOut = api(t, f, "restart", "pixel", "--window")
	expectCode(t, code, 0, errOut)
	if got := f.count("POST /api/device/restart"); got != 1 {
		t.Fatalf("restart calls = %d, want 1", got)
	}
	if got := bodyField(t, f, "POST /api/device/restart", "window"); got != true {
		t.Errorf("restart --window sent window %v, want true", got)
	}
	if got := bodyField(t, f, "POST /api/device/restart", "id"); got != "d-1" {
		t.Errorf("restart sent id %v, want d-1", got)
	}
	if !strings.Contains(out, "Restarting pixel") {
		t.Errorf("restart output = %q", out)
	}
}

func TestRestartUsageErrors(t *testing.T) {
	// These fail before any request, so no server is needed.
	cases := [][]string{
		{"restart", "--window"},                  // window needs a device
		{"restart", "pixel", "--root", "/tmp/x"}, // server flags with a device
		{"restart", "pixel", "other"},            // two devices
	}
	for _, args := range cases {
		code, _, errOut := runCLI(t, "", args...)
		if code != 2 {
			t.Errorf("%v exit = %d, want 2 (stderr %q)", args, code, errOut)
		}
	}
}

func TestListShowsModeAndJSONShowsWindow(t *testing.T) {
	f := newFakeAPI(t, map[string]route{
		"GET /api/devices": reply(200, map[string]any{"devices": []map[string]any{
			{"id": "d-1", "name": "pixel", "state": "running", "port": 5570, "window": true},
			{"id": "d-2", "name": "quiet", "state": "running", "port": 5572, "window": false},
		}}),
		"POST /api/device/run": reply(200, map[string]any{}),
	})
	code, out, errOut := api(t, f, "list")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "MODE") || !strings.Contains(out, "window") || !strings.Contains(out, "headless") {
		t.Errorf("list output lacks the MODE column:\n%s", out)
	}

	code, out, errOut = api(t, f, "--json", "run", "pixel", "--window")
	expectCode(t, code, 0, errOut)
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("run --json is not JSON: %v\n%s", err, out)
	}
	if v["window"] != true || v["action"] != "run" {
		t.Errorf("run --json = %s, want action run and window true", out)
	}
}

func TestCreateAutoEnrollSendsTheProfileOnlyWhenGiven(t *testing.T) {
	const playID = "system-images;android-35;google_apis_playstore;arm64-v8a"
	f := newFakeAPI(t, map[string]route{
		"GET /api/images": reply(200, map[string]any{"images": []map[string]any{
			{"id": playID, "apiLevel": 35, "installed": true},
		}}),
		"POST /api/device/create": reply(201, map[string]any{"id": "d-9", "name": "pixel"}),
	})

	code, _, errOut := api(t, f, "create", "pixel", "--image", playID, "--auto-enroll", "Corp")
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/create", "autoEnroll"); got != "Corp" {
		t.Errorf("autoEnroll sent = %v, want Corp", got)
	}

	code, _, errOut = api(t, f, "create", "pixel", "--image", playID)
	expectCode(t, code, 0, errOut)
	if got := bodyField(t, f, "POST /api/device/create", "autoEnroll"); got != nil {
		t.Errorf("autoEnroll sent without the flag = %v, want the key absent", got)
	}
}
