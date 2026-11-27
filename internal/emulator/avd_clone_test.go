package emulator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeCloneSrc builds a stopped AVD <name> in home: the .ini pointer, config.ini,
// a data file, a nested snapshot folder and every per-run file CloneAVD drops.
func makeCloneSrc(t *testing.T, home, name string) {
	t.Helper()
	avd := filepath.Join(home, name+".avd")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(os.MkdirAll(filepath.Join(avd, "snapshots", "default"), 0o700))
	check(os.WriteFile(filepath.Join(home, name+".ini"), []byte(iniContent(home, name, "android-35")), 0o644))
	check(os.WriteFile(filepath.Join(avd, "config.ini"), []byte(goldenConfig), 0o644))
	check(os.WriteFile(filepath.Join(avd, "userdata-qemu.img"), []byte("disk bytes"), 0o644))
	check(os.WriteFile(filepath.Join(avd, "snapshots", "default", "state.bin"), []byte("snap"), 0o644))
	for _, f := range []string{"hardware-qemu.ini.lock", "multiinstance.lock", "emu-launch-params.txt", "bootcompleted.ini", "read-snapshot.txt"} {
		check(os.WriteFile(filepath.Join(avd, f), []byte("stale"), 0o644))
	}
	check(os.MkdirAll(filepath.Join(avd, "tmpAdbCmds"), 0o700))
	check(os.WriteFile(filepath.Join(avd, "tmpAdbCmds", "cmd"), []byte("x"), 0o644))
}

// setCP swaps the cp seam for the rest of the test.
func setCP(t *testing.T, fn func(ctx context.Context, args ...string) ([]byte, error)) {
	t.Helper()
	prev := cpCommand
	cpCommand = fn
	t.Cleanup(func() { cpCommand = prev })
}

func cloneEnv(home string) Env {
	return Env{AVDHome: home}
}

func TestCloneAVDCopiesFolderAndWritesIni(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	srcIniBefore := readFile(t, filepath.Join(home, "src.ini"))

	if err := CloneAVD(cloneEnv(home), "src", "dst"); err != nil {
		t.Fatalf("CloneAVD: %v", err)
	}

	wantIni := iniContent(home, "dst", "android-35")
	if got := readFile(t, filepath.Join(home, "dst.ini")); got != wantIni {
		t.Fatalf("dst.ini =\n%q\nwant\n%q", got, wantIni)
	}
	kv := parseINI(readFile(t, filepath.Join(home, "dst.ini")))
	if kv["path"] != filepath.Join(home, "dst.avd") || kv["target"] != "android-35" {
		t.Fatalf("dst.ini path/target = %q / %q", kv["path"], kv["target"])
	}

	if fileExists(filepath.Join(home, ".dst.clone-tmp")) {
		t.Fatal("temp folder left behind after a successful clone")
	}
	dstAVD := filepath.Join(home, "dst.avd")
	if got := readFile(t, filepath.Join(dstAVD, "userdata-qemu.img")); got != "disk bytes" {
		t.Fatalf("data file in clone = %q", got)
	}
	if got := readFile(t, filepath.Join(dstAVD, "snapshots", "default", "state.bin")); got != "snap" {
		t.Fatalf("nested snapshot in clone = %q", got)
	}
	if got := readFile(t, filepath.Join(dstAVD, "config.ini")); got != goldenConfig {
		t.Fatalf("config.ini in clone changed")
	}
	for _, name := range cloneStaleFiles {
		if _, err := os.Lstat(filepath.Join(dstAVD, name)); !os.IsNotExist(err) {
			t.Fatalf("stale %s still in clone (err %v)", name, err)
		}
	}

	// The source keeps everything, including its per-run files.
	if got := readFile(t, filepath.Join(home, "src.ini")); got != srcIniBefore {
		t.Fatalf("src.ini changed to %q", got)
	}
	srcAVD := filepath.Join(home, "src.avd")
	if got := readFile(t, filepath.Join(srcAVD, "userdata-qemu.img")); got != "disk bytes" {
		t.Fatalf("source data file = %q", got)
	}
	for _, name := range cloneStaleFiles {
		if _, err := os.Lstat(filepath.Join(srcAVD, name)); err != nil {
			t.Fatalf("source lost %s: %v", name, err)
		}
	}
}

