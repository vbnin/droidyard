package server

import (
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"droidyard/internal/sdk"
)

// maxProbeBytes caps how much of a metadata file the probe reads.
const maxProbeBytes = 1 << 20

// probeResult is what the probe found for one package under the SDK folder.
type probeResult struct {
	Installed bool
	Version   string
}

// probeEmulator reports whether the emulator is installed under sdkRoot.
// DroidYard's own marker is checked first. A folder made by Google's
// sdkmanager has no marker, so its package.xml (or source.properties) is read.
func probeEmulator(sdkRoot string) probeResult {
	if ok, rev := sdk.IsInstalled(sdkRoot, "emulator"); ok {
		return probeResult{Installed: true, Version: rev}
	}
	dir := filepath.Join(sdkRoot, "emulator")
	if rev, ok := revisionFromPackageXML(filepath.Join(dir, "package.xml")); ok {
		return probeResult{Installed: true, Version: rev}
	}
	return probeFromProperties(filepath.Join(dir, "source.properties"))
}

// probePlatformTools is probeEmulator for platform-tools. DroidYard's marker
// is checked first, then Google's source.properties.
func probePlatformTools(sdkRoot string) probeResult {
	if ok, rev := sdk.IsInstalled(sdkRoot, "platform-tools"); ok {
		return probeResult{Installed: true, Version: rev}
	}
	return probeFromProperties(filepath.Join(sdkRoot, "platform-tools", "source.properties"))
}

// revisionFromPackageXML returns the revision in a Google package.xml as
// major.minor.micro. The revision element sits inside a generated repository
// document with a namespace prefix, so the first element named "revision" is
// used, wherever it is nested.
func revisionFromPackageXML(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	dec := xml.NewDecoder(io.LimitReader(f, maxProbeBytes))
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "revision" {
			continue
		}
		var rev struct {
			Major int `xml:"major"`
			Minor int `xml:"minor"`
			Micro int `xml:"micro"`
		}
		if err := dec.DecodeElement(&rev, &start); err != nil || rev.Major == 0 {
			return "", false
		}
		return fmt.Sprintf("%d.%d.%d", rev.Major, rev.Minor, rev.Micro), true
	}
}

// probeFromProperties reads Pkg.Revision from a Google source.properties file.
func probeFromProperties(path string) probeResult {
	rev := readProperties(path)["Pkg.Revision"]
	if rev == "" {
		return probeResult{}
	}
	return probeResult{Installed: true, Version: rev}
}

// readProperties parses a Java-style key=value file. Escapes are not decoded,
// which is enough for the keys the probe reads.
func readProperties(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()

	b, _ := io.ReadAll(io.LimitReader(f, maxProbeBytes))
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

// localImage is one system image folder under sdkRoot/system-images.
type localImage struct {
	ID       string // for example system-images;android-35;google_apis_playstore;arm64-v8a
	APILevel int
	Variant  string // the folder name, which is also the path the AVD uses
	ABI      string
	Dir      string
}

// scanLocalImages lists every installed system image under sdkRoot, of any
// variant and ABI. An image counts when it has DroidYard's marker or Google's
// source.properties file.
func scanLocalImages(sdkRoot string) []localImage {
	var out []localImage
	root := filepath.Join(sdkRoot, "system-images")
	for _, apiName := range subdirs(root) {
		apiLevel, ok := apiLevelOf(apiName)
		if !ok {
			continue
		}
		for _, variant := range subdirs(filepath.Join(root, apiName)) {
			for _, abi := range subdirs(filepath.Join(root, apiName, variant)) {
				dir := filepath.Join(root, apiName, variant, abi)
				id := strings.Join([]string{"system-images", apiName, variant, abi}, ";")
				marked, _ := sdk.IsInstalled(sdkRoot, id)
				if !marked && !fileExists(filepath.Join(dir, "source.properties")) {
					continue
				}
				out = append(out, localImage{
					ID:       id,
					APILevel: apiLevel,
					Variant:  variant,
					ABI:      abi,
					Dir:      dir,
				})
			}
		}
	}
	return out
}

// subdirs returns the sorted names of the folders in dir. Scratch folders that
// sdk.Install creates while it works are skipped, so a half-extracted image
// never looks installed.
func subdirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.Contains(name, ".tmp-") || strings.Contains(name, ".old-") {
			continue
		}
		out = append(out, name)
	}
	return out
}

// apiLevelOf parses a folder name such as "android-35".
func apiLevelOf(dirName string) (int, bool) {
	rest, ok := strings.CutPrefix(dirName, "android-")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n > 0
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
