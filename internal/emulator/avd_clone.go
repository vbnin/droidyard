package emulator

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// cloneTimeout bounds one cp run. An APFS clone takes under a second. A plain
// copy of a 1.5 GB AVD takes seconds.
const cloneTimeout = 10 * time.Minute

// cloneTempSuffix ends the temp folder a copy is written into. The folder is
// named .<dst>.clone-tmp: dot-prefixed, so it is never listed as an AVD.
const cloneTempSuffix = ".clone-tmp"

// cloneStaleFiles is per-run state inside an AVD folder. A copy drops it: a
// lock or launch file from the source run would confuse the clone's first start.
var cloneStaleFiles = []string{
	"hardware-qemu.ini.lock",
	"multiinstance.lock",
	"tmpAdbCmds",
	"emu-launch-params.txt",
	"bootcompleted.ini",
	"read-snapshot.txt",
}

// cpCommand runs cp with the given arguments and returns its combined output.
// It is a variable so tests can force the APFS clone to fail.
var cpCommand = func(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "cp", args...).CombinedOutput()
}

// runCP runs one cp with the clone timeout.
func runCP(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cloneTimeout)
	defer cancel()
	return cpCommand(ctx, args...)
}

// CloneAVD copies the AVD src to a new AVD dst in the same AVD home. The source
// must be stopped: the caller checks that. The folder is copied with cp -c (an
// APFS clone, which shares disk blocks until the copies diverge). If that fails,
// the partial copy is removed and cp -R is tried. The copy is written to the
// temp folder .<dst>.clone-tmp and renamed to <dst>.avd only when complete, so a
// killed run leaves no half-copied <dst>.avd (see CleanCloneTemp). The source is
// never modified.
func CloneAVD(env Env, src, dst string) error {
	if err := validateName(src); err != nil {
		return err
	}
	if err := validateName(dst); err != nil {
		return err
	}
	if env.AVDHome == "" {
		return errors.New("AVD home must be set")
	}
	avdHome, err := filepath.Abs(env.AVDHome)
	if err != nil {
		return err
	}
	srcIni := filepath.Join(avdHome, src+".ini")
	srcDir := filepath.Join(avdHome, src+".avd")
	if !fileExists(srcIni) || !fileExists(srcDir) {
		return fmt.Errorf("AVD %q does not exist", src)
	}
	dstIni := filepath.Join(avdHome, dst+".ini")
	dstDir := filepath.Join(avdHome, dst+".avd")
	if fileExists(dstIni) || fileExists(dstDir) {
		return fmt.Errorf("AVD %q already exists", dst)
	}
	b, err := os.ReadFile(srcIni)
	if err != nil {
		return err
	}
	target := parseINI(string(b))["target"]
	if target == "" {
		return fmt.Errorf("AVD %q has no target in %s", src, srcIni)
	}

	// A temp folder left by a killed run would make cp nest the copy inside it,
	// so it goes first. dstIni and dstDir were checked absent above.
	tmpDir := filepath.Join(avdHome, "."+dst+cloneTempSuffix)
	if err := os.RemoveAll(tmpDir); err != nil {
		return err
	}

	// Every failure below removes the temp folder. dstDir is removed only once
	// this function has renamed the copy into it. dstIni is removed only where
	// this function created it.
	done, renamed := false, false
	defer func() {
		if !done {
			_ = os.RemoveAll(tmpDir)
			if renamed {
				_ = os.RemoveAll(dstDir)
			}
		}
	}()

	out1, err1 := runCP("-c", "-R", srcDir, tmpDir)
	if err1 != nil {
		_ = os.RemoveAll(tmpDir)
		out2, err2 := runCP("-R", srcDir, tmpDir)
		if err2 != nil {
			return fmt.Errorf("copy AVD %q: cp -c failed (%v: %s), then cp -R failed (%v: %s)",
				src, err1, strings.TrimSpace(string(out1)), err2, strings.TrimSpace(string(out2)))
		}
	}

	for _, name := range cloneStaleFiles {
		if err := os.RemoveAll(filepath.Join(tmpDir, name)); err != nil {
			return fmt.Errorf("remove %s from the copy of %q: %w", name, src, err)
		}
	}

	// The copy becomes an AVD folder only now, in one rename.
	if err := os.Rename(tmpDir, dstDir); err != nil {
		return fmt.Errorf("move the copy of %q into place: %w", src, err)
	}
	renamed = true

	// The .ini file is written last: it is what makes the AVD visible.
	if err := writeNew(dstIni, iniContent(avdHome, dst, target)); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			_ = os.Remove(dstIni)
		}
		return err
	}
	done = true
	return nil
}

// CleanCloneTemp removes the temp folders that a CloneAVD run left behind when
// it was killed mid-copy. It removes only directories named .<name>.clone-tmp
// directly in the AVD home, and returns how many it removed. A missing AVD home
// is not an error.
func CleanCloneTemp(env Env) (removed int, err error) {
	if env.AVDHome == "" {
		return 0, errors.New("AVD home must be set")
	}
	avdHome, err := filepath.Abs(env.AVDHome)
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir(avdHome)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		name := e.Name()
		// IsDir is false for a symlink, so a link is never followed.
		if !e.IsDir() || !strings.HasPrefix(name, ".") || !strings.HasSuffix(name, cloneTempSuffix) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(avdHome, name)); err != nil {
			return removed, fmt.Errorf("remove %s: %w", name, err)
		}
		removed++
	}
	return removed, nil
}
