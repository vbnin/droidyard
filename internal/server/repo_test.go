package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/sdk"
)

// fakeRepo serves an SDK repository from memory. A stalled archive sends half
// its body and then waits until the client goes away, so a test can cancel a
// download that is running.
type fakeRepo struct {
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	stall map[string]bool
	hits  map[string]int
}

func newFakeRepo(t *testing.T) *fakeRepo {
	t.Helper()
	r := &fakeRepo{files: map[string][]byte{}, stall: map[string]bool{}, hits: map[string]int{}}
	r.srv = httptest.NewServer(http.HandlerFunc(r.serve))
	t.Cleanup(r.srv.Close)
	return r
}

// URL is the base URL to pass as RepoBaseURL.
func (r *fakeRepo) URL() string { return r.srv.URL }

func (r *fakeRepo) serve(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	body, ok := r.files[req.URL.Path]
	stalled := r.stall[req.URL.Path]
	r.hits[req.URL.Path]++
	r.mu.Unlock()
	if !ok {
		http.NotFound(w, req)
		return
	}
	if !stalled {
		_, _ = w.Write(body)
		return
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = w.Write(body[:len(body)/2])
	w.(http.Flusher).Flush()
	<-req.Context().Done()
}

// hitCount returns how many times path has been requested.
func (r *fakeRepo) hitCount(path string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.hits[path]
}

// put serves body at path.
func (r *fakeRepo) put(path string, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[path] = body
}

// fakePkg describes one package to publish.
type fakePkg struct {
	path    string // "emulator", "platform-tools" or a system image path
	name    string
	rev     string // major.minor.micro
	api     int    // system images only
	tag     string // system images only
	abi     string // system images only
	files   map[string]string
	stalled bool
}

// publishIndex serves a repository index at indexPath that lists pkgs. Each
// package's zip is served under /zips/.
func (r *fakeRepo) publishIndex(indexPath string, pkgs ...fakePkg) {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n<repository>\n")
	b.WriteString(`<channel id="channel-0">stable</channel>` + "\n")
	for _, p := range pkgs {
		zipPath := "/zips/" + strings.NewReplacer(";", "_").Replace(p.path) + ".zip"
		body := makeZip(p.files)
		sum := sha1.Sum(body)
		r.put(zipPath, body)
		if p.stalled {
			r.mu.Lock()
			r.stall[zipPath] = true
			r.mu.Unlock()
		}
		var maj, minor, micro int
		_, _ = fmt.Sscanf(p.rev, "%d.%d.%d", &maj, &minor, &micro)
		fmt.Fprintf(&b, `<remotePackage path="%s">`+"\n", p.path)
		fmt.Fprintf(&b, "<display-name>%s</display-name>\n", p.name)
		fmt.Fprintf(&b, "<revision><major>%d</major><minor>%d</minor><micro>%d</micro></revision>\n", maj, minor, micro)
		b.WriteString(`<channelRef ref="channel-0"/>` + "\n")
		if p.api > 0 {
			fmt.Fprintf(&b, "<type-details><api-level>%d</api-level><tag><id>%s</id></tag><abi>%s</abi></type-details>\n", p.api, p.tag, p.abi)
		}
		fmt.Fprintf(&b, "<archives><archive><complete><size>%d</size>"+
			`<checksum type="sha1">%s</checksum><url>%s%s</url></complete></archive></archives>`+"\n",
			len(body), hex.EncodeToString(sum[:]), r.URL(), zipPath)
		b.WriteString("</remotePackage>\n")
	}
	b.WriteString("</repository>\n")
	r.put(indexPath, []byte(b.String()))
}

// makeZip builds a zip with the given entries, in name order.
func makeZip(files map[string]string) []byte {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			panic(err)
		}
		if _, err := w.Write([]byte(files[n])); err != nil {
			panic(err)
		}
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// Fixture contents for the two prereq packages.
var (
	emulatorFiles = map[string]string{
		"emulator/package.xml": googlePackageXML("36", "5", "11"),
		"emulator/emulator":    "fake emulator",
	}
	platformToolsFiles = map[string]string{
		"platform-tools/adb":               "fake adb",
		"platform-tools/source.properties": "Pkg.Revision=37.0.0\n",
	}
)

// newPrereqRepo serves an index with the emulator and platform-tools packages.
// stallEmulator makes the emulator archive stall.
func newPrereqRepo(t *testing.T, stallEmulator bool) *fakeRepo {
	t.Helper()
	repo := newFakeRepo(t)
	repo.publishIndex("/repository2-3.xml",
		fakePkg{path: "emulator", name: "Android Emulator", rev: "36.5.11", files: emulatorFiles, stalled: stallEmulator},
		fakePkg{path: "platform-tools", name: "Android SDK Platform-Tools", rev: "37.0.0", files: platformToolsFiles},
	)
	return repo
}

// newSDKManager returns a Manager with its state and SDK folder under temp
// dirs and its repository at repoURL. Free space is plentiful unless a test
// replaces it. Tasks still running at the end of the test are cancelled.
func newSDKManager(t *testing.T, repoURL string) *Manager {
	t.Helper()
	root := t.TempDir()
	m, err := New(Options{Root: root, SDKRoot: filepath.Join(root, "sdk"), RepoBaseURL: repoURL})
	if err != nil {
		t.Fatal(err)
	}
	m.freeBytes = func(string) (int64, error) { return 120 << 30, nil }
	m.enoughSpace = func(string, int64) (bool, error) { return true, nil }
	t.Cleanup(func() {
		m.mu.Lock()
		for _, r := range m.queue.active {
			r.cancel()
		}
		m.mu.Unlock()
		waitIdle(t, m)
	})
	return m
}

// closedURL returns a URL where nothing listens, so requests fail at once.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL
	srv.Close()
	return u
}

