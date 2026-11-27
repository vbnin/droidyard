package emulator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// qemuHeadless is the qemu binary of a headless run. qemuWindowed is the
	// one a run with a window uses.
	qemuHeadless   = "qemu-system-aarch64-headless"
	qemuWindowed   = "qemu-system-aarch64"
	minConsolePort = 5554
	maxConsolePort = 5682
)

// Timings are variables so the tests can shorten them.
var (
	bootPollInterval = 2 * time.Second
	stopExitWait     = 15 * time.Second // after adb emu kill
	stopTermWait     = 10 * time.Second // after SIGTERM, before SIGKILL
	stopKillWait     = 5 * time.Second  // after SIGKILL
	adbCallTimeout   = 5 * time.Second  // per adb call while waiting for boot
	pollStep         = 250 * time.Millisecond
)

// StartOptions says which AVD to start and how.
type StartOptions struct {
	Name     string // AVD name
	Port     int    // emulator console port: even, 5554..5682. adb uses Port+1.
	WipeData bool   // pass -wipe-data
	Window   bool   // show the emulator window: no -no-window, and -gpu host
	LogPath  string // stdout and stderr go here (0600). Truncated on each start.
	// ExtraArgs are more emulator flags, placed after the built-in ones. Start
	// checks them with ValidateArgs before it launches anything.
	ExtraArgs []string
	// Poster is an image shown to the emulator's virtual camera, for an
	// enrollment QR code. Empty means none. Otherwise it must be an absolute path
	// to an existing regular file ending in .png, .jpg or .jpeg. Start checks it
	// before it launches anything.
	Poster string
	// Serial is the hardware serial number the emulator reports as ro.serialno,
	// passed as -android-serialno. Empty means the emulator's own default, which
	// is the same for every device of one emulator version. Otherwise it must
	// pass ValidSerial.
	Serial string
}

// serialRE is the serial rule DroidYard uses. QEMU accepts more characters, but
// management servers identify devices by serial, so DroidYard keeps to this.
var serialRE = regexp.MustCompile(`^[A-Za-z0-9]{6,20}$`)

// ValidSerial reports whether s may be an emulator serial number: 6 to 20 ASCII
// letters or digits.
func ValidSerial(s string) error {
	if !serialRE.MatchString(s) {
		return errors.New("serial must be 6 to 20 ASCII letters or digits")
	}
	return nil
}

// posterName is the name the poster image is given in -virtualscene-poster
// (wall=<file>). The poster names and whether the setup wizard's scanner can
// read the virtual scene are UNCONFIRMED: this comes from `emulator -help` only.
const posterName = "wall"

// Process is a started emulator.
type Process struct {
	PID int
	// Done receives one value when the emulator exits (nil for exit status 0),
	// then closes. Reading it reaps the child.
	Done <-chan error
}

// Running is an emulator process found by FindRunning.
type Running struct {
	Name   string
	Port   int
	PID    int
	Window bool // false when the command line has -no-window
}

func checkPort(port int) error {
	if port < minConsolePort || port > maxConsolePort || port%2 != 0 {
		return fmt.Errorf("port %d must be an even console port from %d to %d", port, minConsolePort, maxConsolePort)
	}
	return nil
}

func serialFor(port int) string {
	return "emulator-" + strconv.Itoa(port)
}

