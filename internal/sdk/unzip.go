package sdk

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Unzip extracts zipPath into destDir. When stripTop is true and every entry
// sits under one shared top-level folder, that folder is dropped. A zip with
// no shared folder is extracted as it is. Entries that would land outside
// destDir are rejected, and so are symlinks that point outside it. Unix
// permission bits are kept, so executables stay executable.
func Unzip(zipPath, destDir string, stripTop bool, progress func(done, total int64)) error {
	return unzip(context.Background(), zipPath, destDir, stripTop, progress)
}

func unzip(ctx context.Context, zipPath, destDir string, stripTop bool, progress func(done, total int64)) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	strip := ""
	if stripTop {
		strip = sharedTopFolder(zr.File)
	}

	var total int64
	for _, f := range zr.File {
		if f.Mode().IsRegular() {
			total += int64(f.UncompressedSize64)
		}
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	root, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}

	t := &tracker{ctx: ctx, total: total, fn: progress}
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, err := entryName(f.Name, strip)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		target, err := safeJoin(root, name)
		if err != nil {
			return err
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case mode&fs.ModeSymlink != 0:
			if err := extractSymlink(f, root, target); err != nil {
				return err
			}
		case mode.IsRegular():
			if err := extractFile(f, target, t); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unzip: unsupported entry %q", f.Name)
		}
	}
	return nil
}

// sharedTopFolder returns the one folder every entry lives under, or "" if
// there is none (a root-level file, or more than one top folder).
func sharedTopFolder(files []*zip.File) string {
	top := ""
	for _, f := range files {
		i := strings.IndexByte(f.Name, '/')
		if i <= 0 {
			return ""
		}
		first := f.Name[:i]
		if first == "." || first == ".." {
			return "" // never strip a path-traversal segment; safeJoin rejects it
		}
		if top == "" {
			top = first
		} else if first != top {
			return ""
		}
	}
	return top
}

// entryName returns the path to extract an entry to, relative to the
// destination, after removing the stripped folder. It returns "" for entries
// that should be skipped (the stripped folder itself, or ".").
func entryName(name, strip string) (string, error) {
	n := name
	if strip != "" {
		if n == strip+"/" {
			return "", nil
		}
		n = strings.TrimPrefix(n, strip+"/")
	}
	if strings.Contains(n, `\`) {
		return "", fmt.Errorf("unzip: backslash in entry name %q", name)
	}
	clean := path.Clean(n)
	if clean == "." {
		return "", nil
	}
	return n, nil
}

// safeJoin joins a zip entry name onto root and refuses anything that would
// leave root.
func safeJoin(root, name string) (string, error) {
	clean := path.Clean(name)
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("unzip: entry %q escapes the destination", name)
	}
	target := filepath.Join(root, filepath.FromSlash(clean))
	if !within(root, target) {
		return "", fmt.Errorf("unzip: entry %q escapes the destination", name)
	}
	return target, nil
}

// within reports whether p is root or lies under it. Both paths must be
// absolute and clean.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func extractSymlink(f *zip.File, root, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, 4096))
	if err != nil {
		return err
	}
	link := string(b)
	if link == "" {
		return fmt.Errorf("unzip: symlink %q has no target", f.Name)
	}

	resolved := link
	if !filepath.IsAbs(link) {
		resolved = filepath.Join(filepath.Dir(target), link)
	}
	if !within(root, filepath.Clean(resolved)) {
		return fmt.Errorf("unzip: symlink %q points outside the destination", f.Name)
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if fi, err := os.Lstat(target); err == nil {
		if fi.IsDir() {
			return fmt.Errorf("unzip: symlink %q would replace a directory", f.Name)
		}
		if err := os.Remove(target); err != nil {
			return err
		}
	}
	return os.Symlink(link, target)
}

func extractFile(f *zip.File, target string, t *tracker) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	// Never write through a symlink that an earlier entry left in place.
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(target); err != nil {
			return err
		}
	}

	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	perm := f.Mode().Perm()
	if perm&0o600 != 0o600 {
		perm |= 0o600 // the owner must still be able to read and remove the file
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, copyErr := t.copy(out, rc)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("unzip %s: %w", f.Name, copyErr)
	}
	if closeErr != nil {
		return closeErr
	}
	// OpenFile applies the umask, so set the mode explicitly.
	return os.Chmod(target, perm)
}
