package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"droidyard/internal/emulator"
)

const testImage = "system-images;android-35;google_apis;arm64-v8a"

// fakeEmulatorScript stands in for the SDK's emulator. It records its pid per
// console port, and exits at once if ctl/exit_now exists. It execs sleep, so
// the pid is the one DroidYard holds.
const fakeEmulatorScript = `#!/bin/sh
DIR="@CTL@"
PORT=""
prev=""
for a in "$@"; do
  if [ "$prev" = "-port" ]; then PORT="$a"; fi
  prev="$a"
done
echo "$@" >> "$DIR/emulator.args"
if [ -f "$DIR/exit_now" ]; then exit 3; fi
if [ -f "$DIR/start_delay" ]; then sleep "$(cat "$DIR/start_delay")"; fi
echo $$ > "$DIR/pid-$PORT"
exec sleep 1000
`

// fakeADBScript stands in for adb. "emu kill" kills the fake emulator on that
// port. getprop reports 1 from call ctl/boot_after on (default 2), so a
// huge boot_after never boots.
const fakeADBScript = `#!/bin/sh
DIR="@CTL@"
echo "$@" >> "$DIR/adb.log"
if [ "$1" = "keygen" ]; then
  printf 'fake-private-key\n' > "$2"
  printf 'fake-public-key\n' > "$2.pub"
  exit 0
fi
if [ "$1" = "kill-server" ]; then exit 0; fi
if [ "$1" = "start-server" ]; then
  mkdir -p "$HOME/.android"
  printf 'fake-private-key\n' > "$HOME/.android/adbkey"
  printf 'fake-public-key\n' > "$HOME/.android/adbkey.pub"
  exit 0
fi
SERIAL=""
if [ "$1" = "-s" ]; then SERIAL="$2"; shift 2; fi
if [ "$1" = "emu" ] && [ "$2" = "kill" ]; then
  PORT="${SERIAL#emulator-}"
  if [ -f "$DIR/pid-$PORT" ]; then kill -TERM "$(cat "$DIR/pid-$PORT")" 2>/dev/null; fi
  echo OK
  exit 0
fi
if [ "$1" = "shell" ] && [ "$2" = "getprop" ]; then
  # A real emulator answers adb only once its process is up, so the fake does
  # not report boot before the fake emulator has recorded its pid.
  if [ -n "$SERIAL" ] && [ ! -f "$DIR/pid-${SERIAL#emulator-}" ]; then echo 0; exit 0; fi
  n=$(cat "$DIR/getprop_count" 2>/dev/null || echo 0)
  n=$((n+1))
  echo $n > "$DIR/getprop_count"
  need=$(cat "$DIR/boot_after" 2>/dev/null || echo 2)
  if [ "$n" -ge "$need" ]; then echo 1; else echo 0; fi
  exit 0
fi
exit 0
`

// fakeQemuScript stands in for qemu. It does not exec, so ps shows the script
// path with -avd and -port after it. Its sleep child shares the process group.
const fakeQemuScript = `#!/bin/sh
trap 'exit 0' TERM
sleep 1000 &
wait
`

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// writeFakeSDK builds an SDK folder with fake emulator and adb programs and one
// installed image. The fakes write their control files into ctl.
func writeFakeSDK(t *testing.T, sdk, ctl string) {
	t.Helper()
	if err := os.MkdirAll(ctl, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(sdk, "emulator", "emulator"), strings.ReplaceAll(fakeEmulatorScript, "@CTL@", ctl))
	writeExec(t, filepath.Join(sdk, "platform-tools", "adb"), strings.ReplaceAll(fakeADBScript, "@CTL@", ctl))
	img := filepath.Join(sdk, "system-images", "android-35", "google_apis", "arm64-v8a")
	if err := os.MkdirAll(img, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(img, "source.properties"), "Pkg.Revision=1\n")
}

// newTestServer returns a Manager that uses the fake SDK. It has 16 GB of RAM,
// 100 GB free and room for four running devices. Every emulator it started is
// killed when the test ends.
func newTestServer(t *testing.T) (*Manager, string) {
	t.Helper()
	root := t.TempDir()
	sdk := filepath.Join(t.TempDir(), "sdk")
	ctl := filepath.Join(t.TempDir(), "ctl")
	writeFakeSDK(t, sdk, ctl)
	m, err := New(Options{Root: root, SDKRoot: sdk})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.hostMem = func() uint64 { return 16 << 30 }
	m.freeBytes = func(string) (int64, error) { return 100 << 30, nil }
	m.adoptPoll = 50 * time.Millisecond
	m.mu.Lock()
	m.cfg.MaxRunning = 4
	m.mu.Unlock()
	// Cleanups run last in first out, so this runs before the temp folders are
	// removed. It must wait for the watcher goroutines, which write state.json.
	t.Cleanup(func() { settleEmulators(t, m) })
	return m, ctl
}

