package sdk

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func unzipEntries(t *testing.T, entries []zipEntry, stripTop bool) (dest string, err error) {
	t.Helper()
	base := t.TempDir()
	zipPath := filepath.Join(base, "in.zip")
	writeZip(t, zipPath, entries)
	dest = filepath.Join(base, "dest")
	return dest, Unzip(zipPath, dest, stripTop, nil)
}

func TestUnzipRejectsZipSlip(t *testing.T) {
	base := t.TempDir()
	absTarget := filepath.Join(base, "abs-target.txt") // an absolute entry name, aimed at this test's temp dir
	cases := map[string]string{
		"dotdot":        "../evil.txt",
		"nested dotdot": "ok/../../evil.txt",
		"absolute":      absTarget,
	}
	for name, entry := range cases {
		t.Run(name, func(t *testing.T) {
			zipPath := filepath.Join(t.TempDir(), "in.zip")
			writeZip(t, zipPath, []zipEntry{{name: "ok.txt", body: "fine"}, {name: entry, body: "owned"}})
			dest := filepath.Join(t.TempDir(), "dest")

			if err := Unzip(zipPath, dest, false, nil); err == nil {
				t.Fatal("expected a zip-slip error")
			}
			// Nothing outside dest may be written, and the escape target must not appear.
			mustNotExist(t, filepath.Join(filepath.Dir(dest), "evil.txt"))
			mustNotExist(t, absTarget)
		})
	}
}

func TestUnzipZipSlipIsNotHiddenByStrip(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "in.zip")
	writeZip(t, zipPath, []zipEntry{{name: "../escape.txt", body: "x"}})
	dest := filepath.Join(t.TempDir(), "dest")
	if err := Unzip(zipPath, dest, true, nil); err == nil {
		t.Fatal("expected an error: '..' must not be stripped as a top folder")
	}
	mustNotExist(t, filepath.Join(filepath.Dir(dest), "escape.txt"))
}

func TestUnzipRejectsSymlinksOutsideDest(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside")
	cases := map[string]string{
		"relative escape": "../../etc",
		"absolute":        outside,
	}
	for name, target := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := unzipEntries(t, []zipEntry{{name: "link", symlink: true, body: target}}, false)
			if err == nil {
				t.Fatal("expected a symlink error")
			}
		})
	}
}

func TestUnzipKeepsInternalSymlink(t *testing.T) {
	base := t.TempDir()
	zipPath := filepath.Join(base, "in.zip")
	writeZip(t, zipPath, []zipEntry{
		{name: "real.txt", body: "hi"},
		{name: "alias", symlink: true, body: "real.txt"},
	})
	dest := filepath.Join(base, "dest")
	if err := Unzip(zipPath, dest, false, nil); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(filepath.Join(dest, "alias"))
	if err != nil || target != "real.txt" {
		t.Fatalf("alias -> %q, %v; want real.txt", target, err)
	}
}

func TestUnzipKeepsUnixPermissions(t *testing.T) {
	// A restrictive umask would strip the execute bit if the mode were not set explicitly.
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	base := t.TempDir()
	zipPath := filepath.Join(base, "in.zip")
	writeZip(t, zipPath, []zipEntry{
		{name: "bin/", dir: true},
		{name: "bin/tool", mode: 0o755, body: "#!/bin/sh\n"},
		{name: "data.txt", mode: 0o644, body: "data"},
		{name: "private.key", mode: 0o600, body: "secret"},
	})
	dest := filepath.Join(base, "dest")
	if err := Unzip(zipPath, dest, false, nil); err != nil {
		t.Fatal(err)
	}
	want := map[string]fs.FileMode{
		"bin/tool":    0o755,
		"data.txt":    0o644,
		"private.key": 0o600,
	}
	for name, mode := range want {
		fi := mustExist(t, filepath.Join(dest, name))
		if got := fi.Mode().Perm(); got != mode {
			t.Errorf("%s mode = %o, want %o", name, got, mode)
		}
	}
}

func TestUnzipStripsSingleTopFolder(t *testing.T) {
	entries := []zipEntry{
		{name: "emulator/", dir: true},
		{name: "emulator/emulator", mode: 0o755, body: "bin"},
		{name: "emulator/lib64/libc++.so", body: "lib"},
	}

	base := t.TempDir()
	zipPath := filepath.Join(base, "in.zip")
	writeZip(t, zipPath, entries)
	dest := filepath.Join(base, "dest")
	var lastDone, lastTotal int64
	if err := Unzip(zipPath, dest, true, func(done, total int64) { lastDone, lastTotal = done, total }); err != nil {
		t.Fatal(err)
	}
	if lastTotal != int64(len("bin")+len("lib")) || lastDone != lastTotal {
		t.Errorf("progress ended at %d/%d", lastDone, lastTotal)
	}

	// The top folder is gone: emulator is now the executable itself.
	fi := mustExist(t, filepath.Join(dest, "emulator"))
	if fi.IsDir() {
		t.Fatal("top folder was not stripped")
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("emulator mode = %o, want 755", fi.Mode().Perm())
	}
	mustExist(t, filepath.Join(dest, "lib64", "libc++.so"))
}

func TestUnzipKeepsTopFolderWhenNotStripping(t *testing.T) {
	dest, err := unzipEntries(t, []zipEntry{
		{name: "emulator/", dir: true},
		{name: "emulator/emulator", mode: 0o755, body: "bin"},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(dest, "emulator", "emulator"))
}

func TestUnzipWithoutTopFolderIsUnchanged(t *testing.T) {
	dest, err := unzipEntries(t, []zipEntry{
		{name: "system.img", body: "img"},
		{name: "sub/source.properties", body: "props"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(dest, "system.img"))
	mustExist(t, filepath.Join(dest, "sub", "source.properties"))
}

func TestUnzipTwoTopFoldersAreNotStripped(t *testing.T) {
	dest, err := unzipEntries(t, []zipEntry{
		{name: "x/a.txt", body: "a"},
		{name: "y/b.txt", body: "b"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	mustExist(t, filepath.Join(dest, "x", "a.txt"))
	mustExist(t, filepath.Join(dest, "y", "b.txt"))
}

func TestUnzipStopsWhenCancelled(t *testing.T) {
	base := t.TempDir()
	zipPath := filepath.Join(base, "in.zip")
	writeZip(t, zipPath, []zipEntry{{name: "a.txt", body: "a"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := unzip(ctx, zipPath, filepath.Join(base, "dest"), false, nil); err == nil {
		t.Fatal("expected a cancellation error")
	}
}