func TestCloneAVDRefusesExistingDst(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")

	// Only the .ini exists.
	if err := os.WriteFile(filepath.Join(home, "dst.ini"), []byte("keep-ini"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := CloneAVD(cloneEnv(home), "src", "dst")
	if err == nil || !strings.Contains(err.Error(), `AVD "dst" already exists`) {
		t.Fatalf("err = %v, want already exists", err)
	}
	if got := readFile(t, filepath.Join(home, "dst.ini")); got != "keep-ini" {
		t.Fatalf("existing dst.ini changed to %q", got)
	}
	if fileExists(filepath.Join(home, "dst.avd")) {
		t.Fatal("dst.avd was created")
	}

	// Only the .avd folder exists.
	if err := os.Remove(filepath.Join(home, "dst.ini")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "dst.avd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "dst.avd", "keep"), []byte("keep-dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = CloneAVD(cloneEnv(home), "src", "dst")
	if err == nil || !strings.Contains(err.Error(), `AVD "dst" already exists`) {
		t.Fatalf("err = %v, want already exists", err)
	}
	if got := readFile(t, filepath.Join(home, "dst.avd", "keep")); got != "keep-dir" {
		t.Fatalf("existing dst.avd changed to %q", got)
	}
	if fileExists(filepath.Join(home, "dst.ini")) {
		t.Fatal("dst.ini was created")
	}
}

func TestCloneAVDMissingSource(t *testing.T) {
	home := t.TempDir()
	err := CloneAVD(cloneEnv(home), "src", "dst")
	if err == nil || !strings.Contains(err.Error(), `AVD "src" does not exist`) {
		t.Fatalf("err = %v, want does not exist", err)
	}

	// An .ini without its folder is not an AVD.
	if err := os.WriteFile(filepath.Join(home, "src.ini"), []byte(iniContent(home, "src", "android-35")), 0o644); err != nil {
		t.Fatal(err)
	}
	err = CloneAVD(cloneEnv(home), "src", "dst")
	if err == nil || !strings.Contains(err.Error(), `AVD "src" does not exist`) {
		t.Fatalf("err = %v, want does not exist", err)
	}
	if fileExists(filepath.Join(home, "dst.ini")) || fileExists(filepath.Join(home, "dst.avd")) {
		t.Fatal("clone left files behind")
	}
}

func TestCloneAVDRejectsBadNames(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	for _, tc := range [][2]string{{"bad name", "dst"}, {"src", "a/b"}, {"src", ""}, {"", "dst"}} {
		if err := CloneAVD(cloneEnv(home), tc[0], tc[1]); err == nil {
			t.Fatalf("CloneAVD(%q, %q) accepted a bad name", tc[0], tc[1])
		}
	}
	if fileExists(filepath.Join(home, "dst.ini")) || fileExists(filepath.Join(home, "dst.avd")) {
		t.Fatal("bad name left files behind")
	}
}

func TestCloneAVDFallsBackToPlainCopy(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	realCP := cpCommand
	var calls []string
	setCP(t, func(ctx context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args[0])
		if args[0] == "-c" {
			// Simulate a failed APFS clone that left a partial copy behind.
			dst := args[len(args)-1]
			if err := os.MkdirAll(dst, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, "partial.txt"), []byte("half"), 0o644); err != nil {
				t.Fatal(err)
			}
			return []byte("cp: clonefile: Operation not supported"), errors.New("exit status 1")
		}
		return realCP(ctx, args...)
	})

	if err := CloneAVD(cloneEnv(home), "src", "dst"); err != nil {
		t.Fatalf("CloneAVD with fallback: %v", err)
	}
	if len(calls) != 2 || calls[0] != "-c" || calls[1] != "-R" {
		t.Fatalf("cp calls = %v, want [-c -R]", calls)
	}
	dstAVD := filepath.Join(home, "dst.avd")
	if fileExists(filepath.Join(dstAVD, "partial.txt")) {
		t.Fatal("partial copy from the failed clone was kept")
	}
	if got := readFile(t, filepath.Join(dstAVD, "userdata-qemu.img")); got != "disk bytes" {
		t.Fatalf("data file after fallback = %q", got)
	}
	if got := readFile(t, filepath.Join(home, "dst.ini")); got != iniContent(home, "dst", "android-35") {
		t.Fatalf("dst.ini after fallback = %q", got)
	}
	if fileExists(filepath.Join(dstAVD, "hardware-qemu.ini.lock")) {
		t.Fatal("stale lock survived the fallback copy")
	}
	if fileExists(filepath.Join(home, ".dst.clone-tmp")) {
		t.Fatal("temp folder left behind after the fallback copy")
	}
}

func TestCloneAVDFailingCopyLeavesNothing(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	setCP(t, func(ctx context.Context, args ...string) ([]byte, error) {
		dst := args[len(args)-1]
		_ = os.MkdirAll(dst, 0o700)
		_ = os.WriteFile(filepath.Join(dst, "partial.txt"), []byte("half"), 0o644)
		return []byte("cp: no space left on device"), errors.New("exit status 1")
	})

	err := CloneAVD(cloneEnv(home), "src", "dst")
	if err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("err = %v, want cp output in the error", err)
	}
	if fileExists(filepath.Join(home, "dst.avd")) {
		t.Fatal("partial dst.avd left behind")
	}
	if fileExists(filepath.Join(home, "dst.ini")) {
		t.Fatal("dst.ini left behind")
	}
	if fileExists(filepath.Join(home, ".dst.clone-tmp")) {
		t.Fatal("temp folder left behind by the failed copy")
	}
	if !fileExists(filepath.Join(home, "src.avd", "hardware-qemu.ini.lock")) {
		t.Fatal("source was touched by the failed copy")
	}
}