// Start launches the emulator headless with no snapshot. The emulator gets its
// own process group, so it survives DroidYard's exit and a terminal Ctrl-C. ctx
// is checked before launch only. It does not bind the process's lifetime.
func Start(ctx context.Context, env Env, opts StartOptions) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateName(opts.Name); err != nil {
		return nil, err
	}
	if err := checkPort(opts.Port); err != nil {
		return nil, err
	}
	if opts.Serial != "" {
		if err := ValidSerial(opts.Serial); err != nil {
			return nil, err
		}
	}
	if err := ValidateArgs(opts.ExtraArgs); err != nil {
		return nil, err
	}
	if opts.Poster != "" {
		if err := checkPoster(opts.Poster); err != nil {
			return nil, err
		}
	}
	if opts.LogPath == "" {
		return nil, errors.New("start: LogPath is required")
	}
	if env.Home == "" {
		return nil, errors.New("start: env.Home is required for the run record")
	}
	if !fileExists(filepath.Join(env.AVDHome, opts.Name+".ini")) {
		return nil, fmt.Errorf("AVD %q does not exist", opts.Name)
	}
	emu := filepath.Join(env.SDKRoot, "emulator", "emulator")
	if !fileExists(emu) {
		return nil, fmt.Errorf("emulator is not installed: no %s", emu)
	}
	args := []string{"-avd", opts.Name}
	if !opts.Window {
		args = append(args, "-no-window")
	}
	args = append(args, "-no-audio", "-no-snapshot", "-no-boot-anim", "-port", strconv.Itoa(opts.Port))
	if opts.Serial != "" {
		args = append(args, "-android-serialno", opts.Serial)
	}
	// -gpu host in both modes, so headless and windowed runs share one renderer.
	// A snapshot saved under one renderer fails to load under another with
	// "different renderer configured" (measured 2026-11-25, docs/dev/notes/snapshots.md).
	// An extra -gpu from the caller replaces it.
	if !extraSetsFlag(opts.ExtraArgs, "-gpu") {
		args = append(args, "-gpu", "host")
	}
	args = append(args, opts.ExtraArgs...)
	if opts.Poster != "" {
		// The virtual scene is the camera that shows the poster. An extra
		// -camera-back from the caller takes its place, so none is added.
		if !extraSetsFlag(opts.ExtraArgs, "-camera-back") {
			args = append(args, "-camera-back", "virtualscene")
		}
		args = append(args, "-virtualscene-poster", posterName+"="+opts.Poster)
	}
	if opts.WipeData {
		args = append(args, "-wipe-data")
	}
	logf, err := os.OpenFile(opts.LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open emulator log: %w", err)
	}
	// Not CommandContext: cancelling a request must not kill the emulator.
	cmd := exec.Command(emu, args...)
	cmd.Env = env.Environ()
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	// The child keeps its own copy of the file descriptor, so the parent can close.
	_ = logf.Close()
	if err != nil {
		return nil, fmt.Errorf("start emulator: %w", err)
	}
	// Without a run record, FindRunning could never find this emulator again.
	// Stop it now rather than leave an untracked process running.
	if err := writeRunRecord(env, opts.Name, cmd.Process.Pid); err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
		return nil, fmt.Errorf("record emulator pid: %w", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()
	return &Process{PID: cmd.Process.Pid, Done: done}, nil
}

// checkPoster accepts an absolute path to an existing regular file whose name
// ends in .png, .jpg or .jpeg (any case). Control characters are refused, so
// the path stays one argument.
func checkPoster(p string) error {
	if !filepath.IsAbs(p) {
		return fmt.Errorf("poster %q must be an absolute path", p)
	}
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c == 0x7f {
			return fmt.Errorf("poster path contains a control character (byte 0x%02x)", c)
		}
	}
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg":
	default:
		return fmt.Errorf("poster %q must be a .png, .jpg or .jpeg file", p)
	}
	fi, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("poster: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("poster %q is not a regular file", p)
	}
	return nil
}

// WaitBoot polls sys.boot_completed until it reads 1. It returns an error when
// the timeout passes, when ctx ends, or when done reports that the emulator
// exited. done may be nil.
func WaitBoot(ctx context.Context, env Env, port int, timeout time.Duration, done <-chan error) error {
	if err := checkPort(port); err != nil {
		return err
	}
	serial := serialFor(port)
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(bootPollInterval)
	defer tick.Stop()
	var lastErr error
	for {
		ok, err := bootCompleted(ctx, env, serial)
		if ok {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s to boot: %w", serial, ctx.Err())
		case exitErr := <-done:
			reason := "exit status 0"
			if exitErr != nil {
				reason = exitErr.Error()
			}
			return fmt.Errorf("emulator %s exited before it finished booting: %s", serial, reason)
		case <-deadline.C:
			return fmt.Errorf("emulator %s did not finish booting within %s (last adb error: %v)", serial, timeout, lastErr)
		case <-tick.C:
		}
	}
}

func bootCompleted(ctx context.Context, env Env, serial string) (bool, error) {
	cctx, cancel := context.WithTimeout(ctx, adbCallTimeout)
	defer cancel()
	out, err := env.Run(cctx, serial, "shell", "getprop", "sys.boot_completed")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "1", nil
}

// Stop shuts the emulator down in four steps: adb emu kill, then SIGTERM after
// stopExitWait, then SIGKILL after stopTermWait. A failed adb call is not
// fatal: the signals are the fallback. pid must be the emulator or qemu pid. A
// child that DroidYard started is reaped by the goroutine behind Process.Done.
// An orphan is reaped by launchd. A pid that is already gone counts as stopped.
func Stop(ctx context.Context, env Env, port, pid int) error {
	if err := stopProcess(ctx, env, port, pid); err != nil {
		return err
	}
	forgetRunRecords(env, pid)
	return nil
}

