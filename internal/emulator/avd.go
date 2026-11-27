package emulator

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"droidyard/internal/auth"
)

var (
	nameRE  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	imageRE = regexp.MustCompile(`^system-images;(android-[0-9]+);([a-z0-9_]+);([a-z0-9_-]+)$`)
)

// variantTags maps the image tag ids the MVP accepts to their tag.display value.
// The keys match knownVariants in internal/server/images.go, which lists the
// same tag ids for the image list.
//
// The 16 KB page tags (google_apis_ps16k, google_apis_playstore_ps16k) are
// unconfirmed: they come from the image list, not from a live repository index
// checked against a real SDK. Writing an AVD from them is tested with fake
// files only. Booting a 16 KB image has NOT been tried on a real emulator.
//
// PlayStore.enabled=false for google_apis is unconfirmed: from memory.
var variantTags = map[string]string{
	"google_apis":                 "Google APIs",
	"google_apis_playstore":       "Google Play",
	"google_apis_ps16k":           "Google APIs (16 KB pages)",
	"google_apis_playstore_ps16k": "Google Play (16 KB pages)",
}

// hasPlayStore reports whether an image tag id is a Google Play image. The Play
// Store tags all contain "playstore", including the 16 KB variants.
func hasPlayStore(tag string) bool {
	return strings.Contains(tag, "playstore")
}

// AVDSpec describes an AVD to write.
type AVDSpec struct {
	Name    string // 1 to 40 ASCII letters, digits, dash or underscore
	Image   string // for example system-images;android-35;google_apis;arm64-v8a
	Profile string // a profile ID from Profiles()
	RAMMB   int
	DiskGB  int
	Cores   int
}

// AVDInfo is one AVD found by ListAVDs.
type AVDInfo struct {
	Name   string
	Path   string // the <name>.avd folder, from the .ini file
	Target string // for example android-35
}

type imageParts struct {
	target  string // android-35
	variant string // google_apis
	abi     string // arm64-v8a
}

// parseImage splits a system image ID and rejects what the MVP cannot run.
func parseImage(id string) (imageParts, error) {
	m := imageRE.FindStringSubmatch(id)
	if m == nil {
		return imageParts{}, fmt.Errorf("image id %q must look like system-images;android-35;google_apis;arm64-v8a", id)
	}
	p := imageParts{target: m[1], variant: m[2], abi: m[3]}
	if _, ok := variantTags[p.variant]; !ok {
		return imageParts{}, fmt.Errorf("image variant %q is not supported (use google_apis or google_apis_playstore)", p.variant)
	}
	if p.abi != "arm64-v8a" {
		return imageParts{}, fmt.Errorf("image ABI %q is not supported: only arm64-v8a in this version", p.abi)
	}
	return p, nil
}

// sysdirRel is image.sysdir.1: relative to the SDK root, with a trailing slash.
func (p imageParts) sysdirRel() string {
	return "system-images/" + p.target + "/" + p.variant + "/" + p.abi + "/"
}

func validateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("AVD name %q must be 1 to 40 ASCII letters, digits, dash or underscore", name)
	}
	return nil
}

// WriteAVD writes <AVDHome>/<name>.ini and <AVDHome>/<name>.avd/config.ini. It
// never overwrites an existing AVD. The system image folder must already exist
// under the SDK root.
func WriteAVD(env Env, spec AVDSpec) error {
	if err := validateName(spec.Name); err != nil {
		return err
	}
	img, err := parseImage(spec.Image)
	if err != nil {
		return err
	}
	prof, ok := ProfileByID(spec.Profile)
	if !ok {
		return fmt.Errorf("unknown device profile %q", spec.Profile)
	}
	if spec.RAMMB < 1 || spec.DiskGB < 1 || spec.Cores < 1 {
		return errors.New("RAM, disk and cores must each be at least 1")
	}
	if env.SDKRoot == "" || env.AVDHome == "" {
		return errors.New("SDK root and AVD home must be set")
	}
	sysdir := filepath.Join(env.SDKRoot, img.sysdirRel())
	if fi, err := os.Stat(sysdir); err != nil || !fi.IsDir() {
		return fmt.Errorf("system image %s is not installed: no folder %s", spec.Image, sysdir)
	}
	avdHome, err := filepath.Abs(env.AVDHome)
	if err != nil {
		return err
	}
	if err := ensureDir(avdHome); err != nil {
		return err
	}
	iniPath := filepath.Join(avdHome, spec.Name+".ini")
	avdDir := filepath.Join(avdHome, spec.Name+".avd")
	if fileExists(iniPath) || fileExists(avdDir) {
		return fmt.Errorf("AVD %q already exists", spec.Name)
	}
	// Mkdir fails if the folder exists, so a race with another writer also
	// stops here.
	if err := os.Mkdir(avdDir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("AVD %q already exists", spec.Name)
		}
		return err
	}
	written := false
	defer func() {
		// avdDir is ours: Mkdir just created it. Remove it if the write fails.
		if !written {
			_ = os.RemoveAll(avdDir)
		}
	}()
	cfg := renderKeys(configValues(spec, img, prof))
	if err := writeNew(filepath.Join(avdDir, "config.ini"), cfg); err != nil {
		return err
	}
	// The .ini file is written last: it is what makes the AVD visible.
	if err := writeNew(iniPath, iniContent(avdHome, spec.Name, img.target)); err != nil {
		return err
	}
	written = true
	return nil
}