func TestCloneAVDRemovesCopyWhenIniWriteFails(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	realCP := cpCommand
	setCP(t, func(ctx context.Context, args ...string) ([]byte, error) {
		out, err := realCP(ctx, args...)
		if err == nil {
			// Another writer takes dst.ini after the copy, so the ini write fails.
			if werr := os.WriteFile(filepath.Join(home, "dst.ini"), []byte("squatter"), 0o644); werr != nil {
				t.Fatal(werr)
			}
		}
		return out, err
	})

	if err := CloneAVD(cloneEnv(home), "src", "dst"); err == nil {
		t.Fatal("CloneAVD succeeded although dst.ini appeared")
	}
	if fileExists(filepath.Join(home, "dst.avd")) {
		t.Fatal("dst.avd left behind after the ini write failed")
	}
	if got := readFile(t, filepath.Join(home, "dst.ini")); got != "squatter" {
		t.Fatalf("someone else's dst.ini was changed or removed: %q", got)
	}
}

func TestCloneAVDCopiesIntoTempUntilComplete(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	realCP := cpCommand
	setCP(t, func(ctx context.Context, args ...string) ([]byte, error) {
		// A killed run must never leave dst.avd: the copy runs in the temp folder.
		if dst := args[len(args)-1]; dst != filepath.Join(home, ".dst.clone-tmp") {
			t.Fatalf("cp target = %q, want the temp folder", dst)
		}
		if fileExists(filepath.Join(home, "dst.avd")) {
			t.Fatal("dst.avd exists while the copy is still running")
		}
		return realCP(ctx, args...)
	})

	if err := CloneAVD(cloneEnv(home), "src", "dst"); err != nil {
		t.Fatalf("CloneAVD: %v", err)
	}
	if !fileExists(filepath.Join(home, "dst.avd", "userdata-qemu.img")) {
		t.Fatal("completed copy was not renamed to dst.avd")
	}
}

func TestCloneAVDClearsTempLeftByKilledRun(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")
	// A run killed mid-copy left its temp folder behind.
	leftover := filepath.Join(home, ".dst.clone-tmp")
	if err := os.MkdirAll(leftover, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "half.img"), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CloneAVD(cloneEnv(home), "src", "dst"); err != nil {
		t.Fatalf("CloneAVD after a killed run: %v", err)
	}
	if fileExists(filepath.Join(home, "dst.avd", "half.img")) {
		t.Fatal("bytes from the killed run ended up in the clone")
	}
	if got := readFile(t, filepath.Join(home, "dst.avd", "userdata-qemu.img")); got != "disk bytes" {
		t.Fatalf("data file in clone = %q", got)
	}
	if fileExists(leftover) {
		t.Fatal("temp folder left behind")
	}
}

func TestCleanCloneTempRemovesOnlyTempFolders(t *testing.T) {
	home := t.TempDir()
	makeCloneSrc(t, home, "src")

	// A temp folder from a killed clone, with content.
	leftover := filepath.Join(home, ".x.clone-tmp")
	if err := os.MkdirAll(filepath.Join(leftover, "snapshots"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "snapshots", "half"), []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Look-alikes that CleanCloneTemp must leave alone.
	for _, dir := range []string{"w.clone-tmp", ".z.keep"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".y.clone-tmp"), []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := CleanCloneTemp(cloneEnv(home))
	if err != nil {
		t.Fatalf("CleanCloneTemp: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if fileExists(leftover) {
		t.Fatal("leftover temp folder still there")
	}
	for _, keep := range []string{"src.ini", "src.avd", "src.avd/userdata-qemu.img", "src.avd/hardware-qemu.ini.lock", "w.clone-tmp", ".z.keep", ".y.clone-tmp"} {
		if !fileExists(filepath.Join(home, keep)) {
			t.Fatalf("%s was removed", keep)
		}
	}
	if got := readFile(t, filepath.Join(home, "src.avd", "userdata-qemu.img")); got != "disk bytes" {
		t.Fatalf("normal AVD data file = %q", got)
	}
}

func TestCleanCloneTempMissingHome(t *testing.T) {
	removed, err := CleanCloneTemp(cloneEnv(filepath.Join(t.TempDir(), "absent")))
	if err != nil || removed != 0 {
		t.Fatalf("removed = %d, err = %v; want 0, nil", removed, err)
	}
	if _, err := CleanCloneTemp(Env{}); err == nil {
		t.Fatal("CleanCloneTemp accepted an empty AVD home")
	}
}