// settleEmulators kills every emulator process a test device still holds, then
// waits until the watcher goroutines have finished their last state write.
func settleEmulators(t *testing.T, m *Manager) {
	t.Helper()
	m.mu.Lock()
	var pids []int
	for _, d := range m.devices {
		if d.PID != 0 {
			pids = append(pids, d.PID)
		}
	}
	m.mu.Unlock()
	for _, pid := range pids {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		m.mu.Lock()
		busy := len(m.runs) > 0
		for _, d := range m.devices {
			if d.PID != 0 && processAlive(d.PID) {
				busy = true
			}
		}
		m.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Logf("emulators or watchers still busy at cleanup")
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the last state write after an exit
}

func createBody(name string, ramMB, diskGB int) string {
	return fmt.Sprintf(`{"name":%q,"image":%q,"profile":"pixel_6","ramMB":%d,"diskGB":%d}`,
		name, testImage, ramMB, diskGB)
}

// createViaAPI creates a device with sane settings and fails the test on error.
func createViaAPI(t *testing.T, m *Manager, name string) Device {
	t.Helper()
	rec := call(t, m, http.MethodPost, "/api/device/create", createBody(name, 2048, 6), nil)
	wantStatus(t, rec, http.StatusOK)
	var d Device
	decode(t, rec, &d)
	return d
}

// postID posts {"id"} to path and returns the response.
func postID(t *testing.T, m *Manager, path, id string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, m, http.MethodPost, path, fmt.Sprintf(`{"id":%q}`, id), nil)
}

// runViaAPI starts a device and returns the answer, which is in state starting.
func runViaAPI(t *testing.T, m *Manager, id string) Device {
	t.Helper()
	rec := postID(t, m, "/api/device/run", id)
	wantStatus(t, rec, http.StatusOK)
	var d Device
	decode(t, rec, &d)
	return d
}

// deviceByID returns a copy of one device, or false if it is gone.
func deviceByID(m *Manager, id string) (Device, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := indexOf(m.devices, id)
	if i < 0 {
		return Device{}, false
	}
	return m.devices[i], true
}

// waitFor polls until cond holds for the device. It fails the test on timeout.
func waitFor(t *testing.T, m *Manager, id string, timeout time.Duration, cond func(Device) bool) Device {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		d, ok := deviceByID(m, id)
		if ok && cond(d) {
			return d
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for device %s; last value: %+v (present %v)", id, d, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitGone waits until pid has exited and been reaped.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still alive", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCreateValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // substring of the error message
	}{
		{"empty name", createBody("", 2048, 6), "name must be"},
		{"space in name", createBody("my device", 2048, 6), "name must be"},
		{"slash in name", createBody("a/b", 2048, 6), "name must be"},
		{"non-ASCII name", createBody("pixél", 2048, 6), "name must be"},
		{"41 characters", createBody(strings.Repeat("a", 41), 2048, 6), "name must be"},
		{"image not installed", `{"name":"x","image":"system-images;android-34;google_apis;arm64-v8a","profile":"pixel_6","ramMB":2048,"diskGB":6}`, "is not installed"},
		{"unknown profile", `{"name":"x","image":"` + testImage + `","profile":"nexus_9","ramMB":2048,"diskGB":6}`, "unknown device profile"},
		{"RAM below minimum", createBody("x", 511, 6), "ramMB must be between 512 and 8192"},
		{"RAM above host half", createBody("x", 8193, 6), "ramMB must be between 512 and 8192"},
		{"disk below minimum", createBody("x", 2048, 1), "diskGB must be between 2 and 64"},
		{"disk above free space", createBody("x", 2048, 65), "diskGB must be between 2 and 64"},
		{"missing fields", `{}`, "name must be"},
		{"bad JSON", `{"name":`, "invalid JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestServer(t)
			rec := call(t, m, http.MethodPost, "/api/device/create", tc.body, nil)
			wantStatus(t, rec, http.StatusBadRequest)
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Errorf("body %s does not mention %q", rec.Body.String(), tc.want)
			}
		})
	}
}

func TestCreateRefusesDuplicateNameIgnoringCase(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "pixel-test")
	rec := call(t, m, http.MethodPost, "/api/device/create", createBody("Pixel-Test", 2048, 6), nil)
	wantStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "already exists") {
		t.Errorf("body %s", rec.Body.String())
	}
}

func TestCreateThenList(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "pixel-test")
	if !strings.HasPrefix(d.ID, "d-") || len(d.ID) != len("d-1a2b3c") {
		t.Errorf("id %q does not look like d-1a2b3c", d.ID)
	}
	if d.State != DeviceStopped || d.Port != 0 || d.PID != 0 {
		t.Errorf("new device: state %s port %d pid %d; want stopped, 0, 0", d.State, d.Port, d.PID)
	}
	if d.CreatedAt.IsZero() || d.CreatedAt.Location() != time.UTC {
		t.Errorf("createdAt %v is not a UTC time", d.CreatedAt)
	}
	if !avdOnDisk(m.emu, "pixel-test") {
		t.Error("AVD files were not written")
	}

	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var list struct {
		Devices []Device `json:"devices"`
	}
	decode(t, rec, &list)
	if len(list.Devices) != 1 || list.Devices[0].ID != d.ID {
		t.Errorf("list: %+v", list.Devices)
	}
}

