package emulator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const googleAPIsImage = "system-images;android-35;google_apis;arm64-v8a"

// goldenConfig is config.ini for pixel-test: pixel_6, google_apis, 4 cores,
// 2048 MB RAM, 6 GB data partition. Keys are sorted, as renderKeys writes them.
const goldenConfig = `AvdId=pixel-test
PlayStore.enabled=false
abi.type=arm64-v8a
avd.ini.encoding=UTF-8
avd.name=pixel-test
disk.dataPartition.size=6G
hw.cpu.arch=arm64
hw.cpu.ncore=4
hw.device.manufacturer=Google
hw.device.name=pixel_6
hw.gpu.enabled=yes
hw.gpu.mode=swiftshader_indirect
hw.keyboard=yes
hw.lcd.density=420
hw.lcd.height=2400
hw.lcd.width=1080
hw.ramSize=2048
image.sysdir.1=system-images/android-35/google_apis/arm64-v8a/
tag.display=Google APIs
tag.id=google_apis
`

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWriteAVDGolden(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")

	avdDir := filepath.Join(f.env.AVDHome, "pixel-test.avd")
	if got := readFile(t, filepath.Join(avdDir, "config.ini")); got != goldenConfig {
		t.Fatalf("config.ini mismatch\n--- got ---\n%s\n--- want ---\n%s", got, goldenConfig)
	}
	wantIni := "avd.ini.encoding=UTF-8\n" +
		"path=" + avdDir + "\n" +
		"target=android-35\n"
	if got := readFile(t, filepath.Join(f.env.AVDHome, "pixel-test.ini")); got != wantIni {
		t.Fatalf("pixel-test.ini = %q, want %q", got, wantIni)
	}
}

func TestWriteAVDPlayStoreVariant(t *testing.T) {
	f := newFixture(t)
	err := WriteAVD(f.env, AVDSpec{Name: "play", Image: "system-images;android-35;google_apis_playstore;arm64-v8a", Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4})
	if err != nil {
		t.Fatalf("WriteAVD: %v", err)
	}
	cfg := readFile(t, filepath.Join(f.env.AVDHome, "play.avd", "config.ini"))
	for _, line := range []string{
		"PlayStore.enabled=true\n",
		"tag.id=google_apis_playstore\n",
		"tag.display=Google Play\n",
		"image.sysdir.1=system-images/android-35/google_apis_playstore/arm64-v8a/\n",
	} {
		if !strings.Contains(cfg, line) {
			t.Errorf("config.ini lacks %q", line)
		}
	}
}

func TestWriteAVDRefusesOverwrite(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	before := readFile(t, filepath.Join(f.env.AVDHome, "pixel-test.avd", "config.ini"))

	err := WriteAVD(f.env, AVDSpec{Name: "pixel-test", Image: googleAPIsImage, Profile: "pixel_7", RAMMB: 1024, DiskGB: 4, Cores: 2})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second WriteAVD err = %v, want already exists", err)
	}
	if after := readFile(t, filepath.Join(f.env.AVDHome, "pixel-test.avd", "config.ini")); after != before {
		t.Fatal("existing config.ini was changed by a refused write")
	}
}

func TestWriteAVDMissingImage(t *testing.T) {
	f := newFixture(t)
	err := WriteAVD(f.env, AVDSpec{Name: "x", Image: "system-images;android-36;google_apis;arm64-v8a", Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4})
	if err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("err = %v, want a not-installed error", err)
	}
	if fileExists(filepath.Join(f.env.AVDHome, "x.ini")) || fileExists(filepath.Join(f.env.AVDHome, "x.avd")) {
		t.Fatal("a refused write left files behind")
	}
}

func TestWriteAVDValidation(t *testing.T) {
	f := newFixture(t)
	good := AVDSpec{Name: "ok", Image: googleAPIsImage, Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4}
	cases := map[string]func(s *AVDSpec){
		"empty name":        func(s *AVDSpec) { s.Name = "" },
		"41-char name":      func(s *AVDSpec) { s.Name = strings.Repeat("a", 41) },
		"space in name":     func(s *AVDSpec) { s.Name = "a b" },
		"path in name":      func(s *AVDSpec) { s.Name = "../x" },
		"non-ASCII name":    func(s *AVDSpec) { s.Name = "café" },
		"short image id":    func(s *AVDSpec) { s.Image = "system-images;android-35;google_apis" },
		"image path escape": func(s *AVDSpec) { s.Image = "system-images;android-35;google_apis;arm64-v8a/../x" },
		"x86_64 image":      func(s *AVDSpec) { s.Image = "system-images;android-35;google_apis;x86_64" },
		"unknown variant":   func(s *AVDSpec) { s.Image = "system-images;android-35;default;arm64-v8a" },
		"unknown profile":   func(s *AVDSpec) { s.Profile = "nope" },
		"zero RAM":          func(s *AVDSpec) { s.RAMMB = 0 },
		"zero disk":         func(s *AVDSpec) { s.DiskGB = 0 },
		"zero cores":        func(s *AVDSpec) { s.Cores = 0 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			spec := good
			mutate(&spec)
			if err := WriteAVD(f.env, spec); err == nil {
				t.Fatal("WriteAVD accepted an invalid spec")
			}
		})
	}
	if entries, _ := os.ReadDir(f.env.AVDHome); len(entries) != 0 {
		t.Fatalf("invalid specs left %d entries in the AVD home", len(entries))
	}
}