// googlePackageXML is a minimal package.xml in the shape Google's sdkmanager writes.
func googlePackageXML(major, minor, micro string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<ns2:repository xmlns:ns2="http://schemas.android.com/repository/android/common/02">` +
		`<ns2:localPackage path="emulator"><revision><major>` + major + `</major><minor>` + minor +
		`</minor><micro>` + micro + `</micro></revision></ns2:localPackage></ns2:repository>`
}

// writeMarker writes DroidYard's install marker for pkgPath under sdkRoot.
func writeMarker(t *testing.T, sdkRoot, pkgPath, rev string) {
	t.Helper()
	dir, err := sdk.PackageDir(sdkRoot, pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(sdk.Marker{Path: pkgPath, Revision: rev, Time: "2026-11-23T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".droidyard-installed"), string(b))
}

// writeFile creates path with body, and any missing parent folders.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// subscribe attaches an event channel to the hub, detached at cleanup.
func subscribe(t *testing.T, m *Manager) chan event {
	t.Helper()
	ch := m.hub.subscribe()
	t.Cleanup(func() { m.hub.unsubscribe(ch) })
	return ch
}

// waitForTask polls until task id reaches state, and returns it.
func waitForTask(t *testing.T, m *Manager, id, state string) Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		var tk Task
		if i := m.taskIndexLocked(id); i >= 0 {
			tk = m.tasks[i]
		}
		m.mu.Unlock()
		if tk.State == state {
			return tk
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %s: state %q (error %q), want %q", id, tk.State, tk.Error, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitIdle polls until the task runner has no queued or running work.
func waitIdle(t *testing.T, m *Manager) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		busy := m.queue.busy
		m.mu.Unlock()
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("task queue did not go idle")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// postJSON posts body to path and fails the test unless the status matches.
func postJSON(t *testing.T, m *Manager, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	rec := call(t, m, http.MethodPost, path, body, nil)
	wantStatus(t, rec, status)
	return rec
}
