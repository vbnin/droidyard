// Package sdk downloads and installs Android SDK packages (emulator,
// platform-tools, system images) from Google's public package repository.
// It needs no Java and uses only the Go standard library.
package sdk

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const (
	defaultBaseURL = "https://dl.google.com/android/repository/"
	repoIndexFile  = "repository2-3.xml"
	maxIndexBytes  = 64 << 20
)

// Package is one installable item from a repository index.
type Package struct {
	Path         string // for example "emulator" or "system-images;android-36;google_apis;arm64-v8a"
	DisplayName  string
	Revision     string // major.minor.micro, for example "37.0.3"
	Channel      string // channel ref from the index, for example "channel-0"
	APILevel     int    // system images only: the integer part, 37 for "37.1", 36 for "36x", 0 if none
	APILevelText string // system images only: the raw api-level text, for example "37.1" or "36x"
	TagID        string // system images only, for example "google_apis"
	ABI          string // system images only, for example "arm64-v8a"
	Archives     []Archive
}

// Archive is one downloadable zip for a package on one host.
type Archive struct {
	HostOS   string // "macosx", "linux" or "windows"; empty matches any host
	HostArch string // "aarch64" or "x64"; empty matches any host
	URL      string // as written in the index until a Client method makes it absolute
	Size     int64
	SHA1     string
}

// Client talks to a repository. The zero value uses Google's public
// repository and the default HTTP client.
type Client struct {
	BaseURL string       // default https://dl.google.com/android/repository/
	HTTP    *http.Client // default http.DefaultClient
}

// ParseRepository reads a repository index (repository2-3.xml or
// sys-img2-3.xml) and returns every package in it, on every channel.
// Archive URLs are returned as written in the index.
func ParseRepository(r io.Reader) ([]Package, error) {
	idx, err := parseIndex(r)
	if err != nil {
		return nil, err
	}
	return idx.packages, nil
}

// Repository returns every package in the main repository index.
func (c *Client) Repository(ctx context.Context) ([]Package, error) {
	idx, err := c.fetchIndex(ctx, repoIndexFile)
	if err != nil {
		return nil, err
	}
	return idx.packages, nil
}

// Images returns every system image package for one variant (for example
// "google_apis"), on every channel and ABI.
func (c *Client) Images(ctx context.Context, variant string) ([]Package, error) {
	idx, err := c.fetchImageIndex(ctx, variant)
	if err != nil {
		return nil, err
	}
	return idx.packages, nil
}

// Emulator returns the stable (channel-0) emulator packages.
func (c *Client) Emulator(ctx context.Context) ([]Package, error) {
	idx, err := c.fetchIndex(ctx, repoIndexFile)
	if err != nil {
		return nil, err
	}
	return idx.stableMatching(func(p Package) bool { return p.Path == "emulator" }), nil
}

// PlatformTools returns the stable (channel-0) platform-tools packages.
func (c *Client) PlatformTools(ctx context.Context) ([]Package, error) {
	idx, err := c.fetchIndex(ctx, repoIndexFile)
	if err != nil {
		return nil, err
	}
	return idx.stableMatching(func(p Package) bool { return p.Path == "platform-tools" }), nil
}

// ImagesForVariant returns the stable system images for one variant that
// match the arm64-v8a ABI, newest API level first.
func (c *Client) ImagesForVariant(ctx context.Context, variant string) ([]Package, error) {
	idx, err := c.fetchImageIndex(ctx, variant)
	if err != nil {
		return nil, err
	}
	out := idx.stableMatching(func(p Package) bool { return p.ABI == "arm64-v8a" })
	sort.SliceStable(out, func(i, j int) bool { return out[i].APILevel > out[j].APILevel })
	return out, nil
}

// PickArchive returns the archive of pkg for the given host. hostOS is a
// repository OS name ("macosx", "linux", "windows"). hostArch is "aarch64" or
// "x64", and "arm64" or "amd64" are accepted too. An archive with no host-arch
// (platform-tools, for example) matches any arch, but an exact arch match wins.
func PickArchive(pkg Package, hostOS, hostArch string) (Archive, bool) {
	hostArch = repoArch(hostArch)
	var fallback Archive
	haveFallback := false
	for _, a := range pkg.Archives {
		if a.HostOS != "" && a.HostOS != hostOS {
			continue
		}
		if a.HostArch == hostArch {
			return a, true
		}
		if a.HostArch == "" && !haveFallback {
			fallback, haveFallback = a, true
		}
	}
	return fallback, haveFallback
}

func repoArch(arch string) string {
	switch arch {
	case "arm64":
		return "aarch64"
	case "amd64":
		return "x64"
	}
	return arch
}

// hostOS and hostArch give the running host in repository names.
func hostOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macosx"
	default:
		return runtime.GOOS
	}
}

func hostArch() string {
	return repoArch(runtime.GOARCH)
}

func imageIndexFile(variant string) string {
	return "sys-img/" + variant + "/sys-img2-3.xml"
}

func (c *Client) fetchImageIndex(ctx context.Context, variant string) (index, error) {
	if !validName(variant) {
		return index{}, fmt.Errorf("invalid image variant %q", variant)
	}
	return c.fetchIndex(ctx, imageIndexFile(variant))
}