func TestListAndDeleteAVD(t *testing.T) {
	f := newFixture(t)
	if got, err := ListAVDs(f.env); err != nil || len(got) != 0 {
		t.Fatalf("ListAVDs on a missing home = %v, %v; want empty", got, err)
	}
	f.makeAVD(t, "alpha")
	f.makeAVD(t, "beta")

	list, err := ListAVDs(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "beta" {
		t.Fatalf("ListAVDs = %+v", list)
	}
	if list[0].Target != "android-35" || list[0].Path != filepath.Join(f.env.AVDHome, "alpha.avd") {
		t.Fatalf("ListAVDs[0] = %+v", list[0])
	}

	if err := DeleteAVD(f.env, "alpha"); err != nil {
		t.Fatalf("DeleteAVD: %v", err)
	}
	if fileExists(filepath.Join(f.env.AVDHome, "alpha.ini")) || fileExists(filepath.Join(f.env.AVDHome, "alpha.avd")) {
		t.Fatal("DeleteAVD left files behind")
	}
	if !fileExists(filepath.Join(f.env.AVDHome, "beta.avd", "config.ini")) {
		t.Fatal("DeleteAVD removed another AVD")
	}
	if err := DeleteAVD(f.env, "alpha"); err == nil {
		t.Fatal("deleting a missing AVD did not fail")
	}
	if err := DeleteAVD(f.env, "../beta"); err == nil {
		t.Fatal("DeleteAVD accepted a path")
	}
}

// TestWriteAVDEveryAcceptedTag writes an AVD from each image tag id that the
// image list shows, and checks the config.ini lines each one produces. The
// 16 KB tags have no fixture in the fake SDK, so their system image folder is
// created here.
func TestWriteAVDEveryAcceptedTag(t *testing.T) {
	cases := []struct {
		tag, display, playStore string
	}{
		{"google_apis", "Google APIs", "false"},
		{"google_apis_playstore", "Google Play", "true"},
		{"google_apis_ps16k", "Google APIs (16 KB pages)", "false"},
		{"google_apis_playstore_ps16k", "Google Play (16 KB pages)", "true"},
	}
	for _, tc := range cases {
		t.Run(tc.tag, func(t *testing.T) {
			f := newFixture(t)
			image := "system-images;android-36;" + tc.tag + ";arm64-v8a"
			sysdir := filepath.Join(f.env.SDKRoot, "system-images", "android-36", tc.tag, "arm64-v8a")
			if err := os.MkdirAll(sysdir, 0o755); err != nil {
				t.Fatal(err)
			}
			err := WriteAVD(f.env, AVDSpec{Name: "tagged", Image: image, Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4})
			if err != nil {
				t.Fatalf("WriteAVD: %v", err)
			}
			cfg := readFile(t, filepath.Join(f.env.AVDHome, "tagged.avd", "config.ini"))
			for _, line := range []string{
				"PlayStore.enabled=" + tc.playStore + "\n",
				"tag.id=" + tc.tag + "\n",
				"tag.display=" + tc.display + "\n",
				"image.sysdir.1=system-images/android-36/" + tc.tag + "/arm64-v8a/\n",
			} {
				if !strings.Contains(cfg, line) {
					t.Errorf("config.ini lacks %q\n%s", line, cfg)
				}
			}
			ini := readFile(t, filepath.Join(f.env.AVDHome, "tagged.ini"))
			if !strings.Contains(ini, "target=android-36\n") {
				t.Errorf("tagged.ini lacks target=android-36:\n%s", ini)
			}
		})
	}
}

// TestWriteAVDRejectsUnknownTag keeps the same error for any tag id the app does
// not list, including a 16 KB-looking id that is not in the list.
func TestWriteAVDRejectsUnknownTag(t *testing.T) {
	f := newFixture(t)
	for _, tag := range []string{"google_apis_ps", "google_apis_ps16", "google_apis_ps16k_x", "default_ps16k", "google_tv"} {
		image := "system-images;android-35;" + tag + ";arm64-v8a"
		err := WriteAVD(f.env, AVDSpec{Name: "nope", Image: image, Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4})
		want := "image variant \"" + tag + "\" is not supported (use google_apis or google_apis_playstore)"
		if err == nil || err.Error() != want {
			t.Errorf("%s: err = %v, want %q", tag, err, want)
		}
	}
	if entries, _ := os.ReadDir(f.env.AVDHome); len(entries) != 0 {
		t.Fatalf("rejected tags left %d entries in the AVD home", len(entries))
	}
}

// TestWriteAVDPS16KEndToEnd creates a device from a 16 KB image the way the
// server does: install folder present, WriteAVD, then ListAVDs reads it back.
// Booting a 16 KB image has NOT been tried on a real emulator (unconfirmed).
func TestWriteAVDPS16KEndToEnd(t *testing.T) {
	f := newFixture(t)
	image := "system-images;android-36;google_apis_ps16k;arm64-v8a"
	sysdir := filepath.Join(f.env.SDKRoot, "system-images", "android-36", "google_apis_ps16k", "arm64-v8a")

	// Before the image is installed the write is refused, as for any image.
	err := WriteAVD(f.env, AVDSpec{Name: "ps16k", Image: image, Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4})
	if err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("before install: err = %v, want a not-installed error", err)
	}

	if err := os.MkdirAll(sysdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteAVD(f.env, AVDSpec{Name: "ps16k", Image: image, Profile: "pixel_6", RAMMB: 2048, DiskGB: 6, Cores: 4}); err != nil {
		t.Fatalf("WriteAVD from a ps16k image: %v", err)
	}
	list, err := ListAVDs(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != "ps16k" || list[0].Target != "android-36" ||
		list[0].Path != filepath.Join(f.env.AVDHome, "ps16k.avd") {
		t.Fatalf("ListAVDs = %+v", list)
	}
	cfg := readFile(t, filepath.Join(f.env.AVDHome, "ps16k.avd", "config.ini"))
	for _, line := range []string{
		"tag.id=google_apis_ps16k\n",
		"tag.display=Google APIs (16 KB pages)\n",
		"PlayStore.enabled=false\n",
		"image.sysdir.1=system-images/android-36/google_apis_ps16k/arm64-v8a/\n",
	} {
		if !strings.Contains(cfg, line) {
			t.Errorf("config.ini lacks %q", line)
		}
	}
}

// keyboardFixture writes <AVDHome>/<name>.avd/config.ini with content and mode.
func keyboardFixture(t *testing.T, env Env, name, content string, mode os.FileMode) string {
	t.Helper()
	dir := filepath.Join(env.AVDHome, name+".avd")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.ini")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEnableKeyboardRewritesOldAVD(t *testing.T) {
	env := Env{AVDHome: t.TempDir()}
	before := "AvdId=old\nhw.keyboard=no\n# hw.keyboard=no\nhw.lcd.width=1080\n"
	path := keyboardFixture(t, env, "old", before, 0o640)

	changed, err := EnableKeyboard(env, "old")
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("changed = false, want true")
	}
	want := "AvdId=old\nhw.keyboard=yes\n# hw.keyboard=no\nhw.lcd.width=1080\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("config.ini = %q, want %q", got, want)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want 0640", fi.Mode().Perm())
	}
}

