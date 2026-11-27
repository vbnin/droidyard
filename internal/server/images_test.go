package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"droidyard/internal/sdk"
)

// sysImgFixture is the sys-img index sample from the sdk package tests. It
// lists arm64-v8a google_apis images for API 34, 35 and 36, all on the stable channel.
const sysImgFixture = "../sdk/testdata/sys-img-google_apis.xml"
const sysImgPath = "/sys-img/google_apis/sys-img2-3.xml"

// playImgFixture has the same shape for Google Play images, plus the odd 36x entry.
const playImgFixture = "../sdk/testdata/sys-img-google_apis_playstore.xml"
const playImgPath = "/sys-img/google_apis_playstore/sys-img2-3.xml"

// The 16 KB fixtures are the two indexes above with the 16 KB page-size entries
// added: base tag id, path ending in _ps16k. They are separate files so the sdk
// package tests keep their package counts.
const sysImg16kFixture = "../sdk/testdata/sys-img-google_apis-16k.xml"
const playImg16kFixture = "../sdk/testdata/sys-img-google_apis_playstore-16k.xml"

func readFixture(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func newImageRepo(t *testing.T) *fakeRepo {
	t.Helper()
	repo := newFakeRepo(t)
	repo.put(sysImgPath, readFixture(t, sysImgFixture))
	repo.put(playImgPath, readFixture(t, playImgFixture))
	return repo
}

// getImages calls GET /api/images and returns the decoded view.
func getImages(t *testing.T, m *Manager) imagesView {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/images", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var view imagesView
	decode(t, rec, &view)
	return view
}

func TestImagesOnlineMergesInstalledAndLocalOnly(t *testing.T) {
	repo := newImageRepo(t)
	m := newSDKManager(t, repo.URL())
	writeMarker(t, m.sdkRoot, "system-images;android-35;google_apis;arm64-v8a", "9")
	writeFile(t, filepath.Join(m.sdkRoot, "system-images", "android-35", "google_apis_playstore", "arm64-v8a", "source.properties"),
		"Pkg.Revision=9\n")
	// Not in the remote indexes: listed as local only.
	writeFile(t, filepath.Join(m.sdkRoot, "system-images", "android-33", "google_apis_playstore", "arm64-v8a", "source.properties"),
		"Pkg.Revision=9\n")

	rec := call(t, m, http.MethodGet, "/api/images", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"warning"`) {
		t.Fatalf("online response has a warning: %s", rec.Body.String())
	}
	var view imagesView
	decode(t, rec, &view)

	// Newest API level first; within a level Google Play before Google APIs.
	wantIDs := []string{
		"system-images;android-36;google_apis_playstore;arm64-v8a",
		"system-images;android-36;google_apis;arm64-v8a",
		"system-images;android-35;google_apis_playstore;arm64-v8a",
		"system-images;android-35;google_apis;arm64-v8a",
		"system-images;android-34;google_apis_playstore;arm64-v8a",
		"system-images;android-34;google_apis;arm64-v8a",
		"system-images;android-33;google_apis_playstore;arm64-v8a",
	}
	if len(view.Images) != len(wantIDs) {
		t.Fatalf("got %d images, want %d (6 remote, 1 local only): %+v", len(view.Images), len(wantIDs), view.Images)
	}
	for i, id := range wantIDs {
		if view.Images[i].ID != id {
			t.Errorf("image %d = %q, want %q", i, view.Images[i].ID, id)
		}
	}
	byID := map[string]Image{}
	for _, img := range view.Images {
		byID[img.ID] = img
	}
	remote36 := byID["system-images;android-36;google_apis;arm64-v8a"]
	if remote36.Installed || remote36.AndroidVersion != "16" || remote36.Variant != "google_apis" ||
		remote36.VariantLabel != "Google APIs" || remote36.SizeMB <= 0 {
		t.Errorf("android-36 google_apis = %+v, want not installed, version 16, label Google APIs, a size", remote36)
	}
	remote35 := byID["system-images;android-35;google_apis;arm64-v8a"]
	if !remote35.Installed || remote35.AndroidVersion != "15" {
		t.Errorf("android-35 google_apis = %+v, want installed (marker) and version 15", remote35)
	}
	play35 := byID["system-images;android-35;google_apis_playstore;arm64-v8a"]
	if !play35.Installed || play35.Variant != "google_apis_playstore" || play35.VariantLabel != "Google Play" || play35.SizeMB <= 0 {
		t.Errorf("android-35 Google Play = %+v, want installed, variant google_apis_playstore, label Google Play", play35)
	}
	local33 := byID["system-images;android-33;google_apis_playstore;arm64-v8a"]
	if !local33.Installed || local33.Variant != "google_apis_playstore" || local33.VariantLabel != "Google Play" || local33.APILevel != 33 {
		t.Errorf("local-only Google Play image = %+v, want installed with its real variant and label", local33)
	}
}

func TestImagesOfflineReturnsInstalledWithWarning(t *testing.T) {
	m := newSDKManager(t, closedURL(t))
	writeMarker(t, m.sdkRoot, "system-images;android-35;google_apis;arm64-v8a", "9")

	rec := call(t, m, http.MethodGet, "/api/images", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var view imagesView
	decode(t, rec, &view)
	if !strings.HasPrefix(view.Warning, "offline: ") {
		t.Fatalf("warning = %q, want an \"offline: \" prefix", view.Warning)
	}
	if len(view.Images) != 1 || !view.Images[0].Installed {
		t.Fatalf("images = %+v, want only the installed image", view.Images)
	}
}

// One index failing must not hide the other. The list holds what loaded, the
// warning is set, and the partial list is not cached: the next request loads
// the missing index.
func TestImagesPartialWhenOneVariantFails(t *testing.T) {
	repo := newFakeRepo(t)
	repo.put(sysImgPath, readFixture(t, sysImgFixture)) // no Google Play index yet
	m := newSDKManager(t, repo.URL())

	view := getImages(t, m)
	if !strings.HasPrefix(view.Warning, "offline: ") {
		t.Fatalf("warning = %q, want an \"offline: \" prefix", view.Warning)
	}
	if len(view.Images) != 3 {
		t.Fatalf("got %d images, want the 3 Google APIs images: %+v", len(view.Images), view.Images)
	}
	for _, img := range view.Images {
		if img.Variant != "google_apis" {
			t.Errorf("image %q has variant %q, want google_apis only", img.ID, img.Variant)
		}
	}

	repo.put(playImgPath, readFixture(t, playImgFixture))
	view = getImages(t, m)
	if view.Warning != "" {
		t.Fatalf("warning %q after the Google Play index loaded, want none (a partial list must not be cached)", view.Warning)
	}
	if len(view.Images) != 6 {
		t.Fatalf("got %d images after the retry, want 6: %+v", len(view.Images), view.Images)
	}
}

func TestImagesRemoteListIsCachedForTenMinutes(t *testing.T) {
	repo := newImageRepo(t)
	m := newSDKManager(t, repo.URL())
	clock := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	m.imgs.now = func() time.Time { return clock }

	call(t, m, http.MethodGet, "/api/images", "", nil)
	call(t, m, http.MethodGet, "/api/images", "", nil)
	if n := repo.hitCount(sysImgPath); n != 1 {
		t.Fatalf("index fetched %d times in the first minute, want 1", n)
	}

	clock = clock.Add(9 * time.Minute)
	call(t, m, http.MethodGet, "/api/images", "", nil)
	if n := repo.hitCount(sysImgPath); n != 1 {
		t.Fatalf("index fetched %d times at 9 minutes, want still 1", n)
	}

	clock = clock.Add(2 * time.Minute)
	call(t, m, http.MethodGet, "/api/images", "", nil)
	if n := repo.hitCount(sysImgPath); n != 2 {
		t.Fatalf("index fetched %d times at 11 minutes, want 2", n)
	}
	if n := repo.hitCount(playImgPath); n != 2 {
		t.Fatalf("Google Play index fetched %d times at 11 minutes, want 2", n)
	}
}

func TestImageInstallRejectsUnknownID(t *testing.T) {
	repo := newImageRepo(t)
	m := newSDKManager(t, repo.URL())

	postJSON(t, m, "/api/images/install", `{"id":"system-images;android-99;google_apis;arm64-v8a"}`, http.StatusBadRequest)
	postJSON(t, m, "/api/images/install", `{}`, http.StatusBadRequest)
	postJSON(t, m, "/api/images/install", `{not json`, http.StatusBadRequest)
}

func TestImageInstallRefusedWhenOffline(t *testing.T) {
	m := newSDKManager(t, closedURL(t))
	postJSON(t, m, "/api/images/install", `{"id":"system-images;android-35;google_apis;arm64-v8a"}`, http.StatusServiceUnavailable)
}

func TestImageInstallRefusedWhenNotEnoughSpace(t *testing.T) {
	repo := newImageRepo(t)
	m := newSDKManager(t, repo.URL())
	var asked int64
	m.enoughSpace = func(path string, need int64) (bool, error) {
		asked = need
		return false, nil
	}

	postJSON(t, m, "/api/images/install", `{"id":"system-images;android-35;google_apis;arm64-v8a"}`, http.StatusInsufficientStorage)
	if asked <= 0 {
		t.Fatalf("space was not checked, or checked with %d bytes", asked)
	}
	rec := call(t, m, http.MethodGet, "/api/tasks", "", nil)
	var out struct {
		Tasks []Task `json:"tasks"`
	}
	decode(t, rec, &out)
	if len(out.Tasks) != 0 {
		t.Fatalf("a task was queued after the space check failed: %+v", out.Tasks)
	}
}

func TestImageInstallHappyPath(t *testing.T) {
	repo := newFakeRepo(t)
	id := "system-images;android-35;google_apis;arm64-v8a"
	repo.publishIndex(sysImgPath, fakePkg{
		path: id, name: "Google APIs ARM 64 v8a System Image", rev: "9.0.0",
		api: 35, tag: "google_apis", abi: "arm64-v8a",
		// No top folder, the same as Google's image zips, so nothing is stripped.
		files: map[string]string{
			"source.properties": "Pkg.Revision=9\nAndroidVersion.ApiLevel=35\n",
			"system.img":        "fake image",
		},
	})
	m := newSDKManager(t, repo.URL())

	rec := postJSON(t, m, "/api/images/install", `{"id":"`+id+`"}`, http.StatusOK)
	var task Task
	decode(t, rec, &task)
	if task.Kind != kindInstallImage || task.State != taskQueued {
		t.Fatalf("task = %+v, want kind install-image, state queued", task)
	}
	waitForTask(t, m, task.ID, taskDone)

	if ok, rev := sdk.IsInstalled(m.sdkRoot, id); !ok || rev != "9.0.0" {
		t.Fatalf("IsInstalled = %v, %q; want true, 9.0.0", ok, rev)
	}
	if _, err := os.Stat(filepath.Join(m.sdkRoot, "system-images", "android-35", "google_apis", "arm64-v8a", "system.img")); err != nil {
		t.Fatalf("image file not extracted: %v", err)
	}
}

// A Google Play image installs into its own folder and creates an AVD that
// names its real tag id. Only the Google Play index is published here, so this
// install also runs while the Google APIs index is missing.
func TestPlayStoreImageInstallAndCreate(t *testing.T) {
	repo := newFakeRepo(t)
	id := "system-images;android-35;google_apis_playstore;arm64-v8a"
	repo.publishIndex(playImgPath, fakePkg{
		path: id, name: "Google Play ARM 64 v8a System Image", rev: "9.0.0",
		api: 35, tag: "google_apis_playstore", abi: "arm64-v8a",
		files: map[string]string{
			"source.properties": "Pkg.Revision=9\nAndroidVersion.ApiLevel=35\n",
			"system.img":        "fake image",
		},
	})
	m := newSDKManager(t, repo.URL())

	rec := postJSON(t, m, "/api/images/install", `{"id":"`+id+`"}`, http.StatusOK)
	var task Task
	decode(t, rec, &task)
	waitForTask(t, m, task.ID, taskDone)
	if ok, rev := sdk.IsInstalled(m.sdkRoot, id); !ok || rev != "9.0.0" {
		t.Fatalf("IsInstalled = %v, %q; want true, 9.0.0", ok, rev)
	}
	if _, err := os.Stat(filepath.Join(m.sdkRoot, "system-images", "android-35", "google_apis_playstore", "arm64-v8a", "system.img")); err != nil {
		t.Fatalf("Google Play image not extracted into its own folder: %v", err)
	}

	body := `{"name":"play-pixel","image":"` + id + `","profile":"pixel_6","ramMB":2048,"diskGB":6}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/create", body, nil), http.StatusOK)
	cfg, err := os.ReadFile(filepath.Join(m.emu.AVDHome, "play-pixel.avd", "config.ini"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"tag.id=google_apis_playstore\n",
		"tag.display=Google Play\n",
		"PlayStore.enabled=true\n",
		"image.sysdir.1=system-images/android-35/google_apis_playstore/arm64-v8a/\n",
	} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config.ini lacks %q:\n%s", want, cfg)
		}
	}
}

func TestArm64ImagesKeepsStableArm64Only(t *testing.T) {
	all := []sdk.Package{
		{Path: "system-images;android-35;google_apis;arm64-v8a", APILevel: 35, APILevelText: "35", ABI: "arm64-v8a", Channel: "channel-1"},
		{Path: "system-images;android-35;google_apis;arm64-v8a", APILevel: 35, APILevelText: "35", ABI: "arm64-v8a", Channel: "channel-0"},
		{Path: "system-images;android-36;google_apis;arm64-v8a", APILevel: 36, APILevelText: "36", ABI: "arm64-v8a", Channel: "channel-1"},
		{Path: "system-images;android-35;google_apis;x86_64", APILevel: 35, APILevelText: "35", ABI: "x86_64", Channel: "channel-0"},
		{Path: "system-images;android-34;google_apis;arm64-v8a", APILevel: 34, APILevelText: "34", ABI: "arm64-v8a", Channel: "channel-0"},
	}
	// The preview-only android-36 image is left out: the UI offers stable images only.
	got := arm64Images(all)
	if len(got) != 2 {
		t.Fatalf("arm64Images returned %d packages, want 2: %+v", len(got), got)
	}
	if got[0].APILevel != 35 || got[1].APILevel != 34 {
		t.Errorf("order = %d, %d; want newest first (35, 34)", got[0].APILevel, got[1].APILevel)
	}
	for _, p := range got {
		if p.Channel != "channel-0" {
			t.Errorf("%s has channel %q, want the stable channel-0", p.Path, p.Channel)
		}
	}
}

// Within one API level: Google Play, then Google APIs, then the 16 KB variants.
// The 16 KB packages carry the base tag id, as on Google's repository, so the
// variant (and the order) must come from the path.
func TestArm64ImagesOrdersPlayFirstAnd16KBLast(t *testing.T) {
	pkg := func(level int, variant, tag string) sdk.Package {
		l := strconv.Itoa(level)
		return sdk.Package{
			Path: "system-images;android-" + l + ";" + variant + ";arm64-v8a", APILevel: level, APILevelText: l,
			TagID: tag, ABI: "arm64-v8a", Channel: "channel-0",
		}
	}
	all := []sdk.Package{
		pkg(34, "google_apis_playstore", "google_apis_playstore"),
		pkg(35, "google_apis_ps16k", "google_apis"),
		pkg(35, "google_apis", "google_apis"),
		pkg(35, "google_apis_playstore_ps16k", "google_apis_playstore"),
		pkg(35, "google_apis_playstore", "google_apis_playstore"),
	}
	want := []string{
		"google_apis_playstore",
		"google_apis",
		"google_apis_playstore_ps16k",
		"google_apis_ps16k",
		"google_apis_playstore",
	}
	wantLevels := []int{35, 35, 35, 35, 34}
	got := arm64Images(all)
	if len(got) != len(want) {
		t.Fatalf("arm64Images returned %d packages, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if pathVariant(got[i]) != want[i] || got[i].APILevel != wantLevels[i] {
			t.Errorf("position %d = %d %s, want %d %s", i, got[i].APILevel, pathVariant(got[i]), wantLevels[i], want[i])
		}
	}
}

// The variant is the path's third segment, not the tag id. A path without that
// shape falls back to the tag id.
func TestPathVariant(t *testing.T) {
	cases := []struct {
		path, tag, want string
	}{
		{"system-images;android-36;google_apis_ps16k;arm64-v8a", "google_apis", "google_apis_ps16k"},
		{"system-images;android-36;google_apis_playstore_ps16k;arm64-v8a", "google_apis_playstore", "google_apis_playstore_ps16k"},
		{"system-images;android-36;google_apis;arm64-v8a", "google_apis", "google_apis"},
		{"system-images;android-36-ext19;google_apis_playstore;arm64-v8a", "google_apis_playstore", "google_apis_playstore"},
		{"emulator", "x", "x"},
		{"system-images;android-36;;arm64-v8a", "google_apis", "google_apis"},
	}
	for _, c := range cases {
		if got := pathVariant(sdk.Package{Path: c.path, TagID: c.tag}); got != c.want {
			t.Errorf("pathVariant(%q, tag %q) = %q, want %q", c.path, c.tag, got, c.want)
		}
	}
}

func TestVariantLabels(t *testing.T) {
	cases := map[string]string{
		"google_apis_playstore":       "Google Play",
		"google_apis":                 "Google APIs",
		"google_apis_playstore_ps16k": "Google Play (16 KB pages)",
		"google_apis_ps16k":           "Google APIs (16 KB pages)",
		"google_atd":                  "google_atd", // unknown: shown by its own id
	}
	for variant, want := range cases {
		if got := variantLabel(variant); got != want {
			t.Errorf("variantLabel(%q) = %q, want %q", variant, got, want)
		}
	}
}

// Google's 16 KB page-size images keep the base tag id in the index. Each one
// must still get its own variant and label, so API 36 and 35 never show two rows
// called "Google Play" (or two called "Google APIs"). Order: Google Play, Google
// APIs, then the 16 KB ones, newest API level first.
func TestImagesSixteenKBVariantsHaveOwnLabels(t *testing.T) {
	repo := newFakeRepo(t)
	repo.put(sysImgPath, readFixture(t, sysImg16kFixture))
	repo.put(playImgPath, readFixture(t, playImg16kFixture))
	m := newSDKManager(t, repo.URL())
	installedID := "system-images;android-36;google_apis_ps16k;arm64-v8a"
	writeMarker(t, m.sdkRoot, installedID, "9")

	view := getImages(t, m)
	if view.Warning != "" {
		t.Fatalf("warning = %q, want none", view.Warning)
	}

	type row struct{ id, variant, label string }
	mk := func(level int, variant, label string) row {
		return row{"system-images;android-" + strconv.Itoa(level) + ";" + variant + ";arm64-v8a", variant, label}
	}
	var want []row
	for _, level := range []int{36, 35} {
		want = append(want,
			mk(level, "google_apis_playstore", "Google Play"),
			mk(level, "google_apis", "Google APIs"),
			mk(level, "google_apis_playstore_ps16k", "Google Play (16 KB pages)"),
			mk(level, "google_apis_ps16k", "Google APIs (16 KB pages)"))
	}
	want = append(want, mk(34, "google_apis_playstore", "Google Play"), mk(34, "google_apis", "Google APIs"))

	if len(view.Images) != len(want) {
		t.Fatalf("got %d images, want %d: %+v", len(view.Images), len(want), view.Images)
	}
	for i, w := range want {
		img := view.Images[i]
		if img.ID != w.id || img.Variant != w.variant || img.VariantLabel != w.label {
			t.Errorf("row %d = %q variant %q label %q, want %q variant %q label %q",
				i, img.ID, img.Variant, img.VariantLabel, w.id, w.variant, w.label)
		}
		if img.Installed != (img.ID == installedID) {
			t.Errorf("row %d (%s) installed = %v, want %v", i, img.ID, img.Installed, img.ID == installedID)
		}
	}
}

// The real index has minor releases and extension levels (36.1, 36x, 37.0).
// arm64Images must keep only the plain-integer API levels.
func TestArm64ImagesKeepsPlainAPILevelsOnly(t *testing.T) {
	f, err := os.Open("../sdk/testdata/sys-img-odd-apilevel.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	all, err := sdk.ParseRepository(f)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	got := arm64Images(all)
	if len(got) != 1 {
		t.Fatalf("arm64Images returned %d packages, want 1 (android-36 only): %+v", len(got), got)
	}
	if got[0].Path != "system-images;android-36;google_apis;arm64-v8a" || got[0].APILevelText != "36" {
		t.Errorf("kept %q (api text %q), want android-36 with api text \"36\"", got[0].Path, got[0].APILevelText)
	}
}

// The Google Play fixture has a 36x entry next to 36, 35 and 34. Only the three
// plain levels are offered.
func TestArm64ImagesPlayStoreKeepsPlainAPILevelsOnly(t *testing.T) {
	f, err := os.Open(playImgFixture)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	all, err := sdk.ParseRepository(f)
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	got := arm64Images(all)
	if len(got) != 3 {
		t.Fatalf("arm64Images returned %d packages, want 3 (36, 35, 34): %+v", len(got), got)
	}
	for i, level := range []int{36, 35, 34} {
		if got[i].APILevel != level || got[i].TagID != "google_apis_playstore" {
			t.Errorf("position %d = level %d tag %q, want level %d google_apis_playstore", i, got[i].APILevel, got[i].TagID, level)
		}
	}
}

func TestAndroidVersionNames(t *testing.T) {
	cases := map[int]string{34: "14", 35: "15", 36: "16", 29: "10", 99: ""}
	for level, want := range cases {
		if got := androidVersion(level); got != want {
			t.Errorf("androidVersion(%d) = %q, want %q", level, got, want)
		}
	}
}

// Sanity check that the image list round-trips through the JSON contract keys.
func TestImageJSONUsesContractKeys(t *testing.T) {
	b, err := json.Marshal(Image{ID: "x", APILevel: 35, AndroidVersion: "15", Variant: "google_apis", VariantLabel: "Google APIs", ABI: "arm64-v8a", SizeMB: 1790, Installed: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"id"`, `"apiLevel"`, `"androidVersion"`, `"variant"`, `"variantLabel"`, `"abi"`, `"sizeMB"`, `"installed"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("Image JSON %s lacks %s", b, key)
		}
	}
}

// installImageForTest marks id as installed under m.sdkRoot and returns its folder.
func installImageForTest(t *testing.T, m *Manager, id string) string {
	t.Helper()
	writeMarker(t, m.sdkRoot, id, "9.0.0")
	dir, err := sdk.PackageDir(m.sdkRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

const deleteTestImage = "system-images;android-35;google_apis;arm64-v8a"

func TestImageDeleteRemovesOnlyThatFolder(t *testing.T) {
	repo := newImageRepo(t)
	m := newSDKManager(t, repo.URL())
	dir := installImageForTest(t, m, deleteTestImage)
	other := installImageForTest(t, m, "system-images;android-34;google_apis;arm64-v8a")

	if !listedInstalled(t, m, deleteTestImage) {
		t.Fatal("image is not listed as installed before the delete")
	}
	rec := postJSON(t, m, "/api/images/delete", `{"id":"`+deleteTestImage+`"}`, http.StatusOK)
	var out struct {
		ID      string `json:"id"`
		Deleted bool   `json:"deleted"`
	}
	decode(t, rec, &out)
	if out.ID != deleteTestImage || !out.Deleted {
		t.Fatalf("body = %+v, want id %q and deleted true", out, deleteTestImage)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("image folder still exists after delete (stat error %v)", err)
	}
	if listedInstalled(t, m, deleteTestImage) {
		t.Fatal("image is still listed as installed after delete")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("a different installed image was touched: %v", err)
	}
}

func TestImageDeleteRejectsBadJSONAndMissingID(t *testing.T) {
	m := newSDKManager(t, closedURL(t))
	postJSON(t, m, "/api/images/delete", `{not json`, http.StatusBadRequest)
	postJSON(t, m, "/api/images/delete", `{}`, http.StatusBadRequest)
	postJSON(t, m, "/api/images/delete", `{"id":""}`, http.StatusBadRequest)
}

func TestImageDeleteRejectsBadOrNotInstalledID(t *testing.T) {
	m := newSDKManager(t, closedURL(t))
	for _, id := range []string{
		"system-images;android-35;google_apis",           // three parts
		"system-images;android-x;google_apis;arm64-v8a",  // API level is not a number
		"system-images;android-35;../x;arm64-v8a",        // path segment
		"system-images;android-35;google_apis;arm64-v8a", // valid shape, not installed
	} {
		rec := postJSON(t, m, "/api/images/delete", `{"id":"`+id+`"}`, http.StatusNotFound)
		if !strings.Contains(rec.Body.String(), "image is not installed") {
			t.Fatalf("id %q: body %s, want \"image is not installed\"", id, rec.Body.String())
		}
	}
}

func TestImageDeleteRefusedWhenDeviceUsesImage(t *testing.T) {
	m := newSDKManager(t, closedURL(t))
	dir := installImageForTest(t, m, deleteTestImage)
	m.devices = []Device{{ID: "d-img001", Name: "pixel", Image: deleteTestImage}}

	postJSON(t, m, "/api/images/delete", `{"id":"`+deleteTestImage+`"}`, http.StatusConflict)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("image folder was removed although a device uses it: %v", err)
	}
}

func TestImageDeleteRefusedWhileInstallInProgress(t *testing.T) {
	m := newSDKManager(t, closedURL(t))
	dir := installImageForTest(t, m, deleteTestImage)
	// A task that waits until the test ends. Its key is the one an install of this image uses.
	m.enqueue(kindInstallImage, "Install Android 35 google_apis image", "install-image:"+deleteTestImage,
		func(ctx context.Context, _ func(string, int64, int64)) error {
			<-ctx.Done()
			return ctx.Err()
		})

	postJSON(t, m, "/api/images/delete", `{"id":"`+deleteTestImage+`"}`, http.StatusConflict)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("image folder was removed during an install: %v", err)
	}
}

// listedInstalled reports whether GET /api/images lists id with installed true.
func listedInstalled(t *testing.T, m *Manager, id string) bool {
	t.Helper()
	for _, img := range getImages(t, m).Images {
		if img.ID == id {
			return img.Installed
		}
	}
	return false
}