func TestLimitHelpers(t *testing.T) {
	ramCases := []struct {
		host uint64
		want int
	}{
		{0, 8192},        // unknown host RAM gets the cap
		{1 << 30, 512},   // 1 GB host: half is 512 MB
		{8 << 30, 4096},  // 8 GB host
		{16 << 30, 8192}, // 16 GB: half is the cap
		{64 << 30, 8192}, // big host still capped
	}
	for _, c := range ramCases {
		if got := ramLimitMB(c.host); got != c.want {
			t.Errorf("ramLimitMB(%d) = %d, want %d", c.host, got, c.want)
		}
	}
	diskCases := []struct {
		free int64
		want int
	}{
		{5 << 30, -5},
		{12 << 30, 2},
		{20 << 30, 10},
		{200 << 30, 64},
	}
	for _, c := range diskCases {
		if got := diskLimitGB(c.free); got != c.want {
			t.Errorf("diskLimitGB(%d) = %d, want %d", c.free, got, c.want)
		}
	}
	if got := coresFor(0); got != 1 {
		t.Errorf("coresFor(0) = %d", got)
	}
	if got := coresFor(12); got != maxCores {
		t.Errorf("coresFor(12) = %d", got)
	}
}

func TestRunStartsAndBecomesRunning(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "happy")
	started := runViaAPI(t, m, d.ID)
	// The port is whichever free pair freePort picks: the host may use 5554.
	portOK := started.Port >= consolePortMin && started.Port <= consolePortMax && started.Port%2 == 0
	if started.State != DeviceStarting || !portOK || started.PID == 0 {
		t.Fatalf("run answer: %+v; want starting on an even port in range with a pid", started)
	}
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if got.Port != started.Port || got.PID != started.PID || got.Error != "" {
		t.Errorf("running device: %+v", got)
	}
	if !processAlive(got.PID) {
		t.Error("emulator process is not alive while running")
	}
	if _, err := os.Stat(m.logPath("happy")); err != nil {
		t.Errorf("log file: %v", err)
	}
}

func TestRunLimitRefusesExtraDevice(t *testing.T) {
	m, _ := newTestServer(t)
	m.mu.Lock()
	m.cfg.MaxRunning = 1
	m.mu.Unlock()
	a := createViaAPI(t, m, "first")
	b := createViaAPI(t, m, "second")
	runViaAPI(t, m, a.ID)
	rec := postID(t, m, "/api/device/run", b.ID)
	wantStatus(t, rec, http.StatusConflict)
	if !strings.Contains(rec.Body.String(), "limit of 1 running devices reached (change it in config)") {
		t.Errorf("body %s", rec.Body.String())
	}
}

