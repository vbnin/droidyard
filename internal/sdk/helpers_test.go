package sdk

import (
	"archive/zip"
	"crypto/sha1"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// zipEntry describes one entry of a test zip.
type zipEntry struct {
	name    string      // directories end with "/"
	mode    fs.FileMode // unix permission bits for files; zero means 0644
	body    string      // file contents, or the link target for symlinks
	dir     bool
	symlink bool
}

// writeZip writes entries to path and returns the file size and SHA-1.
func writeZip(t *testing.T, path string, entries []zipEntry) (int64, string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		switch {
		case e.dir:
			hdr.SetMode(fs.ModeDir | 0o755)
		case e.symlink:
			hdr.SetMode(fs.ModeSymlink | 0o777)
		default:
			mode := e.mode
			if mode == 0 {
				mode = 0o644
			}
			hdr.SetMode(mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if !e.dir {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha1.Sum(b)
	return int64(len(b)), hex.EncodeToString(sum[:])
}

// servedZip writes entries to dir/name and returns an Archive for the current
// host that points at baseURL/name.
func servedZip(t *testing.T, dir, name, baseURL string, entries []zipEntry) Archive {
	t.Helper()
	size, sum := writeZip(t, filepath.Join(dir, name), entries)
	return Archive{HostOS: hostOS(), URL: baseURL + "/" + name, Size: size, SHA1: sum}
}

// listNames returns the entry names in dir, or nil if dir does not exist.
func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func mustExist(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
	return fi
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be absent, got err=%v", path, err)
	}
}
