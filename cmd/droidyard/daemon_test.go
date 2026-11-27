package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"droidyard"
)

// fakeDaemon answers /api/info while up is set, and records stop requests.
// Its launcher and opener are stubbed, so no real server starts.
type fakeDaemon struct {
	URL   string
	up    atomic.Bool
	mu    sync.Mutex
	stops []string
}

func newFakeDaemon(t *testing.T, up bool) *fakeDaemon {
	t.Helper()
	d := &fakeDaemon{}
	d.up.Store(up)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/info", func(w http.ResponseWriter, r *http.Request) {
		if !d.up.Load() {
			http.NotFound(w, r)
			return
		}
		writeTestJSON(w, http.StatusOK, map[string]string{"version": droidyard.Version, "root": "/tmp/fake-root", "listen": "127.0.0.1"})
	})
	mux.HandleFunc("POST /api/server/stop", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.stops = append(d.stops, r.URL.Path)
		d.mu.Unlock()
		d.up.Store(false)
		writeTestJSON(w, http.StatusOK, map[string]bool{"stopping": true})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	d.URL = srv.URL
	return d
}

func (d *fakeDaemon) stopCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.stops)
}

// stubLauncher replaces launchServer. Each launch's arguments are recorded,
// and onLaunch runs in place of a real server starting.
func stubLauncher(t *testing.T, onLaunch func()) *[][]string {
	t.Helper()
	var launches [][]string
	orig := launchServer
	launchServer = func(_ string, args []string, _ *os.File) error {
		launches = append(launches, args)
		if onLaunch != nil {
			onLaunch()
		}
		return nil
	}
	t.Cleanup(func() { launchServer = orig })
	return &launches
}

// stubOpener replaces openURL and returns the URLs it was asked to open.
func stubOpener(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	orig := openURL
	openURL = func(u string) error {
		opened = append(opened, u)
		return nil
	}
	t.Cleanup(func() { openURL = orig })
	return &opened
}

func TestStartLaunchesServeAndWaits(t *testing.T) {
	d := newFakeDaemon(t, false)
	root := t.TempDir()
	launches := stubLauncher(t, func() { d.up.Store(true) })

	code, out, errOut := runCLI(t, "", "--addr", d.URL, "start", "-root", root)
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "is running at "+d.URL) {
		t.Errorf("start output = %q", out)
	}
	if len(*launches) != 1 {
		t.Fatalf("launches = %d, want 1", len(*launches))
	}
	want := []string{"serve", "-listen", strings.TrimPrefix(d.URL, "http://"), "-root", root}
	if !slices.Equal((*launches)[0], want) {
		t.Errorf("serve args = %q, want %q", (*launches)[0], want)
	}
	info, err := os.Stat(filepath.Join(root, "server.log"))
	if err != nil {
		t.Fatalf("server.log: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("server.log mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestStartWhenRunningDoesNotLaunch(t *testing.T) {
	d := newFakeDaemon(t, true)
	launches := stubLauncher(t, nil)
	code, out, errOut := runCLI(t, "", "--addr", d.URL, "start", "-root", t.TempDir())
	expectCode(t, code, 0, errOut)
	if len(*launches) != 0 {
		t.Errorf("launched a second server")
	}
	if !strings.Contains(out, "is already running") {
		t.Errorf("start output = %q", out)
	}
}

func TestStartRefusesNonLoopbackBeforeLaunching(t *testing.T) {
	launches := stubLauncher(t, nil)
	code, _, errOut := runCLI(t, "", "--addr", "http://example.com:9001", "start", "-root", t.TempDir())
	expectCode(t, code, 2, errOut)
	if len(*launches) != 0 {
		t.Errorf("launched a server for a refused address")
	}
}

func TestStartReportsWhenNothingAnswers(t *testing.T) {
	old := startTimeout
	startTimeout = 200 * time.Millisecond
	t.Cleanup(func() { startTimeout = old })

	d := newFakeDaemon(t, false)
	stubLauncher(t, nil)
	code, _, errOut := runCLI(t, "", "--addr", d.URL, "start", "-root", t.TempDir())
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "nothing answers") || !strings.Contains(errOut, "server.log") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestStopPostsAndWaits(t *testing.T) {
	d := newFakeDaemon(t, true)
	code, out, errOut := runCLI(t, "", "--addr", d.URL, "stop")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "DroidYard is stopped") {
		t.Errorf("stop output = %q", out)
	}
	if d.stopCount() != 1 {
		t.Errorf("stop requests = %d, want 1", d.stopCount())
	}
}

func TestStopWhenNotRunning(t *testing.T) {
	d := newFakeDaemon(t, false)
	code, out, errOut := runCLI(t, "", "--addr", d.URL, "stop")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "not running") {
		t.Errorf("stop output = %q", out)
	}
	if d.stopCount() != 0 {
		t.Errorf("stop requests = %d, want 0", d.stopCount())
	}
}

func TestStatusExitCodes(t *testing.T) {
	d := newFakeDaemon(t, true)
	code, out, errOut := runCLI(t, "", "--addr", d.URL, "status")
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, droidyard.Version) || !strings.Contains(out, "/tmp/fake-root") {
		t.Errorf("status output = %q", out)
	}

	code, out, _ = runCLI(t, "", "--addr", d.URL, "--json", "status")
	if code != 0 || !strings.Contains(out, `"running": true`) {
		t.Errorf("status --json = %d %q", code, out)
	}

	d.up.Store(false)
	code, out, _ = runCLI(t, "", "--addr", d.URL, "status")
	if code != 3 || !strings.Contains(out, "not running") {
		t.Errorf("stopped status = %d %q, want exit 3", code, out)
	}
}