func TestRunStatusErrors(t *testing.T) {
	m, _ := newTestServer(t)
	wantStatus(t, postID(t, m, "/api/device/run", "d-nope00"), http.StatusNotFound)
	rec := call(t, m, http.MethodPost, "/api/device/run", `{}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)

	d := createViaAPI(t, m, "twice")
	runViaAPI(t, m, d.ID)
	wantStatus(t, postID(t, m, "/api/device/run", d.ID), http.StatusConflict)
}

func TestRunSkipsBusyPorts(t *testing.T) {
	t.Run("console port is listening", func(t *testing.T) {
		m, _ := newTestServer(t)
		ln := listenOn(t, consolePortMin)
		defer ln.Close()
		d := createViaAPI(t, m, "busy-console")
		if got := runViaAPI(t, m, d.ID); got.Port != consolePortMin+2 {
			t.Errorf("port %d, want %d", got.Port, consolePortMin+2)
		}
	})
	t.Run("adb port is listening", func(t *testing.T) {
		m, _ := newTestServer(t)
		ln := listenOn(t, consolePortMin+1)
		defer ln.Close()
		d := createViaAPI(t, m, "busy-adb")
		if got := runViaAPI(t, m, d.ID); got.Port != consolePortMin+2 {
			t.Errorf("port %d, want %d", got.Port, consolePortMin+2)
		}
	})
	t.Run("another device holds the port", func(t *testing.T) {
		m, _ := newTestServer(t)
		m.mu.Lock()
		m.devices = append(m.devices, Device{ID: "d-other1", Name: "other", State: DeviceRunning, Port: consolePortMin})
		m.mu.Unlock()
		d := createViaAPI(t, m, "held")
		if got := runViaAPI(t, m, d.ID); got.Port != consolePortMin+2 {
			t.Errorf("port %d, want %d", got.Port, consolePortMin+2)
		}
	})
}

func listenOn(t *testing.T, port int) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Skipf("port %d is busy on this machine: %v", port, err)
	}
	return ln
}

func TestFreePortChoice(t *testing.T) {
	taken := map[int]bool{consolePortMin: true}
	got, err := freePort(taken)
	if err != nil {
		t.Fatal(err)
	}
	if got%2 != 0 || got < consolePortMin || got > consolePortMax || taken[got] {
		t.Errorf("freePort returned %d", got)
	}
}

// TestRunningMeansEmulatorRecordedPID checks the invariant that Stop depends on.
// A device is running only after its emulator has recorded its pid, because a
// real emulator answers adb only once its process is up. If the pid were not
// known yet, adb emu kill would do nothing, and Stop would wait out its whole
// grace period before SIGTERM. The fake emulator is held back here to make
// that window wide.
func TestRunningMeansEmulatorRecordedPID(t *testing.T) {
	m, ctl := newTestServer(t)
	writeTestFile(t, filepath.Join(ctl, "start_delay"), "5\n")
	d := createViaAPI(t, m, "slow-start")
	runViaAPI(t, m, d.ID)
	running := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	b, err := os.ReadFile(filepath.Join(ctl, "pid-"+strconv.Itoa(running.Port)))
	if err != nil {
		t.Fatalf("device is running but its emulator has not recorded its pid: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != strconv.Itoa(running.PID) {
		t.Errorf("pid file holds %s, device holds pid %d", got, running.PID)
	}
}

func TestStopRunningDevice(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "stopper")
	runViaAPI(t, m, d.ID)
	running := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	rec := postID(t, m, "/api/device/stop", d.ID)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	if answer.State != DeviceStopping {
		t.Errorf("stop answer state %s, want stopping", answer.State)
	}

	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	if got.Port != 0 || got.PID != 0 {
		t.Errorf("stopped device keeps port %d pid %d", got.Port, got.PID)
	}
	waitGone(t, running.PID)

	wantStatus(t, postID(t, m, "/api/device/stop", d.ID), http.StatusConflict)
	wantStatus(t, postID(t, m, "/api/device/stop", "d-nope00"), http.StatusNotFound)
}

func TestDeleteRefusalsAndRemoval(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "gone")
	runViaAPI(t, m, d.ID)
	wantStatus(t, postID(t, m, "/api/device/delete", d.ID), http.StatusConflict)

	running := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	wantStatus(t, postID(t, m, "/api/device/delete", d.ID), http.StatusConflict)

	wantStatus(t, postID(t, m, "/api/device/stop", d.ID), http.StatusOK)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	waitGone(t, running.PID)

	rec := postID(t, m, "/api/device/delete", d.ID)
	wantStatus(t, rec, http.StatusOK)
	if _, ok := deviceByID(m, d.ID); ok {
		t.Error("device is still listed after delete")
	}
	if avdOnDisk(m.emu, "gone") {
		t.Error("AVD files are still on disk")
	}
	if _, err := os.Stat(m.logPath("gone")); !os.IsNotExist(err) {
		t.Errorf("log file still exists: %v", err)
	}
	wantStatus(t, postID(t, m, "/api/device/delete", d.ID), http.StatusNotFound)
}

func TestBootTimeoutFailsAndStopsEmulator(t *testing.T) {
	m, ctl := newTestServer(t)
	m.bootTimeout = 500 * time.Millisecond
	writeTestFile(t, filepath.Join(ctl, "boot_after"), "1000000\n")
	d := createViaAPI(t, m, "never-boots")
	started := runViaAPI(t, m, d.ID)

	// The boot clock starts at launch, but the fake emulator records its pid a
	// moment later. Under load that can take longer than the 500 ms timeout. Then
	// adb emu kill cannot reach the emulator, and Stop waits its full 15 s grace
	// (emulator.stopExitWait) before SIGTERM. The wait below covers that grace
	// plus margin. The test still requires state error, the message, and the
	// emulator process gone.
	got := waitFor(t, m, d.ID, 30*time.Second, func(x Device) bool {
		return x.State == DeviceError && x.PID == 0
	})
	if !strings.Contains(got.Error, "did not finish booting") {
		t.Errorf("error message %q", got.Error)
	}
	if got.Port != 0 {
		t.Errorf("failed device keeps port %d", got.Port)
	}
	waitGone(t, started.PID)

	// A failed device can be run again once its process is gone. The rerun has
	// the same spawn race as the first start, so it gets a generous boot timeout.
	// This phase checks that the device can start again, not how fast it boots.
	m.bootTimeout = 30 * time.Second
	writeTestFile(t, filepath.Join(ctl, "boot_after"), "1\n")
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
}

func TestEmulatorExitsBeforeBoot(t *testing.T) {
	m, ctl := newTestServer(t)
	writeTestFile(t, filepath.Join(ctl, "exit_now"), "")
	d := createViaAPI(t, m, "dies-early")
	runViaAPI(t, m, d.ID)
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool {
		return x.State == DeviceError && x.PID == 0
	})
	if !strings.Contains(got.Error, "exited before it finished booting") {
		t.Errorf("error message %q", got.Error)
	}
	if got.Port != 0 {
		t.Errorf("port %d after exit", got.Port)
	}
}

func TestEmulatorExitsAfterRunning(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "dies-later")
	started := runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	if err := syscall.Kill(started.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	got := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	if got.Port != 0 || got.PID != 0 || got.Error != "" {
		t.Errorf("after exit: %+v", got)
	}
}

func TestRunStopDeleteRace(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "racer")
	paths := []string{"/api/device/run", "/api/device/stop", "/api/device/delete"}
	codes := make(chan int, 300)
	var wg sync.WaitGroup
	for _, path := range paths {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				codes <- rawPost(m, path, d.ID)
			}
		}(path)
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != http.StatusOK && code != http.StatusConflict && code != http.StatusNotFound {
			t.Errorf("unexpected status %d", code)
		}
	}
	if got, ok := deviceByID(m, d.ID); ok {
		if (got.State == DeviceStopped) != (got.PID == 0) {
			t.Errorf("state %s and pid %d disagree", got.State, got.PID)
		}
	}
}

// rawPost sends {"id"} and returns the status code. It is safe to call from
// goroutines, unlike call, which uses t.
func rawPost(m *Manager, path, id string) int {
	req, _ := http.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"id":%q}`, id)))
	req.Host = testHost
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, req)
	return rec.Code
}