// fetchIndex downloads rel (relative to the base URL), parses it and makes
// every archive URL absolute. Archive URLs are relative to the index they
// came from, so sys-img archives resolve under sys-img/<variant>/.
func (c *Client) fetchIndex(ctx context.Context, rel string) (index, error) {
	base, err := c.baseURL()
	if err != nil {
		return index{}, err
	}
	ref, err := url.Parse(rel)
	if err != nil {
		return index{}, err
	}
	indexURL := base.ResolveReference(ref)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, indexURL.String(), nil)
	if err != nil {
		return index{}, err
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return index{}, fmt.Errorf("fetch %s: %w", indexURL.String(), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return index{}, fmt.Errorf("fetch %s: %s", indexURL.String(), resp.Status)
	}

	idx, err := parseIndex(resp.Body)
	if err != nil {
		return index{}, fmt.Errorf("fetch %s: %w", indexURL.String(), err)
	}
	for i := range idx.packages {
		for j := range idx.packages[i].Archives {
			a := &idx.packages[i].Archives[j]
			aref, err := url.Parse(a.URL)
			if err != nil {
				return index{}, fmt.Errorf("%s: bad archive URL %q: %w", idx.packages[i].Path, a.URL, err)
			}
			a.URL = indexURL.ResolveReference(aref).String()
		}
	}
	return idx, nil
}

func (c *Client) baseURL() (*url.URL, error) {
	raw := c.BaseURL
	if raw == "" {
		raw = defaultBaseURL
	}
	if !strings.HasSuffix(raw, "/") {
		raw += "/"
	}
	return url.Parse(raw)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// index is a parsed repository file.
type index struct {
	channels map[string]string // channel id to name, for example "channel-0" to "stable"
	packages []Package
}

// stableRef returns the channel id named "stable", or "channel-0" when the
// index does not name its channels.
func (idx index) stableRef() string {
	for id, name := range idx.channels {
		if name == "stable" {
			return id
		}
	}
	return "channel-0"
}

func (idx index) stableMatching(keep func(Package) bool) []Package {
	stable := idx.stableRef()
	var out []Package
	for _, p := range idx.packages {
		if p.Channel == stable && keep(p) {
			out = append(out, p)
		}
	}
	return out
}

// XML shapes. Child elements carry no namespace, so the local names below
// match whatever namespace the root element declares.
type xmlRepo struct {
	Channels []xmlChannel `xml:"channel"`
	Packages []xmlPackage `xml:"remotePackage"`
}

type xmlChannel struct {
	ID   string `xml:"id,attr"`
	Name string `xml:",chardata"`
}

type xmlPackage struct {
	Path        string        `xml:"path,attr"`
	DisplayName string        `xml:"display-name"`
	Revision    xmlRevision   `xml:"revision"`
	ChannelRef  xmlChannelRef `xml:"channelRef"`
	Details     xmlDetails    `xml:"type-details"`
	Archives    []xmlArchive  `xml:"archives>archive"`
}

type xmlRevision struct {
	Major int `xml:"major"`
	Minor int `xml:"minor"`
	Micro int `xml:"micro"`
}

type xmlChannelRef struct {
	Ref string `xml:"ref,attr"`
}

type xmlDetails struct {
	// Text, not int: Google writes minor releases ("37.1") and extension
	// levels ("36x") here. parseAPILevel reads the integer part.
	APILevel string `xml:"api-level"`
	Tag      xmlTag `xml:"tag"`
	ABI      string `xml:"abi"`
}

type xmlTag struct {
	ID string `xml:"id"`
}

type xmlArchive struct {
	Complete xmlComplete `xml:"complete"`
	HostOS   string      `xml:"host-os"`
	HostArch string      `xml:"host-arch"`
}

type xmlComplete struct {
	Size     int64       `xml:"size"`
	Checksum xmlChecksum `xml:"checksum"`
	URL      string      `xml:"url"`
}

type xmlChecksum struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

func parseIndex(r io.Reader) (index, error) {
	var doc xmlRepo
	if err := xml.NewDecoder(io.LimitReader(r, maxIndexBytes)).Decode(&doc); err != nil {
		return index{}, fmt.Errorf("parse repository index: %w", err)
	}
	if len(doc.Packages) == 0 {
		return index{}, fmt.Errorf("parse repository index: no remotePackage entries")
	}
	idx := index{channels: make(map[string]string, len(doc.Channels))}
	for _, c := range doc.Channels {
		idx.channels[c.ID] = strings.TrimSpace(c.Name)
	}
	for _, p := range doc.Packages {
		idx.packages = append(idx.packages, p.toPackage())
	}
	return idx, nil
}

func (p xmlPackage) toPackage() Package {
	out := Package{
		Path:         p.Path,
		DisplayName:  p.DisplayName,
		Revision:     fmt.Sprintf("%d.%d.%d", p.Revision.Major, p.Revision.Minor, p.Revision.Micro),
		Channel:      p.ChannelRef.Ref,
		APILevel:     parseAPILevel(p.Details.APILevel),
		APILevelText: strings.TrimSpace(p.Details.APILevel),
		TagID:        p.Details.Tag.ID,
		ABI:          p.Details.ABI,
	}
	for _, a := range p.Archives {
		// Only sha1 is verified. Other checksum types are dropped, not guessed.
		if a.Complete.Checksum.Type != "sha1" {
			continue
		}
		out.Archives = append(out.Archives, Archive{
			HostOS:   a.HostOS,
			HostArch: a.HostArch,
			URL:      strings.TrimSpace(a.Complete.URL),
			Size:     a.Complete.Size,
			SHA1:     strings.ToLower(strings.TrimSpace(a.Complete.Checksum.Value)),
		})
	}
	return out
}

// parseAPILevel returns the integer part of an api-level text: "36" is 36,
// "37.1" (a minor release) is 37 and "36x" (an extension level) is 36. Text
// with no leading digits gives 0. The raw text is kept in APILevelText, so an
// odd value never fails the whole index.
func parseAPILevel(text string) int {
	text = strings.TrimSpace(text)
	end := 0
	for end < len(text) && text[end] >= '0' && text[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(text[:end])
	if err != nil {
		return 0
	}
	return n
}

// validName allows only letters, digits, "_" and "-", so a variant can't
// change the URL path.
func validName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
