package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	markerName   = ".droidyard-installed"
	downloadsDir = ".downloads"
)

// Marker is written as the last file of an installed package folder. A folder
// without a marker is not treated as installed.
type Marker struct {
	Path     string `json:"path"`
	Revision string `json:"revision"`
	SHA1     string `json:"sha1"`
	Time     string `json:"time"` // RFC 3339, UTC
}

// PackageDir returns the folder for a package path under sdkRoot. Each ";"
// separated part becomes one folder, so "emulator" maps to sdkRoot/emulator and
// "system-images;android-36;google_apis;arm64-v8a" maps to
// sdkRoot/system-images/android-36/google_apis/arm64-v8a.
func PackageDir(sdkRoot, pkgPath string) (string, error) {
	parts := strings.Split(pkgPath, ";")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `/\`) {
			return "", fmt.Errorf("invalid package path %q", pkgPath)
		}
	}
	return filepath.Join(append([]string{sdkRoot}, parts...)...), nil
}

// IsInstalled reports whether the package has a valid marker under sdkRoot,
// and the revision recorded in it.
func IsInstalled(sdkRoot, pkgPath string) (bool, string) {
	dir, err := PackageDir(sdkRoot, pkgPath)
	if err != nil {
		return false, ""
	}
	b, err := os.ReadFile(filepath.Join(dir, markerName))
	if err != nil {
		return false, ""
	}
	var m Marker
	if err := json.Unmarshal(b, &m); err != nil || m.Path != pkgPath {
		return false, ""
	}
	return true, m.Revision
}

// Install downloads the package archive for this host into
// sdkRoot/.downloads, checks it, and extracts it into a temporary sibling
// folder. The folder is renamed into place only once the marker is written, so
// a half-extracted package never looks installed. The downloaded zip is removed
// afterwards, whether or not the install worked.
//
// An archive URL must be absolute. Packages from Client methods already are.
// progress reports the step ("download" or "extract") with byte counts.
func Install(ctx context.Context, c *Client, pkg Package, sdkRoot string, progress func(step string, done, total int64)) error {
	if c == nil {
		c = &Client{}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := PackageDir(sdkRoot, pkg.Path)
	if err != nil {
		return err
	}
	if ok, rev := IsInstalled(sdkRoot, pkg.Path); ok && rev == pkg.Revision {
		return nil
	}

	archive, ok := PickArchive(pkg, hostOS(), hostArch())
	if !ok {
		return fmt.Errorf("%s: no archive for %s/%s", pkg.Path, hostOS(), hostArch())
	}
	zipName, err := archiveFileName(archive.URL)
	if err != nil {
		return err
	}
	report := func(step string, done, total int64) {
		if progress != nil {
			progress(step, done, total)
		}
	}

	downloads := filepath.Join(sdkRoot, downloadsDir)
	zipPath := filepath.Join(downloads, zipName)
	defer func() {
		os.Remove(zipPath)
		os.Remove(downloads) // only removes the folder when it is empty
	}()
	err = download(ctx, c.httpClient(), archive.URL, zipPath, archive.Size, archive.SHA1, func(done, total int64) {
		report("download", done, total)
	})
	if err != nil {
		return err
	}

	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, filepath.Base(dir)+".tmp-")
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(tmp)
		}
	}()
	if err := os.Chmod(tmp, 0o755); err != nil { // MkdirTemp creates 0700
		return err
	}

	err = unzip(ctx, zipPath, tmp, true, func(done, total int64) {
		report("extract", done, total)
	})
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	m := Marker{
		Path:     pkg.Path,
		Revision: pkg.Revision,
		SHA1:     archive.SHA1,
		Time:     time.Now().UTC().Format(time.RFC3339),
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, markerName), append(b, '\n'), 0o644); err != nil {
		return err
	}

	// Move any existing folder aside, so it can be restored if the swap fails.
	old := ""
	if _, err := os.Lstat(dir); err == nil {
		aside, err := os.MkdirTemp(parent, filepath.Base(dir)+".old-")
		if err != nil {
			return err
		}
		if err := os.Remove(aside); err != nil {
			return err
		}
		if err := os.Rename(dir, aside); err != nil {
			return err
		}
		old = aside
	}
	if err := os.Rename(tmp, dir); err != nil {
		if old != "" {
			os.Rename(old, dir)
		}
		return err
	}
	committed = true
	if old != "" {
		os.RemoveAll(old)
	}
	return nil
}

// archiveFileName returns the last path element of an absolute archive URL.
func archiveFileName(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", err
	}
	if !u.IsAbs() {
		return "", fmt.Errorf("archive URL %q is not absolute; fetch packages through Client", rawURL)
	}
	name := path.Base(u.Path)
	if name == "" || name == "." || name == ".." || name == "/" {
		return "", fmt.Errorf("archive URL %q has no file name", rawURL)
	}
	return name, nil
}
