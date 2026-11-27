package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"droidyard/internal/sdk"
)

const (
	imageCacheTTL = 10 * time.Minute
	// remoteTimeout keeps a hung network from holding a request forever.
	remoteTimeout = 20 * time.Second
	// stableChannel is the channel ref of the stable packages in the index.
	stableChannel = "channel-0"
	imageABI      = "arm64-v8a"
)

// imageVariants are the repository indexes the image list is built from. Each
// index is fetched on its own, so one failing does not hide the other.
var imageVariants = []string{"google_apis", "google_apis_playstore"}

// knownVariants lists the image variants the UI names, in display order: Google
// Play before Google APIs, and the 16 KB page variants last. A variant is the
// folder of an image path (system-images;android-N;<variant>;<abi>). Google's
// 16 KB images keep the base tag id in the index, so the variant is read from
// the path, not the tag id. An unknown variant is shown by its own id and sorts
// after the known ones.
var knownVariants = []struct{ tag, label string }{
	{"google_apis_playstore", "Google Play"},
	{"google_apis", "Google APIs"},
	{"google_apis_playstore_ps16k", "Google Play (16 KB pages)"},
	{"google_apis_ps16k", "Google APIs (16 KB pages)"},
}

// variantLabel is the plain name of a variant, for the UI.
func variantLabel(variant string) string {
	for _, v := range knownVariants {
		if v.tag == variant {
			return v.label
		}
	}
	return variant
}

// variantRank is the position of a variant in knownVariants; unknown variants rank last.
func variantRank(variant string) int {
	for i, v := range knownVariants {
		if v.tag == variant {
			return i
		}
	}
	return len(knownVariants)
}

// pathVariant is the variant of a remote package: the third segment of its path
// (system-images;android-36;google_apis_ps16k;arm64-v8a). A path without that
// shape falls back to the tag id.
func pathVariant(p sdk.Package) string {
	parts := strings.Split(p.Path, ";")
	if len(parts) == 4 && parts[2] != "" {
		return parts[2]
	}
	return p.TagID
}

// androidReleases maps an API level to its Android release name. A level
// missing from this table is reported with an empty androidVersion.
var androidReleases = map[int]string{
	29: "10",
	30: "11",
	31: "12",
	32: "12L",
	33: "13",
	34: "14",
	35: "15",
	36: "16",
	37: "17",
}

// Image is one system image, as GET /api/images reports it.
type Image struct {
	ID             string `json:"id"`
	APILevel       int    `json:"apiLevel"`
	AndroidVersion string `json:"androidVersion"`
	Variant        string `json:"variant"`
	VariantLabel   string `json:"variantLabel"`
	ABI            string `json:"abi"`
	SizeMB         int64  `json:"sizeMB"`
	Installed      bool   `json:"installed"`
}

// imagesView is the body of GET /api/images. Warning is set when the remote
// list could not be fetched, and only the installed images are listed.
type imagesView struct {
	Images  []Image `json:"images"`
	Warning string  `json:"warning,omitempty"`
}

// imageCache holds the last good remote image list for imageCacheTTL. A failed
// fetch is not cached, so the next request tries again.
type imageCache struct {
	mu      sync.Mutex
	pkgs    []sdk.Package
	fetched time.Time
	now     func() time.Time // time.Now when nil; tests replace it
}