func TestRestartAdoptsRunningEmulator(t *testing.T) {
	m1, ctl := newTestServer(t)
	d := createViaAPI(t, m1, "adopt-me")
	qemu := startFakeQemu(t, "adopt-me", 5554)
	writeRunRecord(t, m1.emu, "adopt-me", qemu)
	// The fake adb reports boot only once the emulator's pid is recorded, as a
	// real emulator answers only while its process is up. This fake qemu was not
	// started by the fake emulator script, so the test records its pid itself.
	writeTestFile(t, filepath.Join(ctl, "pid-5554"), strconv.Itoa(qemu)+"\n")
	m1.mu.Lock()
	i := indexOf(m1.devices, d.ID)
	m1.devices[i].State = DeviceRunning
	m1.devices[i].Port = 5554
	m1.devices[i].PID = qemu
	m1.mu.Unlock()
	saveForTest(t, m1)

	// A new Manager on the same root is DroidYard after a restart.
	m2, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	m2.adoptPoll = 50 * time.Millisecond
	m2.reconcile()

	got := waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if got.PID != qemu || got.Port != 5554 {
		t.Errorf("adopted device: %+v, want pid %d port 5554", got, qemu)
	}

	// Killing the adopted process is noticed by the poll.
	if err := syscall.Kill(-qemu, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	gone := waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	if gone.PID != 0 || gone.Port != 0 {
		t.Errorf("after the adopted process died: %+v", gone)
	}
}

func TestRestartStaleDeviceIsStopped(t *testing.T) {
	m1, _ := newTestServer(t)
	d := createViaAPI(t, m1, "stale")
	dead := deadPID(t)
	m1.mu.Lock()
	i := indexOf(m1.devices, d.ID)
	m1.devices[i].State = DeviceStarting
	m1.devices[i].Port = 5556
	m1.devices[i].PID = dead
	m1.mu.Unlock()
	saveForTest(t, m1)
	// Only the file holds the stale record. m1 is done, so its cleanup must
	// not signal a pid that was never a live emulator of this test.
	m1.mu.Lock()
	m1.devices[i].PID = 0
	m1.mu.Unlock()

	m2, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	m2.reconcile()
	got, ok := deviceByID(m2, d.ID)
	if !ok || got.State != DeviceStopped || got.Port != 0 || got.PID != 0 {
		t.Errorf("stale device after reconcile: %+v (present %v)", got, ok)
	}
}

func TestStatePIDIsSavedOnlyWhenSet(t *testing.T) {
	withPID, err := json.Marshal(Device{ID: "d-1", Name: "a", PID: 42})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(withPID), `"pid":42`) {
		t.Errorf("pid missing: %s", withPID)
	}
	noPID, err := json.Marshal(Device{ID: "d-1", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(noPID), "pid") {
		t.Errorf("pid should be omitted at 0: %s", noPID)
	}
}

func TestOldStateWithoutPIDLoads(t *testing.T) {
	root := t.TempDir()
	old := `{"config":{"maxRunning":2},"devices":[{"id":"d-1a2b3c","name":"old","image":"` + testImage +
		`","profile":"pixel_6","ramMB":2048,"diskGB":6,"port":0,"state":"stopped","error":"","createdAt":"2026-11-22T18:00:00Z"}]}`
	writeTestFile(t, filepath.Join(root, stateFileName), old)
	m, err := New(Options{Root: root, SDKRoot: filepath.Join(root, "sdk")})
	if err != nil {
		t.Fatalf("old state did not load: %v", err)
	}
	d, ok := deviceByID(m, "d-1a2b3c")
	if !ok || d.Name != "old" || d.PID != 0 || d.State != DeviceStopped {
		t.Errorf("loaded device: %+v (present %v)", d, ok)
	}
}

// deadPID returns the pid of a process that has exited and been reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// startFakeQemu starts a fake headless qemu process whose command line carries
// the AVD name and port, the way FindRunning expects. Its group is killed at
// cleanup.
func startFakeQemu(t *testing.T, name string, port int) int {
	t.Helper()
	return startFakeQemuAs(t, "qemu-system-aarch64-headless", "-avd", name, "-port", strconv.Itoa(port))
}

// startFakeQemuAs starts a fake qemu process with the given binary name and
// arguments. Its group is killed at cleanup.
func startFakeQemuAs(t *testing.T, binary string, args ...string) int {
	t.Helper()
	path := filepath.Join(t.TempDir(), binary)
	writeExec(t, path, fakeQemuScript)
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	return pid
}

// writeRunRecord writes the record that lets FindRunning recognise a process.
func writeRunRecord(t *testing.T, env emulator.Env, name string, pid int) {
	t.Helper()
	dir := filepath.Join(env.Home, "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, name+".pid"), strconv.Itoa(pid)+"\n")
}

// lastEmulatorArgs returns the arguments of the most recent fake emulator start.
func lastEmulatorArgs(t *testing.T, ctl string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ctl, "emulator.args"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	return lines[len(lines)-1]
}

// runWindowedViaAPI posts {"id","window":true} to the run endpoint.
func runWindowedViaAPI(t *testing.T, m *Manager, id string) Device {
	t.Helper()
	rec := call(t, m, http.MethodPost, "/api/device/run", fmt.Sprintf(`{"id":%q,"window":true}`, id), nil)
	wantStatus(t, rec, http.StatusOK)
	var d Device
	decode(t, rec, &d)
	return d
}

// restartViaAPI posts {"id","window"} to the restart endpoint.
func restartViaAPI(t *testing.T, m *Manager, id string, window bool) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, m, http.MethodPost, "/api/device/restart", fmt.Sprintf(`{"id":%q,"window":%t}`, id, window), nil)
}