// configValues is the minimal config.ini that booted headless on the measured
// Mac (docs/dev/notes/android-sdk.md).
func configValues(spec AVDSpec, img imageParts, prof Profile) map[string]string {
	return map[string]string{
		"AvdId":                   spec.Name,
		"PlayStore.enabled":       strconv.FormatBool(hasPlayStore(img.variant)),
		"abi.type":                img.abi,
		"avd.ini.encoding":        "UTF-8",
		"avd.name":                spec.Name,
		"disk.dataPartition.size": fmt.Sprintf("%dG", spec.DiskGB),
		"hw.cpu.arch":             "arm64",
		"hw.cpu.ncore":            strconv.Itoa(spec.Cores),
		"hw.device.manufacturer":  "Google",
		"hw.device.name":          prof.ID,
		"hw.gpu.enabled":          "yes",
		"hw.gpu.mode":             "swiftshader_indirect",
		"hw.keyboard":             "yes",
		"hw.lcd.density":          strconv.Itoa(prof.Density),
		"hw.lcd.height":           strconv.Itoa(prof.Height),
		"hw.lcd.width":            strconv.Itoa(prof.Width),
		"hw.ramSize":              strconv.Itoa(spec.RAMMB),
		"image.sysdir.1":          img.sysdirRel(),
		"tag.display":             variantTags[img.variant],
		"tag.id":                  img.variant,
	}
}

// EnableKeyboard changes hw.keyboard=no to hw.keyboard=yes in an existing
// AVD's config.ini. With no keyboard device the emulator maps no Mac keyboard
// (measured 2026-11-26). AVDs written before this change still have the old
// line, so the server calls this before each start. It returns true when it
// changed the file. A missing config.ini or a missing key is not an error.
// Only that one line changes, and the file keeps its mode.
func EnableKeyboard(env Env, name string) (bool, error) {
	if err := validateName(name); err != nil {
		return false, err
	}
	if env.AVDHome == "" {
		return false, errors.New("AVD home must be set")
	}
	path := filepath.Join(env.AVDHome, name+".avd", "config.ini")
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	lines := strings.Split(string(b), "\n")
	changed := false
	for i, l := range lines {
		// A CRLF line keeps its \r, because only the text before it is compared.
		if strings.TrimRight(l, "\r") == "hw.keyboard=no" {
			lines[i] = strings.Replace(l, "hw.keyboard=no", "hw.keyboard=yes", 1)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	if err := auth.WriteFileAtomic(path, []byte(strings.Join(lines, "\n"))); err != nil {
		return false, err
	}
	// WriteFileAtomic creates its temp file with mode 0600. Put the old mode back.
	if err := os.Chmod(path, fi.Mode().Perm()); err != nil {
		return true, err
	}
	return true, nil
}

// renderKeys writes key=value lines sorted by key, so the output is stable.
func renderKeys(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + m[k] + "\n")
	}
	return b.String()
}

func iniContent(avdHome, name, target string) string {
	return "avd.ini.encoding=UTF-8\n" +
		"path=" + filepath.Join(avdHome, name+".avd") + "\n" +
		"target=" + target + "\n"
}

// writeNew creates path and fails if it already exists.
func writeNew(path, content string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// DeleteAVD removes <name>.ini and <name>.avd from the AVD home. The caller
// must stop the emulator first: this function does not check for a running one.
func DeleteAVD(env Env, name string) error {
	if err := validateName(name); err != nil {
		return err
	}
	iniPath := filepath.Join(env.AVDHome, name+".ini")
	avdDir := filepath.Join(env.AVDHome, name+".avd")
	if !fileExists(iniPath) && !fileExists(avdDir) {
		return fmt.Errorf("AVD %q does not exist", name)
	}
	if err := os.Remove(iniPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(avdDir)
}

// ListAVDs reads the .ini files in the AVD home. A missing AVD home is an empty
// list, not an error.
func ListAVDs(env Env) ([]AVDInfo, error) {
	entries, err := os.ReadDir(env.AVDHome)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []AVDInfo
	for _, e := range entries {
		name, isIni := strings.CutSuffix(e.Name(), ".ini")
		if e.IsDir() || !isIni || !nameRE.MatchString(name) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(env.AVDHome, e.Name()))
		if err != nil {
			return nil, err
		}
		kv := parseINI(string(b))
		out = append(out, AVDInfo{Name: name, Path: kv["path"], Target: kv["target"]})
	}
	return out, nil
}

// parseINI reads key=value lines. Blank lines and lines starting with # are
// skipped.
func parseINI(s string) map[string]string {
	kv := make(map[string]string)
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return kv
}