func stopProcess(ctx context.Context, env Env, port, pid int) error {
	if err := checkPort(port); err != nil {
		return err
	}
	if pid <= 0 {
		return fmt.Errorf("stop: invalid pid %d", pid)
	}
	kctx, cancel := context.WithTimeout(ctx, adbCallTimeout*2)
	_, _ = env.Run(kctx, serialFor(port), "emu", "kill")
	cancel()

	gone, err := waitForExit(ctx, pid, stopExitWait)
	if err != nil || gone {
		return err
	}
	if err := signal(pid, syscall.SIGTERM); err != nil {
		return err
	}
	gone, err = waitForExit(ctx, pid, stopTermWait)
	if err != nil || gone {
		return err
	}
	if err := signal(pid, syscall.SIGKILL); err != nil {
		return err
	}
	gone, err = waitForExit(ctx, pid, stopKillWait)
	if err != nil {
		return err
	}
	if !gone {
		return fmt.Errorf("emulator pid %d is still running after SIGKILL", pid)
	}
	return nil
}

// waitForExit polls until pid is gone or wait has passed. It reports whether
// the pid is gone.
func waitForExit(ctx context.Context, pid int, wait time.Duration) (bool, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(pollStep)
	defer tick.Stop()
	for {
		if !alive(pid) {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-deadline.C:
			return false, nil
		case <-tick.C:
		}
	}
}

// alive reports whether pid exists. An unreaped zombie counts as alive.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// signal sends sig to pid. A pid that is already gone is not an error.
func signal(pid int, sig syscall.Signal) error {
	err := syscall.Kill(pid, sig)
	if err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return fmt.Errorf("signal pid %d: %w", pid, err)
}

// runDir holds one run record per started AVD: Home/run/<name>.pid, containing
// the pid Start returned.
func runDir(env Env) string {
	return filepath.Join(env.Home, "run")
}

func writeRunRecord(env Env, name string, pid int) error {
	if err := ensureDir(runDir(env)); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(runDir(env), name+".pid"), []byte(strconv.Itoa(pid)+"\n"), 0o600)
}

// readRunRecords maps AVD name to the pid DroidYard recorded for it. A missing
// run folder is an empty map.
func readRunRecords(env Env) map[string]int {
	recorded := make(map[string]int)
	entries, err := os.ReadDir(runDir(env))
	if err != nil {
		return recorded
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".pid")
		if !ok || validateName(name) != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(runDir(env), e.Name()))
		if err != nil {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
			recorded[name] = pid
		}
	}
	return recorded
}

// forgetRunRecords removes the run records that hold pid, once it is stopped.
func forgetRunRecords(env Env, pid int) {
	for name, recorded := range readRunRecords(env) {
		if recorded == pid {
			_ = os.Remove(filepath.Join(runDir(env), name+".pid"))
		}
	}
}

// FindRunning lists qemu processes that DroidYard started and that are still
// running, for example after a DroidYard restart. A qemu process counts only
// when its AVD name has a run record holding the same pid. the user's own
// emulators have no record, so they are never returned.
func FindRunning(env Env) ([]Running, error) {
	out, err := exec.Command("ps", "-axo", "pid=,command=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parseRunning(string(out), readRunRecords(env)), nil
}

// parseRunning reads `ps -axo pid=,command=` output. recorded maps AVD name to
// the pid DroidYard started for it. The function is pure so the tests can use
// canned output. ps does not show the process environment on macOS, so the
// command line and the run record are what identify a process. Both qemu
// binaries count: the headless one, and the windowed one that a run with a
// window uses. The window flag is true when the command line has no -no-window.
func parseRunning(psOut string, recorded map[string]int) []Running {
	var out []Running
	for _, line := range strings.Split(psOut, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		// The binary is field 1, or field 2 when a script runs under /bin/sh.
		bin := -1
		for i := 1; i <= 2 && i < len(f) && bin < 0; i++ {
			if b := filepath.Base(f[i]); b == qemuHeadless || b == qemuWindowed {
				bin = i
			}
		}
		if bin < 0 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid <= 0 {
			continue
		}
		name, port, window := "", 0, true
		for i := bin + 1; i < len(f); i++ {
			if f[i] == "-no-window" {
				window = false
			}
			if i+1 < len(f) {
				switch f[i] {
				case "-avd":
					name = f[i+1]
				case "-port":
					port, _ = strconv.Atoi(f[i+1])
				}
			}
		}
		if validateName(name) != nil || checkPort(port) != nil {
			continue
		}
		if want, ok := recorded[name]; !ok || want != pid {
			continue
		}
		out = append(out, Running{Name: name, Port: port, PID: pid, Window: window})
	}
	return out
}