func TestEnableKeyboardCRLF(t *testing.T) {
	env := Env{AVDHome: t.TempDir()}
	path := keyboardFixture(t, env, "crlf", "hw.keyboard=no\r\nAvdId=crlf\r\n", 0o644)
	changed, err := EnableKeyboard(env, "crlf")
	if err != nil || !changed {
		t.Fatalf("changed = %v, err = %v; want true, nil", changed, err)
	}
	if got := readFile(t, path); got != "hw.keyboard=yes\r\nAvdId=crlf\r\n" {
		t.Fatalf("config.ini = %q", got)
	}
}

func TestEnableKeyboardLeavesOtherFilesAlone(t *testing.T) {
	env := Env{AVDHome: t.TempDir()}
	yes := keyboardFixture(t, env, "yes", "hw.keyboard=yes\n", 0o644)
	nokey := keyboardFixture(t, env, "nokey", "AvdId=nokey\nhw.keyboard=nope\n", 0o644)
	for _, tc := range []struct{ name, path, content string }{
		{"yes", yes, "hw.keyboard=yes\n"},
		{"nokey", nokey, "AvdId=nokey\nhw.keyboard=nope\n"},
	} {
		changed, err := EnableKeyboard(env, tc.name)
		if err != nil || changed {
			t.Fatalf("%s: changed = %v, err = %v; want false, nil", tc.name, changed, err)
		}
		if got := readFile(t, tc.path); got != tc.content {
			t.Fatalf("%s: config.ini changed to %q", tc.name, got)
		}
	}
}

func TestEnableKeyboardMissingFileIsIgnored(t *testing.T) {
	env := Env{AVDHome: t.TempDir()}
	changed, err := EnableKeyboard(env, "gone")
	if err != nil || changed {
		t.Fatalf("changed = %v, err = %v; want false, nil", changed, err)
	}
	if _, err := os.Stat(filepath.Join(env.AVDHome, "gone.avd")); !os.IsNotExist(err) {
		t.Fatalf("EnableKeyboard created a folder: %v", err)
	}
}