func TestOpenStartsThenOpens(t *testing.T) {
	d := newFakeDaemon(t, false)
	stubLauncher(t, func() { d.up.Store(true) })
	opened := stubOpener(t)
	code, _, errOut := runCLI(t, "", "--addr", d.URL, "open", "-root", t.TempDir())
	expectCode(t, code, 0, errOut)
	if !slices.Equal(*opened, []string{d.URL + "/"}) {
		t.Errorf("opened = %q, want [%s/]", *opened, d.URL)
	}
}

func TestServeRejectsNonLoopbackListen(t *testing.T) {
	// Never port 9001: a free port with the wildcard host, refused before it binds.
	_, port, _ := net.SplitHostPort(freePort(t))
	code, _, errOut := runCLI(t, "", "serve", "-listen", "0.0.0.0:"+port, "-root", t.TempDir())
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, "loopback") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestStartUsesListenWhenAddrNotGiven(t *testing.T) {
	d := newFakeDaemon(t, false)
	root := t.TempDir()
	launches := stubLauncher(t, func() { d.up.Store(true) })
	listen := strings.TrimPrefix(d.URL, "http://")
	code, out, errOut := runCLI(t, "", "start", "-listen", listen, "-root", root)
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "is running at http://"+listen) {
		t.Errorf("start output = %q", out)
	}
	if len(*launches) != 1 || !slices.Contains((*launches)[0], listen) {
		t.Errorf("launches = %q, want one serve with -listen %s", *launches, listen)
	}
}

func TestServeListenPrecedence(t *testing.T) {
	cases := []struct {
		name      string
		flag      string
		addr      string
		addrGiven bool
		want      string
	}{
		{"flag wins", "127.0.0.1:1", "http://127.0.0.1:2", true, "127.0.0.1:1"},
		{"addr or env next", "", "http://127.0.0.1:2", true, "127.0.0.1:2"},
		{"default addr is not explicit", "", "http://127.0.0.1:9001", false, ""},
	}
	for _, tc := range cases {
		e := &env{addr: tc.addr, addrGiven: tc.addrGiven}
		if got := e.serveListen(tc.flag); got != tc.want {
			t.Errorf("%s: serveListen = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func saveListenIn(t *testing.T, root, listen string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `{"config":{"listen":"` + listen + `"}}`
	if err := os.WriteFile(filepath.Join(root, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStartWithoutAddrLetsServerUseSavedListen(t *testing.T) {
	d := newFakeDaemon(t, false)
	root := t.TempDir()
	saveListenIn(t, root, strings.TrimPrefix(d.URL, "http://"))
	launches := stubLauncher(t, func() { d.up.Store(true) })

	code, out, errOut := runCLI(t, "", "start", "-root", root)
	expectCode(t, code, 0, errOut)
	if !strings.Contains(out, "is running at "+d.URL) {
		t.Errorf("start output = %q, want the saved address %s", out, d.URL)
	}
	want := []string{"serve", "-root", root}
	if len(*launches) != 1 || !slices.Equal((*launches)[0], want) {
		t.Errorf("serve args = %q, want %q (no -listen, so the saved one applies)", *launches, want)
	}
}

func TestStatusAndStopFindServerAtSavedListen(t *testing.T) {
	d := newFakeDaemon(t, true)
	home := t.TempDir()
	saveListenIn(t, filepath.Join(home, "Library", "Application Support", "DroidYard"), strings.TrimPrefix(d.URL, "http://"))
	t.Setenv("DROIDYARD_ADDR", "")
	var out, errOut strings.Builder
	t.Setenv("HOME", home)
	if code := run([]string{"status"}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("status exit %d: %s%s", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), d.URL) {
		t.Errorf("status = %q, want the saved address %s", out.String(), d.URL)
	}
	out.Reset()
	if code := run([]string{"stop"}, &out, &errOut, strings.NewReader("")); code != 0 || d.stopCount() != 1 {
		t.Errorf("stop exit %d, stops %d: %s", code, d.stopCount(), errOut.String())
	}
}

func TestSavedListenIgnoresBadState(t *testing.T) {
	root := t.TempDir()
	if got, err := savedListen(root); got != "" || err != nil {
		t.Errorf("no file: %q, %v", got, err)
	}
	for name, body := range map[string]string{
		"corrupt":   `{not json`,
		"empty":     `{"config":{"listen":""}}`,
		"port zero": `{"config":{"listen":"127.0.0.1:0"}}`,
		"no port":   `{"config":{"listen":"127.0.0.1"}}`,
		"bad host":  `{"config":{"listen":"a@b:9001"}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, "state.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := savedListen(root); got != "" || err != nil {
			t.Errorf("%s: savedListen = %q, %v, want empty", name, got, err)
		}
	}
	saveListenIn(t, root, "127.0.0.1:9123")
	if got, err := savedListen(root); got != "127.0.0.1:9123" || err != nil {
		t.Errorf("good: %q, %v", got, err)
	}
}

func TestRestartWithoutAddrDoesNotForceListen(t *testing.T) {
	d := newFakeDaemon(t, true)
	root := t.TempDir()
	saveListenIn(t, root, strings.TrimPrefix(d.URL, "http://"))
	launches := stubLauncher(t, func() { d.up.Store(true) })

	code, _, errOut := runCLI(t, "", "restart", "-root", root)
	expectCode(t, code, 0, errOut)
	want := []string{"serve", "-root", root}
	if d.stopCount() != 1 || len(*launches) != 1 || !slices.Equal((*launches)[0], want) {
		t.Errorf("stops %d, launches %q, want one stop and %q", d.stopCount(), *launches, want)
	}
}