func TestRunWindowFlagSetsArgsAndMode(t *testing.T) {
	m, ctl := newTestServer(t)
	headless := createViaAPI(t, m, "headless-run")
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/run", fmt.Sprintf(`{"id":%q,"window":false}`, headless.ID), nil), http.StatusOK)
	h := waitFor(t, m, headless.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if h.Window {
		t.Errorf("headless run reports window true: %+v", h)
	}
	args := lastEmulatorArgs(t, ctl)
	if !strings.Contains(args, "-no-window") || !strings.Contains(args, "-gpu host") {
		t.Errorf("headless args = %q, want -no-window and -gpu host", args)
	}

	windowed := createViaAPI(t, m, "window-run")
	answer := runWindowedViaAPI(t, m, windowed.ID)
	if !answer.Window {
		t.Errorf("run answer window = false, want true: %+v", answer)
	}
	w := waitFor(t, m, windowed.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if !w.Window {
		t.Errorf("running windowed device reports window false: %+v", w)
	}
	args = lastEmulatorArgs(t, ctl)
	if strings.Contains(args, "-no-window") || !strings.Contains(args, "-gpu host") {
		t.Errorf("windowed args = %q, want no -no-window and -gpu host", args)
	}
}

func TestRestartRunningDeviceChangesMode(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "restart-me")
	runViaAPI(t, m, d.ID)
	old := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	rec := restartViaAPI(t, m, d.ID, true)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	if answer.State != DeviceStopping {
		t.Fatalf("restart answer state %s, want stopping", answer.State)
	}

	// stopping, then starting on a new pid, then running in window mode.
	got := waitFor(t, m, d.ID, 20*time.Second, func(x Device) bool {
		return x.State == DeviceRunning && x.PID != 0 && x.PID != old.PID
	})
	if !got.Window || got.Error != "" {
		t.Errorf("restarted device: %+v, want window true and no error", got)
	}
	waitGone(t, old.PID)
	args := lastEmulatorArgs(t, ctl)
	if strings.Contains(args, "-no-window") || !strings.Contains(args, "-gpu host") {
		t.Errorf("restart args = %q, want a windowed start", args)
	}
}

func TestRestartBackToHeadless(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "back-to-headless")
	runWindowedViaAPI(t, m, d.ID)
	old := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if !old.Window {
		t.Fatalf("setup: device not windowed: %+v", old)
	}

	wantStatus(t, restartViaAPI(t, m, d.ID, false), http.StatusOK)
	got := waitFor(t, m, d.ID, 20*time.Second, func(x Device) bool {
		return x.State == DeviceRunning && x.PID != old.PID
	})
	if got.Window {
		t.Errorf("device restarted without window still reports window: %+v", got)
	}
	if args := lastEmulatorArgs(t, ctl); !strings.Contains(args, "-no-window") {
		t.Errorf("headless restart args = %q, want -no-window", args)
	}
}

func TestRestartStoppedDeviceActsLikeRun(t *testing.T) {
	m, ctl := newTestServer(t)
	d := createViaAPI(t, m, "cold-restart")
	rec := restartViaAPI(t, m, d.ID, true)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	if answer.State != DeviceStarting || !answer.Window || answer.PID == 0 {
		t.Fatalf("restart of a stopped device answered %+v, want starting in window mode", answer)
	}
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if args := lastEmulatorArgs(t, ctl); !strings.Contains(args, "-gpu host") {
		t.Errorf("args = %q, want -gpu host", args)
	}
}

