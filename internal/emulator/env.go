// Package emulator creates, starts, stops and inspects Android virtual devices
// without avdmanager or Java. It runs the SDK's emulator and adb binaries in a
// clean environment that DroidYard owns.
package emulator

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultADBPort is the adb server port DroidYard uses. It is not 5037, so
// DroidYard never shares or fights the adb server the user runs themselves.
const DefaultADBPort = 5038

// Env is the environment every emulator and adb call runs in.
type Env struct {
	SDKRoot string // Android SDK root, for example /Library/Android/SDK
	Home    string // DroidYard's HOME. The adb keys live here.
	AVDHome string // ANDROID_AVD_HOME: where the AVD files are written
	ADBPort int    // adb server port, normally DefaultADBPort
}

// Environ returns the complete environment for child processes. It never
// inherits the caller's ANDROID_*, ADB_* or JAVA* variables.
//
// It does pass USER, LOGNAME and TMPDIR from the current process. Without them
// the emulator's netsimd helper (network and Bluetooth simulator) aborted with
// SIGABRT six times per start. Measured 2026-11-23 on macOS 27.2.1 with
// emulator 36.5.11: a clean run with those three variables had no crashes.
// Which of the three matters is unconfirmed, so all three are passed.
// USER and LOGNAME fall back to the os/user name, TMPDIR to os.TempDir().
func (e Env) Environ() []string {
	env := []string{
		"HOME=" + e.Home,
		"ANDROID_USER_HOME=" + e.Home,
		"ANDROID_EMULATOR_HOME=" + e.Home,
		"ANDROID_SDK_ROOT=" + e.SDKRoot,
		"ANDROID_AVD_HOME=" + e.AVDHome,
		"ANDROID_ADB_SERVER_PORT=" + strconv.Itoa(e.ADBPort),
		"PATH=/usr/bin:/bin",
	}
	if u := sessionValue("USER", currentUsername); u != "" {
		env = append(env, "USER="+u)
	}
	if l := sessionValue("LOGNAME", currentUsername); l != "" {
		env = append(env, "LOGNAME="+l)
	}
	return append(env, "TMPDIR="+sessionValue("TMPDIR", os.TempDir))
}

// sessionValue returns the named variable from the current process. When it is
// unset or empty, it returns fallback().
func sessionValue(key string, fallback func() string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback()
}

// currentUsername returns the login name from os/user, or "" when it cannot be
// read.
func currentUsername() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username
}

func (e Env) adbPath() string {
	return filepath.Join(e.SDKRoot, "platform-tools", "adb")
}

// Limits on what Run and RunBounded keep in memory. They are vars so tests can
// shrink them.
var (
	// runStdoutMax caps the stdout Run keeps. Run counts past it but stops
	// storing, so a caller cannot grow memory without bound. Screenshots are a
	// few MB, so 64 MiB is far above any normal output.
	runStdoutMax = 64 << 20
	// stderrMax caps the stderr kept for error messages.
	stderrMax = 64 << 10
	// waitDelay is how long Wait waits for the output pipes to close after a
	// kill. A child of adb that still holds a pipe must not hang the call.
	waitDelay = 2 * time.Second
)

// limitWriter keeps the first max bytes written to it and drops the rest. It
// reports every write as complete, so the child is never blocked or failed.
type limitWriter struct {
	buf   bytes.Buffer
	max   int
	total int64
}

func (w *limitWriter) Write(p []byte) (int, error) {
	w.total += int64(len(p))
	if room := w.max - w.buf.Len(); room > 0 {
		w.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// headTailWriter keeps the first headMax bytes of a stream as head and the
// last tailMax bytes as tail. It counts every byte. When the count passes
// killAfter it calls stop once, so the caller can kill the process.
type headTailWriter struct {
	headMax, tailMax int
	killAfter        int64 // below zero means never
	stop             func()
	head, tail       []byte
	total            int64
	over             bool
}

func (w *headTailWriter) Write(p []byte) (int, error) {
	n := len(p)
	w.total += int64(n)
	if room := w.headMax - len(w.head); room > 0 {
		k := min(room, len(p))
		w.head = append(w.head, p[:k]...)
		p = p[k:]
	}
	if len(p) > 0 {
		w.tail = append(w.tail, p...)
		// Trim the tail once it holds twice what it keeps, so the buffer
		// stays at most 2*tailMax bytes and the trim cost stays amortised.
		if len(w.tail) > 2*w.tailMax {
			k := copy(w.tail, w.tail[len(w.tail)-w.tailMax:])
			w.tail = w.tail[:k]
		}
	}
	if !w.over && w.killAfter >= 0 && w.total > w.killAfter {
		w.over = true
		if w.stop != nil {
			w.stop()
		}
	}
	return n, nil
}

// tailBytes returns the last tailMax bytes written, or fewer when less arrived.
func (w *headTailWriter) tailBytes() string {
	t := w.tail
	if len(t) > w.tailMax {
		t = t[len(t)-w.tailMax:]
	}
	return string(t)
}

// Run executes adb with this environment. A non-empty serial selects the
// device with -s. It returns stdout. On failure the error carries adb's output.
// Stdout is capped at runStdoutMax bytes; see limitWriter.
func (e Env) Run(ctx context.Context, serial string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, e.adbPath(), withSerial(serial, args)...)
	cmd.Env = e.Environ()
	stdout := &limitWriter{max: runStdoutMax}
	stderr := &limitWriter{max: stderrMax}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.buf.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.buf.String())
		}
		return stdout.buf.String(), fmt.Errorf("adb %s: %w: %s", strings.Join(args, " "), err, msg)
	}
	return stdout.buf.String(), nil
}

