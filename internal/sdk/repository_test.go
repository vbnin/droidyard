package sdk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openFixture(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// serveFixtures serves the two repository fixtures at the same paths Google
// uses, so Client code runs against them without touching the network.
func serveFixtures(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repository2-3.xml", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join("testdata", "repository2-3.xml"))
	})
	mux.HandleFunc("/sys-img/google_apis/sys-img2-3.xml", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join("testdata", "sys-img-google_apis.xml"))
	})
	mux.HandleFunc("/sys-img/google_apis_playstore/sys-img2-3.xml", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join("testdata", "sys-img-google_apis_playstore.xml"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func findPkg(t *testing.T, pkgs []Package, path, channel string) Package {
	t.Helper()
	for _, p := range pkgs {
		if p.Path == path && p.Channel == channel {
			return p
		}
	}
	t.Fatalf("no package %q on %s", path, channel)
	return Package{}
}

func TestParseRepositoryFixture(t *testing.T) {
	pkgs, err := ParseRepository(openFixture(t, "repository2-3.xml"))
	if err != nil {
		t.Fatal(err)
	}

	pt := findPkg(t, pkgs, "platform-tools", "channel-0")
	if pt.Revision != "37.0.3" {
		t.Errorf("platform-tools revision = %q, want 37.0.3", pt.Revision)
	}
	if pt.DisplayName != "Android SDK Platform-Tools" {
		t.Errorf("platform-tools display name = %q", pt.DisplayName)
	}
	if len(pt.Archives) != 3 {
		t.Fatalf("platform-tools archives = %d, want 3", len(pt.Archives))
	}
	for _, a := range pt.Archives {
		if a.HostArch != "" {
			t.Errorf("platform-tools archive has host-arch %q, want none", a.HostArch)
		}
		if len(a.SHA1) != 40 || a.Size <= 0 {
			t.Errorf("platform-tools archive %+v has no size or sha1", a)
		}
	}

	stable := findPkg(t, pkgs, "emulator", "channel-0")
	if stable.Revision != "37.3.10" {
		t.Errorf("stable emulator revision = %q, want 37.3.10", stable.Revision)
	}
	var sawAarch64 bool
	for _, a := range stable.Archives {
		if a.HostOS == "macosx" && a.HostArch == "aarch64" {
			sawAarch64 = true
			if a.URL != "emulator-darwin_aarch64-16970787.zip" {
				t.Errorf("emulator aarch64 URL = %q, want it as written in the index", a.URL)
			}
		}
	}
	if !sawAarch64 {
		t.Error("stable emulator has no macosx/aarch64 archive")
	}
	// The dev emulator on channel-2 is in the index too, and must be kept by
	// the parser (filtering happens in the Client helpers).
	findPkg(t, pkgs, "emulator", "channel-2")
}

func TestParseSystemImageFixture(t *testing.T) {
	pkgs, err := ParseRepository(openFixture(t, "sys-img-google_apis.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 3 {
		t.Fatalf("got %d packages, want 3", len(pkgs))
	}
	img := findPkg(t, pkgs, "system-images;android-36;google_apis;arm64-v8a", "channel-0")
	if img.APILevel != 36 || img.TagID != "google_apis" || img.ABI != "arm64-v8a" {
		t.Errorf("image details = api %d tag %q abi %q", img.APILevel, img.TagID, img.ABI)
	}
	if img.Revision != "7.0.0" {
		t.Errorf("revision = %q, want 7.0.0 (only major is in the index)", img.Revision)
	}
	if len(img.Archives) != 1 {
		t.Fatalf("archives = %d, want 1", len(img.Archives))
	}
	a := img.Archives[0]
	if a.HostOS != "" || a.HostArch != "" {
		t.Errorf("image archive host = %q/%q, want any host", a.HostOS, a.HostArch)
	}
	if a.URL != "arm64-v8a-36_r07.zip" || a.Size != 1872691175 || a.SHA1 != "5a99183b6d924da606260e45fd41a3eb8eca6eb7" {
		t.Errorf("image archive = %+v", a)
	}
}

// Google's real sys-img index has api-level values that are not integers:
// "37.1" (minor release), "36x" (extension level). One odd value must not
// fail the whole index. The fixture holds four real entries: 37.0, 36.1,
// 36x and 36.
func TestParseOddAPILevels(t *testing.T) {
	pkgs, err := ParseRepository(openFixture(t, "sys-img-odd-apilevel.xml"))
	if err != nil {
		t.Fatalf("ParseRepository failed on odd api-level values: %v", err)
	}
	if len(pkgs) != 4 {
		t.Fatalf("got %d packages, want 4", len(pkgs))
	}
	want := []struct {
		path  string
		level int
		text  string
	}{
		{"system-images;android-37.0;google_apis;arm64-v8a", 37, "37.0"},
		{"system-images;android-36.1;google_apis;arm64-v8a", 36, "36.1"},
		{"system-images;android-36-ext19;google_apis;arm64-v8a", 36, "36x"},
		{"system-images;android-36;google_apis;arm64-v8a", 36, "36"},
	}
	for _, w := range want {
		p := findPkg(t, pkgs, w.path, "channel-0")
		if p.APILevel != w.level || p.APILevelText != w.text {
			t.Errorf("%s: APILevel = %d, APILevelText = %q; want %d, %q",
				w.path, p.APILevel, p.APILevelText, w.level, w.text)
		}
		if p.TagID != "google_apis" || p.ABI != "arm64-v8a" || len(p.Archives) != 1 {
			t.Errorf("%s: tag %q abi %q archives %d; want google_apis, arm64-v8a, 1 archive",
				w.path, p.TagID, p.ABI, len(p.Archives))
		}
	}
}

func TestParseAPILevel(t *testing.T) {
	cases := map[string]int{
		"36":                   36,
		" 35 ":                 35,
		"37.1":                 37,
		"37.2":                 37,
		"36x":                  36,
		"35x":                  35,
		"":                     0,
		"x":                    0,
		"x36":                  0,
		"99999999999999999999": 0, // overflows int, so it gives 0 instead of an error
	}
	for text, want := range cases {
		if got := parseAPILevel(text); got != want {
			t.Errorf("parseAPILevel(%q) = %d, want %d", text, got, want)
		}
	}
}

func TestParseRepositoryRejectsEmptyIndex(t *testing.T) {
	_, err := ParseRepository(strings.NewReader(`<?xml version="1.0"?><html>oops</html>`))
	if err == nil {
		t.Fatal("expected an error for an index with no packages")
	}
}

func TestPickArchive(t *testing.T) {
	pkgs, err := ParseRepository(openFixture(t, "repository2-3.xml"))
	if err != nil {
		t.Fatal(err)
	}
	emu := findPkg(t, pkgs, "emulator", "channel-0")
	pt := findPkg(t, pkgs, "platform-tools", "channel-0")

	tests := []struct {
		name     string
		pkg      Package
		os, arch string
		wantURL  string // empty means no archive
	}{
		{"emulator mac arm", emu, "macosx", "aarch64", "emulator-darwin_aarch64-16970787.zip"},
		{"emulator mac x64", emu, "macosx", "x64", "emulator-darwin_x64-16970787.zip"},
		{"emulator mac arm64 alias", emu, "macosx", "arm64", "emulator-darwin_aarch64-16970787.zip"},
		{"emulator linux", emu, "linux", "x64", "emulator-linux_x64-16970787.zip"},
		{"emulator windows arm", emu, "windows", "aarch64", ""},
		{"emulator freebsd", emu, "freebsd", "x64", ""},
		{"platform-tools mac arm", pt, "macosx", "aarch64", "platform-tools_r37.0.3-darwin.zip"},
		{"platform-tools linux", pt, "linux", "x64", "platform-tools_r37.0.3-linux.zip"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, ok := PickArchive(tc.pkg, tc.os, tc.arch)
			if tc.wantURL == "" {
				if ok {
					t.Fatalf("got archive %q, want none", a.URL)
				}
				return
			}
			if !ok || a.URL != tc.wantURL {
				t.Fatalf("got (%q, %v), want %q", a.URL, ok, tc.wantURL)
			}
		})
	}
}

func TestPickArchivePrefersExactArch(t *testing.T) {
	pkg := Package{Archives: []Archive{
		{HostOS: "macosx", URL: "generic.zip"},
		{HostOS: "macosx", HostArch: "aarch64", URL: "exact.zip"},
	}}
	a, ok := PickArchive(pkg, "macosx", "aarch64")
	if !ok || a.URL != "exact.zip" {
		t.Fatalf("got (%q, %v), want exact.zip", a.URL, ok)
	}
	a, ok = PickArchive(pkg, "macosx", "x64")
	if !ok || a.URL != "generic.zip" {
		t.Fatalf("got (%q, %v), want generic.zip", a.URL, ok)
	}
}

func TestDefaultBaseURL(t *testing.T) {
	c := &Client{}
	u, err := c.baseURL()
	if err != nil {
		t.Fatal(err)
	}
	if u.String() != "https://dl.google.com/android/repository/" {
		t.Errorf("default base = %s", u)
	}
}

func TestClientHelpersAgainstFixtures(t *testing.T) {
	srv := serveFixtures(t)
	c := &Client{BaseURL: srv.URL + "/", HTTP: srv.Client()}
	ctx := context.Background()

	emu, err := c.Emulator(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(emu) != 1 || emu[0].Channel != "channel-0" || emu[0].Revision != "37.3.10" {
		t.Fatalf("Emulator() = %+v, want only the stable 37.3.10", emu)
	}
	a, ok := PickArchive(emu[0], "macosx", "aarch64")
	if !ok || a.URL != srv.URL+"/emulator-darwin_aarch64-16970787.zip" {
		t.Errorf("emulator archive URL = %q, want absolute under the repository base", a.URL)
	}

	pt, err := c.PlatformTools(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pt) != 1 || pt[0].Revision != "37.0.3" {
		t.Fatalf("PlatformTools() = %+v", pt)
	}

	imgs, err := c.ImagesForVariant(ctx, "google_apis")
	if err != nil {
		t.Fatal(err)
	}
	var levels []int
	for _, p := range imgs {
		levels = append(levels, p.APILevel)
	}
	if len(levels) != 3 || levels[0] != 36 || levels[1] != 35 || levels[2] != 34 {
		t.Fatalf("ImagesForVariant levels = %v, want [36 35 34]", levels)
	}
	// Archive URLs resolve against the sys-img directory, not the repository root.
	if got := imgs[0].Archives[0].URL; got != srv.URL+"/sys-img/google_apis/arm64-v8a-36_r07.zip" {
		t.Errorf("image archive URL = %q", got)
	}

	all, err := c.Images(ctx, "google_apis")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Errorf("Images() = %d packages, want 3", len(all))
	}

	if _, err := c.ImagesForVariant(ctx, "../google_apis"); err == nil {
		t.Error("expected an error for a variant with a path separator")
	}
}

// The Google Play index has the same shape as the Google APIs one, with its own
// tag id and its own folder. The 36x entry is kept here: ImagesForVariant reads
// only the integer part of the API level.
func TestPlayStoreImagesFixture(t *testing.T) {
	srv := serveFixtures(t)
	c := &Client{BaseURL: srv.URL + "/", HTTP: srv.Client()}
	ctx := context.Background()

	all, err := c.Images(ctx, "google_apis_playstore")
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("Images(google_apis_playstore) = %d packages, want 4", len(all))
	}
	for _, p := range all {
		if p.TagID != "google_apis_playstore" {
			t.Errorf("%s has tag %q, want google_apis_playstore", p.Path, p.TagID)
		}
	}

	imgs, err := c.ImagesForVariant(ctx, "google_apis_playstore")
	if err != nil {
		t.Fatal(err)
	}
	var levels []string
	for _, p := range imgs {
		levels = append(levels, p.APILevelText)
	}
	if strings.Join(levels, ",") != "36,36x,35,34" {
		t.Fatalf("ImagesForVariant api levels = %v, want [36 36x 35 34]", levels)
	}
	if got := imgs[0].Archives[0].URL; got != srv.URL+"/sys-img/google_apis_playstore/arm64-v8a-36_r07.zip" {
		t.Errorf("play image archive URL = %q", got)
	}
}

func TestClientReportsHTTPErrors(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	c := &Client{BaseURL: srv.URL + "/", HTTP: srv.Client()}
	if _, err := c.Repository(context.Background()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("Repository() error = %v, want a 404", err)
	}
}