func TestRestartStatusErrors(t *testing.T) {
	m, _ := newTestServer(t)
	wantStatus(t, restartViaAPI(t, m, "d-nope00", true), http.StatusNotFound)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/restart", `{}`, nil), http.StatusBadRequest)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/restart", `{"id":"x","window":"yes"}`, nil), http.StatusBadRequest)

	d := createViaAPI(t, m, "busy-restart")
	m.mu.Lock()
	m.devices[indexOf(m.devices, d.ID)].State = DeviceStopping
	m.mu.Unlock()
	rec := restartViaAPI(t, m, d.ID, true)
	wantStatus(t, rec, http.StatusConflict)
}

func TestRestartLaunchFailureLeavesDeviceInError(t *testing.T) {
	m, _ := newTestServer(t)
	m.mu.Lock()
	m.cfg.MaxRunning = 1
	m.mu.Unlock()
	a := createViaAPI(t, m, "limit-a")
	b := createViaAPI(t, m, "limit-b")
	runViaAPI(t, m, a.ID)
	waitFor(t, m, a.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	// b is marked running with no process. While a is stopping, b holds the one
	// slot, so a's restart cannot start and must end in error.
	m.mu.Lock()
	m.devices[indexOf(m.devices, b.ID)].State = DeviceRunning
	m.devices[indexOf(m.devices, b.ID)].PID = 0
	m.mu.Unlock()
	wantStatus(t, restartViaAPI(t, m, a.ID, true), http.StatusOK)
	got := waitFor(t, m, a.ID, 20*time.Second, func(x Device) bool { return x.State == DeviceError })
	if !strings.Contains(got.Error, "restart failed") || got.PID != 0 {
		t.Errorf("failed restart device: %+v", got)
	}
}

func TestRestartAdoptsWindowedEmulator(t *testing.T) {
	m1, ctl := newTestServer(t)
	d := createViaAPI(t, m1, "adopt-window")
	qemu := startFakeQemuAs(t, "qemu-system-aarch64", "-avd", "adopt-window", "-port", "5554", "-gpu", "host")
	writeRunRecord(t, m1.emu, "adopt-window", qemu)
	writeTestFile(t, filepath.Join(ctl, "pid-5554"), strconv.Itoa(qemu)+"\n")
	m1.mu.Lock()
	i := indexOf(m1.devices, d.ID)
	m1.devices[i].State = DeviceRunning
	m1.devices[i].Port = 5554
	m1.devices[i].PID = qemu
	m1.mu.Unlock()
	saveForTest(t, m1)

	m2, err := New(Options{Root: m1.root, SDKRoot: m1.sdkRoot})
	if err != nil {
		t.Fatal(err)
	}
	m2.adoptPoll = 50 * time.Millisecond
	m2.reconcile()

	got := waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	if !got.Window || got.PID != qemu {
		t.Errorf("adopted windowed device: %+v, want window true and pid %d", got, qemu)
	}
	if err := syscall.Kill(-qemu, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	gone := waitFor(t, m2, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	if gone.Window {
		t.Errorf("stopped device keeps window true: %+v", gone)
	}
}

func TestWindowFieldPersistence(t *testing.T) {
	out, err := json.Marshal(Device{ID: "d-1", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"window":false`) {
		t.Errorf("window should always be present: %s", out)
	}

	root := t.TempDir()
	old := `{"config":{"maxRunning":2},"devices":[{"id":"d-1a2b3c","name":"old","image":"` + testImage +
		`","profile":"pixel_6","ramMB":2048,"diskGB":6,"port":0,"state":"stopped","error":"","createdAt":"2026-11-22T18:00:00Z"}]}`
	writeTestFile(t, filepath.Join(root, stateFileName), old)
	m, err := New(Options{Root: root, SDKRoot: filepath.Join(root, "sdk")})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := deviceByID(m, "d-1a2b3c"); d.Window {
		t.Errorf("old state loads with window true: %+v", d)
	}
	m.mu.Lock()
	m.devices[0].Window = true
	m.mu.Unlock()
	saveForTest(t, m)
	m2, err := New(Options{Root: root, SDKRoot: filepath.Join(root, "sdk")})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := deviceByID(m2, "d-1a2b3c"); !d.Window {
		t.Errorf("window true did not survive a save: %+v", d)
	}
}

func TestCreateGivesRandomSerials(t *testing.T) {
	m, _ := newTestServer(t)
	var serials []string
	for _, name := range []string{"rand-one", "rand-two", "rand-three"} {
		d := createViaAPI(t, m, name)
		if len(d.Serial) != len(serialPrefix)+serialRandLen || !strings.HasPrefix(d.Serial, serialPrefix) {
			t.Errorf("%s serial %q does not look like DY plus ten characters", name, d.Serial)
		}
		for _, s := range serials {
			if strings.EqualFold(s, d.Serial) {
				t.Errorf("%s serial %q is the same as an earlier device's", name, d.Serial)
			}
		}
		serials = append(serials, d.Serial)
	}
}

func TestStartRefusesDuplicateSerial(t *testing.T) {
	for _, state := range []DeviceState{DeviceStarting, DeviceRunning} {
		t.Run(string(state), func(t *testing.T) {
			m, _ := newTestServer(t)
			a := createViaAPI(t, m, "start-a")
			b := createViaAPI(t, m, "start-b")
			if _, err := m.update(b.ID, func(d *Device) { d.Serial = strings.ToLower(a.Serial) }); err != nil {
				t.Fatal(err)
			}
			if _, err := m.update(a.ID, func(d *Device) { d.State = state }); err != nil {
				t.Fatal(err)
			}
			rec := postID(t, m, "/api/device/run", b.ID)
			wantStatus(t, rec, http.StatusConflict)
			want := fmt.Sprintf("serial %s is already used by device start-a, which is running or starting", a.Serial)
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("body %s does not say %q", rec.Body.String(), want)
			}
			if cur, _ := deviceByID(m, b.ID); cur.State != DeviceStopped || cur.PID != 0 {
				t.Errorf("refused device is %s pid %d, want stopped with no process", cur.State, cur.PID)
			}
		})
	}
}

func TestStartAllowsSerialOfStoppedDevice(t *testing.T) {
	m, _ := newTestServer(t)
	a := createViaAPI(t, m, "stopped-a")
	b := createViaAPI(t, m, "stopped-b")
	if _, err := m.update(b.ID, func(d *Device) { d.Serial = a.Serial }); err != nil {
		t.Fatal(err)
	}
	// a is stopped (its default state), so b may start with the same serial.
	if got := runViaAPI(t, m, b.ID); got.State != DeviceStarting {
		t.Errorf("run answer state %s, want starting", got.State)
	}
}

// duplicateSerialPair creates two devices and gives the second the first's
// serial, so a start of the second is refused while the first runs.
func duplicateSerialPair(t *testing.T, m *Manager, first, second string) (Device, Device) {
	t.Helper()
	a := createViaAPI(t, m, first)
	b := createViaAPI(t, m, second)
	if _, err := m.update(b.ID, func(d *Device) { d.Serial = a.Serial }); err != nil {
		t.Fatal(err)
	}
	return a, b
}

// serialStatus returns the HTTP status that err would be answered with.
func serialStatus(err error) int {
	rec := httptest.NewRecorder()
	writeErr(rec, err)
	return rec.Code
}

func TestStartRefusesSerialOfStartingDeviceAndStaysStopped(t *testing.T) {
	m, _ := newTestServer(t)
	a, b := duplicateSerialPair(t, m, "dup-first", "dup-second")
	runViaAPI(t, m, a.ID)
	rec := postID(t, m, "/api/device/run", b.ID)
	wantStatus(t, rec, http.StatusConflict)
	want := fmt.Sprintf("serial %s is already used by device dup-first, which is running or starting", a.Serial)
	if !strings.Contains(rec.Body.String(), want) {
		t.Errorf("body %s does not say %q", rec.Body.String(), want)
	}
	if cur, _ := deviceByID(m, b.ID); cur.State != DeviceStopped || cur.PID != 0 {
		t.Errorf("refused device is %s pid %d, want stopped with no process", cur.State, cur.PID)
	}
}

func TestSchedulerLaunchRefusesDuplicateSerial(t *testing.T) {
	m, _ := newTestServer(t)
	a, b := duplicateSerialPair(t, m, "sched-first", "sched-second")
	runViaAPI(t, m, a.ID)
	// The scheduler calls launch directly, not through startDevice.
	_, err := m.launch(b.ID, true, 0, TriggerScheduler)
	if got := serialStatus(err); got != http.StatusConflict {
		t.Fatalf("scheduler launch status %d, want 409 (err %v)", got, err)
	}
	want := fmt.Sprintf("serial %s is already used by device sched-first, which is running or starting", a.Serial)
	if err == nil || err.Error() != want {
		t.Errorf("scheduler launch error %v, want %q", err, want)
	}
	if cur, _ := deviceByID(m, b.ID); cur.State != DeviceStopped || cur.PID != 0 {
		t.Errorf("refused device is %s pid %d, want stopped with no process", cur.State, cur.PID)
	}
}

func TestConcurrentStartOfSameSerialOnlyOneWins(t *testing.T) {
	m, _ := newTestServer(t)
	a, b := duplicateSerialPair(t, m, "race-first", "race-second")
	ids := []string{a.ID, b.ID}
	errs := make([]error, len(ids))
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for k := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			_, errs[k] = m.startDevice(ids[k], false)
		}()
	}
	close(gate)
	wg.Wait()

	wins, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case serialStatus(err) == http.StatusConflict:
			refused++
		default:
			t.Errorf("unexpected start error: %v", err)
		}
	}
	if wins != 1 || refused != 1 {
		t.Fatalf("starts: %d succeeded, %d refused with 409; want 1 and 1 (errs %v)", wins, refused, errs)
	}
	starting := 0
	for _, id := range ids {
		if cur, _ := deviceByID(m, id); cur.State == DeviceStarting {
			starting++
		}
	}
	if starting != 1 {
		t.Errorf("%d devices are starting, want exactly 1", starting)
	}
}