// RunBounded runs adb like Run, but keeps only the head and tail of stdout (see
// adbctl.BoundedRunner). When stdout grows past killAfter, the adb process is
// killed and killed is true. Stderr is kept up to stderrMax bytes.
func (e Env) RunBounded(ctx context.Context, serial string, headMax, tailMax int, killAfter int64, args ...string) (head, tail string, total int64, killed bool, err error) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := &headTailWriter{headMax: headMax, tailMax: tailMax, killAfter: killAfter, stop: cancel}
	stderr := &limitWriter{max: stderrMax}
	cmd := exec.CommandContext(cctx, e.adbPath(), withSerial(serial, args)...)
	cmd.Env = e.Environ()
	cmd.Stdout = out
	cmd.Stderr = stderr
	cmd.WaitDelay = waitDelay
	runErr := cmd.Run()
	// The stop counts only when the process did not exit by itself. A command
	// that finished right after the limit is not a killed one.
	killed = out.over && (cmd.ProcessState == nil || !cmd.ProcessState.Exited())
	if killed {
		return string(out.head), out.tailBytes(), out.total, true, nil
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.buf.String())
		return string(out.head), out.tailBytes(), out.total, false,
			fmt.Errorf("adb %s: %w: %s", strings.Join(args, " "), runErr, msg)
	}
	return string(out.head), out.tailBytes(), out.total, false, nil
}

// withSerial prefixes args with -s serial when serial is not empty.
func withSerial(serial string, args []string) []string {
	if serial == "" {
		return args
	}
	return append([]string{"-s", serial}, args...)
}

// restartedServers records the adb servers EnsureKeys has already restarted in
// this process, keyed by Home and port. See EnsureKeys.
var restartedServers sync.Map

// serverKey identifies one adb server: the HOME its key lives in and its port.
type serverKey struct {
	home string
	port int
}

// EnsureKeys makes the emulator and adb agree on one adb key.
//
// The emulator pre-authorises $HOME/.android/adbkey.pub at first boot. The adb
// client reads $ANDROID_USER_HOME/adbkey. Both variables are set to Home, so
// the key is copied to Home/adbkey and Home/adbkey.pub. If the key does not
// exist yet, `adb keygen` creates it. A key that changes after an AVD was
// first booted leaves that AVD unauthorised, so that AVD needs one -wipe-data
// boot.
//
// `adb start-server` is not used to create the key. When an adb server is
// already running on the port (for example one left by an older DroidYard run
// from another data folder or HOME), start-server does nothing and writes no
// key. keygen works without a server.
//
// The first successful call for a given Home and ADBPort in this process also
// restarts that adb server (kill-server, then start-server). Without the
// restart, a stale server keeps using its own key and new emulators show as
// "unauthorized". The port is DroidYard's own adb port (DefaultADBPort, or
// DROIDYARD_ADB_PORT), never the port of the user's own adb server. Failures of
// kill-server are ignored, because it fails when no server runs.
func EnsureKeys(env Env) error {
	androidDir := filepath.Join(env.Home, ".android")
	if err := ensureDir(androidDir); err != nil {
		return err
	}
	srcPriv := filepath.Join(androidDir, "adbkey")
	srcPub := srcPriv + ".pub"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if !fileExists(srcPriv) {
		if _, err := env.Run(ctx, "", "keygen", srcPriv); err != nil {
			return fmt.Errorf("create adb key: %w", err)
		}
	}
	if !fileExists(srcPriv) || !fileExists(srcPub) {
		return fmt.Errorf("adb key pair missing under %s after keygen", androidDir)
	}
	if err := copyFile(srcPriv, filepath.Join(env.Home, "adbkey"), 0o600); err != nil {
		return err
	}
	if err := copyFile(srcPub, filepath.Join(env.Home, "adbkey.pub"), 0o644); err != nil {
		return err
	}
	// Restart once per process, after the keys are in place, so the server
	// reads them. LoadOrStore marks the server first, so concurrent callers
	// restart it once; a failed restart clears the mark so the next call retries.
	key := serverKey{home: env.Home, port: env.ADBPort}
	if _, loaded := restartedServers.LoadOrStore(key, true); loaded {
		return nil
	}
	_, _ = env.Run(ctx, "", "kill-server")
	if _, err := env.Run(ctx, "", "start-server"); err != nil {
		restartedServers.Delete(key)
		return fmt.Errorf("restart adb server: %w", err)
	}
	return nil
}

// resetRestartedServers forgets every restart recorded by EnsureKeys, so tests
// can count restarts from a clean state.
func resetRestartedServers() {
	restartedServers.Range(func(k, _ any) bool {
		restartedServers.Delete(k)
		return true
	})
}

// ensureDir creates path and its parents. New directories are private (0700).
func ensureDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	return nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// copyFile replaces dst with the bytes of src, through a temporary file so a
// reader never sees a partial key.
func copyFile(src, dst string, perm fs.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("replace %s: %w", dst, err)
	}
	return nil
}