func (c *imageCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// sdkClient returns the repository client for this Manager. An empty
// RepoBaseURL means Google's public repository.
func (m *Manager) sdkClient() *sdk.Client {
	return &sdk.Client{BaseURL: m.repoBaseURL}
}

// remoteImages returns the arm64 images of every index in imageVariants, cached
// for imageCacheTTL. When one index fails, the images of the others are still
// returned, with that index's error. A partial list is not cached, so the next
// request tries the missing index again.
func (m *Manager) remoteImages(ctx context.Context) ([]sdk.Package, error) {
	c := &m.imgs
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.clock()
	if !c.fetched.IsZero() && now.Sub(c.fetched) < imageCacheTTL {
		return c.pkgs, nil
	}
	var all []sdk.Package
	var firstErr error
	for _, variant := range imageVariants {
		pkgs, err := m.fetchVariant(ctx, variant)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		all = append(all, pkgs...)
	}
	if firstErr != nil {
		return arm64Images(all), firstErr
	}
	c.pkgs = arm64Images(all)
	c.fetched = now
	return c.pkgs, nil
}

// fetchVariant downloads one repository image index, with its own timeout.
func (m *Manager) fetchVariant(ctx context.Context, variant string) ([]sdk.Package, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	return m.sdkClient().Images(ctx, variant)
}

// arm64Images keeps the stable arm64-v8a packages, one per image path. The
// index also lists beta, dev and canary channels; those are left out so the UI
// never offers a preview image (decision 2026-11-23). The result is newest API
// level first, then Google Play, Google APIs and the 16 KB variants, by path.
func arm64Images(all []sdk.Package) []sdk.Package {
	best := make(map[string]sdk.Package)
	for _, p := range all {
		if p.ABI != imageABI || p.Channel != stableChannel {
			continue
		}
		// minor SDK releases (36.1) are not offered in the MVP: AVD naming and the UI assume integer API levels
		if p.APILevelText != strconv.Itoa(p.APILevel) {
			continue
		}
		best[p.Path] = p
	}
	out := make([]sdk.Package, 0, len(best))
	for _, p := range best {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].APILevel != out[j].APILevel {
			return out[i].APILevel > out[j].APILevel
		}
		if ri, rj := variantRank(pathVariant(out[i])), variantRank(pathVariant(out[j])); ri != rj {
			return ri < rj
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// mergeImages joins the remote list with the installed images. A remote image
// that is installed locally is marked installed. An installed image that the
// remote list does not have is still listed, with its size measured from disk.
func mergeImages(remote []sdk.Package, local []localImage) []Image {
	out := []Image{}
	localIDs := make(map[string]bool, len(local))
	for _, l := range local {
		localIDs[l.ID] = true
	}
	remoteIDs := make(map[string]bool, len(remote))
	for _, p := range remote {
		remoteIDs[p.Path] = true
		variant := pathVariant(p)
		img := Image{
			ID:             p.Path,
			APILevel:       p.APILevel,
			AndroidVersion: androidVersion(p.APILevel),
			Variant:        variant,
			VariantLabel:   variantLabel(variant),
			ABI:            p.ABI,
			Installed:      localIDs[p.Path],
		}
		if a, ok := sdk.PickArchive(p, hostOSName(), runtime.GOARCH); ok {
			img.SizeMB = a.Size >> 20
		}
		out = append(out, img)
	}
	for _, l := range local {
		if remoteIDs[l.ID] {
			continue
		}
		out = append(out, Image{
			ID:             l.ID,
			APILevel:       l.APILevel,
			AndroidVersion: androidVersion(l.APILevel),
			Variant:        l.Variant,
			VariantLabel:   variantLabel(l.Variant),
			ABI:            l.ABI,
			SizeMB:         dirSizeMB(l.Dir),
			Installed:      true,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].APILevel != out[j].APILevel {
			return out[i].APILevel > out[j].APILevel
		}
		if ri, rj := variantRank(out[i].Variant), variantRank(out[j].Variant); ri != rj {
			return ri < rj
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func androidVersion(apiLevel int) string {
	return androidReleases[apiLevel]
}

// hostOSName is the host name the SDK repository uses in its archive entries.
func hostOSName() string {
	if runtime.GOOS == "darwin" {
		return "macosx"
	}
	return runtime.GOOS
}

// dirSizeMB adds up the file sizes under dir, in whole megabytes. Entries that
// cannot be read are skipped.
func dirSizeMB(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total >> 20
}

// shortReason turns a fetch error into a short phrase for the UI.
func shortReason(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return "cannot reach Google's package repository"
	}
	msg := err.Error()
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return msg
}

// handleImages serves GET /api/images. A failed remote fetch is not an HTTP
// error: the installed images are returned with a warning.
func (m *Manager) handleImages(w http.ResponseWriter, r *http.Request) {
	var view imagesView
	remote, err := m.remoteImages(r.Context())
	if err != nil {
		view.Warning = "offline: " + shortReason(err)
	}
	view.Images = mergeImages(remote, scanLocalImages(m.sdkRoot))
	writeJSON(w, http.StatusOK, view)
}

// handleImageInstall serves POST /api/images/install {"id"}. The id must be in
// the remote list (400 otherwise). The install itself runs as a queued task.
func (m *Manager) handleImageInstall(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	remote, err := m.remoteImages(r.Context())
	pkg, ok := findPackage(remote, in.ID)
	if !ok {
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "image list unavailable: "+shortReason(err))
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown image id %q", in.ID))
		return
	}
	archive, err := archiveFor(pkg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := m.checkSpace(archive.Size); err != nil {
		if errors.Is(err, errNoSpace) {
			writeError(w, http.StatusInsufficientStorage, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	c := m.sdkClient()
	label := fmt.Sprintf("Install Android %d %s image", pkg.APILevel, pathVariant(pkg))
	t := m.enqueue(kindInstallImage, label, "install-image:"+pkg.Path,
		func(ctx context.Context, progress func(string, int64, int64)) error {
			return m.installPackage(ctx, c, pkg, progress)
		})
	writeJSON(w, http.StatusOK, t)
}

// handleImageDelete serves POST /api/images/delete {"id"}. It removes the folder
// of one installed image. A device that uses the image, or a queued or running
// install of it, refuses the delete with 409.
func (m *Manager) handleImageDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}

	// allocMu serializes this with device create and delete, so a device cannot
	// be created from the image between the check and the removal.
	m.allocMu.Lock()
	defer m.allocMu.Unlock()

	dir, ok := installedImageDir(m.sdkRoot, in.ID)
	if !ok {
		writeError(w, http.StatusNotFound, "image is not installed")
		return
	}

	m.mu.Lock()
	for _, d := range m.devices {
		if d.Image == in.ID {
			m.mu.Unlock()
			writeError(w, http.StatusConflict, "a device uses this image; delete the device first")
			return
		}
	}
	key := "install-image:" + in.ID
	for _, run := range m.queue.active {
		if run.key == key {
			m.mu.Unlock()
			writeError(w, http.StatusConflict, "an install of this image is queued or running")
			return
		}
	}
	m.mu.Unlock()

	// The target must be inside sdkRoot/system-images. Only that folder is removed.
	base := filepath.Join(m.sdkRoot, "system-images")
	rel, err := filepath.Rel(base, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		writeError(w, http.StatusInternalServerError, "refusing to delete a folder outside the SDK system images")
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		writeError(w, http.StatusInternalServerError, "delete image: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": in.ID, "deleted": true})
}

// validImageID reports whether id has the shape system-images;android-N;variant;abi,
// with no empty part and no path separators in any part.
func validImageID(id string) bool {
	parts := strings.Split(id, ";")
	if len(parts) != 4 || parts[0] != "system-images" {
		return false
	}
	if _, ok := apiLevelOf(parts[1]); !ok {
		return false
	}
	for _, p := range parts[1:] {
		if p == "" || p == "." || p == ".." || strings.ContainsAny(p, `/\`) {
			return false
		}
	}
	return true
}

// installedImageDir returns the folder of an installed image, as scanLocalImages
// finds it. An id that does not have the image shape is not installed.
func installedImageDir(sdkRoot, id string) (string, bool) {
	if !validImageID(id) {
		return "", false
	}
	for _, img := range scanLocalImages(sdkRoot) {
		if img.ID == id {
			return img.Dir, true
		}
	}
	return "", false
}

func findPackage(pkgs []sdk.Package, path string) (sdk.Package, bool) {
	for _, p := range pkgs {
		if p.Path == path {
			return p, true
		}
	}
	return sdk.Package{}, false
}
