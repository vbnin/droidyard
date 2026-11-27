package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// fileServer serves a directory and counts requests.
func fileServer(t *testing.T) (dir string, srv *httptest.Server, hits *atomic.Int32) {
	t.Helper()
	dir = t.TempDir()
	hits = &atomic.Int32{}
	files := http.FileServer(http.Dir(dir))
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return dir, srv, hits
}

func emulatorEntries() []zipEntry {
	return []zipEntry{
		{name: "emulator/", dir: true},
		{name: "emulator/emulator", mode: 0o755, body: "#!bin"},
		{name: "emulator/lib/x.so", body: "lib"},
	}
}

func TestPackageDir(t *testing.T) {
	root := filepath.Join("/sdk")
	got, err := PackageDir(root, "system-images;android-36;google_apis;arm64-v8a")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "system-images", "android-36", "google_apis", "arm64-v8a")
	if got != want {
		t.Errorf("PackageDir = %s, want %s", got, want)
	}
	for _, bad := range []string{"", "..", "emulator;..;x", "a/b", "a;;b"} {
		if _, err := PackageDir(root, bad); err == nil {
			t.Errorf("PackageDir(%q) accepted an invalid path", bad)
		}
	}
}

func TestInstallExtractsAndMarks(t *testing.T) {
	serve, srv, _ := fileServer(t)
	archive := servedZip(t, serve, "emulator.zip", srv.URL, emulatorEntries())
	sdkRoot := filepath.Join(t.TempDir(), "sdk")
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{archive}}

	var steps []string
	err := Install(context.Background(), &Client{HTTP: srv.Client()}, pkg, sdkRoot, func(step string, done, total int64) {
		if len(steps) == 0 || steps[len(steps)-1] != step {
			steps = append(steps, step)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(steps, ",") != "download,extract" {
		t.Errorf("steps = %v, want download then extract", steps)
	}

	// The top folder was stripped, and the executable bit survived.
	exe := mustExist(t, filepath.Join(sdkRoot, "emulator", "emulator"))
	if exe.Mode().Perm() != 0o755 {
		t.Errorf("emulator mode = %o, want 755", exe.Mode().Perm())
	}
	mustExist(t, filepath.Join(sdkRoot, "emulator", "lib", "x.so"))

	ok, rev := IsInstalled(sdkRoot, "emulator")
	if !ok || rev != "37.3.10" {
		t.Fatalf("IsInstalled = %v, %q; want true, 37.3.10", ok, rev)
	}
	var m Marker
	b, err := os.ReadFile(filepath.Join(sdkRoot, "emulator", markerName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.Path != "emulator" || m.Revision != "37.3.10" || m.SHA1 != archive.SHA1 || m.Time == "" {
		t.Errorf("marker = %+v", m)
	}

	// Only the package folder is left: no zip, no .downloads, no temp folders.
	if names := listNames(t, sdkRoot); len(names) != 1 || names[0] != "emulator" {
		t.Errorf("sdk root contains %v, want only emulator", names)
	}
}

func TestInstallWithoutTopFolder(t *testing.T) {
	serve, srv, _ := fileServer(t)
	archive := servedZip(t, serve, "img.zip", srv.URL, []zipEntry{
		{name: "system.img", body: "img"},
		{name: "source.properties", body: "props"},
	})
	sdkRoot := t.TempDir()
	const path = "system-images;android-36;google_apis;arm64-v8a"
	pkg := Package{Path: path, Revision: "7.0.0", Archives: []Archive{archive}}

	if err := Install(context.Background(), &Client{HTTP: srv.Client()}, pkg, sdkRoot, nil); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(sdkRoot, "system-images", "android-36", "google_apis", "arm64-v8a")
	mustExist(t, filepath.Join(dir, "system.img"))
	mustExist(t, filepath.Join(dir, "source.properties"))
	if ok, rev := IsInstalled(sdkRoot, path); !ok || rev != "7.0.0" {
		t.Fatalf("IsInstalled = %v, %q", ok, rev)
	}
	if names := listNames(t, filepath.Join(sdkRoot, "system-images", "android-36", "google_apis")); len(names) != 1 {
		t.Errorf("variant folder contains %v, want only arm64-v8a", names)
	}
}

func TestInstallBadChecksumLeavesNothing(t *testing.T) {
	serve, srv, _ := fileServer(t)
	archive := servedZip(t, serve, "emulator.zip", srv.URL, emulatorEntries())
	archive.SHA1 = strings.Repeat("f", 40)
	sdkRoot := t.TempDir()
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{archive}}

	err := Install(context.Background(), &Client{HTTP: srv.Client()}, pkg, sdkRoot, nil)
	if err == nil || !strings.Contains(err.Error(), "sha1") {
		t.Fatalf("error = %v, want a sha1 mismatch", err)
	}
	if ok, _ := IsInstalled(sdkRoot, "emulator"); ok {
		t.Fatal("a package with a bad checksum was reported installed")
	}
	if names := listNames(t, sdkRoot); len(names) != 0 {
		t.Errorf("sdk root contains %v after a failed install, want nothing", names)
	}
}

func TestInstallCancelledDuringDownload(t *testing.T) {
	scratch := t.TempDir()
	size, sum := writeZip(t, filepath.Join(scratch, "emulator.zip"), emulatorEntries())

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100000")
		w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)

	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{
		{HostOS: hostOS(), URL: srv.URL + "/emulator.zip", Size: size, SHA1: sum},
	}}
	sdkRoot := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := Install(ctx, &Client{HTTP: srv.Client()}, pkg, sdkRoot, func(step string, done, total int64) {
		if step == "download" && done > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	mustNotExist(t, filepath.Join(sdkRoot, "emulator"))
	if names := listNames(t, sdkRoot); len(names) != 0 {
		t.Errorf("sdk root contains %v after cancel, want nothing (no .part, no .downloads)", names)
	}
}

func TestInstallCancelledDuringExtract(t *testing.T) {
	serve, srv, _ := fileServer(t)
	archive := servedZip(t, serve, "emulator.zip", srv.URL, emulatorEntries())
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{archive}}
	sdkRoot := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := Install(ctx, &Client{HTTP: srv.Client()}, pkg, sdkRoot, func(step string, done, total int64) {
		if step == "extract" && done > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	mustNotExist(t, filepath.Join(sdkRoot, "emulator"))
	if names := listNames(t, sdkRoot); len(names) != 0 {
		t.Errorf("sdk root contains %v after cancel during extract, want nothing", names)
	}
}

func TestInstallZipSlipLeavesNothing(t *testing.T) {
	serve, srv, _ := fileServer(t)
	archive := servedZip(t, serve, "evil.zip", srv.URL, []zipEntry{
		{name: "emulator/emulator", body: "ok"},
		{name: "../escape.txt", body: "owned"},
	})
	parent := t.TempDir()
	sdkRoot := filepath.Join(parent, "sdk")
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{archive}}

	if err := Install(context.Background(), &Client{HTTP: srv.Client()}, pkg, sdkRoot, nil); err == nil {
		t.Fatal("expected a zip-slip error")
	}
	mustNotExist(t, filepath.Join(parent, "escape.txt"))
	mustNotExist(t, filepath.Join(sdkRoot, "emulator"))
	if names := listNames(t, sdkRoot); len(names) != 0 {
		t.Errorf("sdk root contains %v after a rejected zip, want nothing", names)
	}
}

func TestInstallSkipsWhenSameRevisionInstalled(t *testing.T) {
	serve, srv, hits := fileServer(t)
	archive := servedZip(t, serve, "emulator.zip", srv.URL, emulatorEntries())
	sdkRoot := t.TempDir()
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{archive}}
	c := &Client{HTTP: srv.Client()}

	if err := Install(context.Background(), c, pkg, sdkRoot, nil); err != nil {
		t.Fatal(err)
	}
	before := hits.Load()
	if err := Install(context.Background(), c, pkg, sdkRoot, nil); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != before {
		t.Errorf("second install made %d requests, want none", hits.Load()-before)
	}
}

func TestInstallReplacesLeftoverFolder(t *testing.T) {
	serve, srv, _ := fileServer(t)
	archive := servedZip(t, serve, "emulator.zip", srv.URL, emulatorEntries())
	sdkRoot := t.TempDir()
	// A folder with no marker, left by an older failed install.
	stale := filepath.Join(sdkRoot, "emulator")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "stale.txt"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{archive}}

	if err := Install(context.Background(), &Client{HTTP: srv.Client()}, pkg, sdkRoot, nil); err != nil {
		t.Fatal(err)
	}
	mustNotExist(t, filepath.Join(stale, "stale.txt"))
	mustExist(t, filepath.Join(stale, "emulator"))
	if names := listNames(t, sdkRoot); len(names) != 1 {
		t.Errorf("sdk root contains %v, want only emulator", names)
	}
}

func TestInstallRejectsRelativeArchiveURL(t *testing.T) {
	sdkRoot := t.TempDir()
	pkg := Package{Path: "emulator", Revision: "37.3.10", Archives: []Archive{
		{HostOS: hostOS(), URL: "emulator.zip", Size: 10, SHA1: strings.Repeat("a", 40)},
	}}
	if err := Install(context.Background(), nil, pkg, sdkRoot, nil); err == nil {
		t.Fatal("expected an error for a relative archive URL")
	}
	if names := listNames(t, sdkRoot); len(names) != 0 {
		t.Errorf("sdk root contains %v, want nothing", names)
	}
}
