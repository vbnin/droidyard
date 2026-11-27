package emulator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStartArgsEnvAndLog(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	t.Setenv("ANDROID_SDK_HOME", "/leak/should-not-pass")

	logPath := filepath.Join(t.TempDir(), "emulator.log")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: logPath})
	// emulator.pid is written after emulator.env, so waiting for it means the
	// env file is complete.
	waitFile(t, f.path("emulator.pid"))

	if rec := readRunRecords(f.env)["pixel-test"]; rec != p.PID {
		t.Fatalf("run record pid = %d, want %d", rec, p.PID)
	}

	wantArgs := "-avd pixel-test -no-window -no-audio -no-snapshot -no-boot-anim -port 5570 -gpu host\n"
	if got := f.read(t, "emulator.args"); got != wantArgs {
		t.Fatalf("args = %q, want %q", got, wantArgs)
	}

	envLines := strings.Split(f.read(t, "emulator.env"), "\n")
	for _, want := range f.env.Environ() {
		found := false
		for _, line := range envLines {
			if line == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("emulator environment lacks %q", want)
		}
	}
	for _, line := range envLines {
		if strings.HasPrefix(line, "ANDROID_SDK_HOME=") {
			t.Errorf("emulator inherited %q from the caller", line)
		}
	}

	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("log mode = %o, want 600", perm)
	}
}

func TestStartWipeDataFlag(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.start(t, StartOptions{Name: "pixel-test", Port: 5570, WipeData: true, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.args"))
	if got := f.read(t, "emulator.args"); !strings.HasSuffix(got, " -wipe-data\n") {
		t.Fatalf("args = %q, want -wipe-data at the end", got)
	}
}

func TestStartWindowArgs(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.start(t, StartOptions{Name: "pixel-test", Port: 5570, Window: true, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.pid"))
	want := "-avd pixel-test -no-audio -no-snapshot -no-boot-anim -port 5570 -gpu host\n"
	if got := f.read(t, "emulator.args"); got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestStartWindowWithWipeData(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.start(t, StartOptions{Name: "pixel-test", Port: 5570, Window: true, WipeData: true, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.pid"))
	got := f.read(t, "emulator.args")
	if strings.Contains(got, "-no-window") || !strings.HasSuffix(got, " -gpu host -wipe-data\n") {
		t.Fatalf("args = %q, want no -no-window and -wipe-data after -gpu host", got)
	}
}

// TestStartHeadlessUsesHostGPU checks that headless runs use the same renderer
// as windowed runs. A snapshot saved under one renderer will not load under the
// other ("different renderer configured"), so both modes must pass -gpu host.
func TestStartHeadlessUsesHostGPU(t *testing.T) {
	t.Run("headless start has -gpu host exactly once", func(t *testing.T) {
		f := newFixture(t)
		f.makeAVD(t, "pixel-test")
		f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})
		waitFile(t, f.path("emulator.pid"))
		got := f.read(t, "emulator.args")
		if n := strings.Count(got, "-gpu host"); n != 1 {
			t.Fatalf("args = %q, want -gpu host exactly once (found %d)", got, n)
		}
		if !strings.Contains(got, "-no-window") {
			t.Fatalf("args = %q, want -no-window for a headless start", got)
		}
	})

	t.Run("extra -gpu guest replaces -gpu host on a headless start", func(t *testing.T) {
		f := newFixture(t)
		f.makeAVD(t, "pixel-test")
		f.start(t, StartOptions{
			Name:      "pixel-test",
			Port:      5570,
			ExtraArgs: []string{"-gpu", "guest"},
			LogPath:   filepath.Join(t.TempDir(), "l"),
		})
		waitFile(t, f.path("emulator.pid"))
		got := f.read(t, "emulator.args")
		if strings.Contains(got, "-gpu host") {
			t.Fatalf("args = %q, want no -gpu host when ExtraArgs sets -gpu", got)
		}
		if n := strings.Count(got, "-gpu guest"); n != 1 {
			t.Fatalf("args = %q, want -gpu guest exactly once (found %d)", got, n)
		}
	})
}

// TestStartExtraArgs checks that ExtraArgs reach the emulator in order, before
// -wipe-data, and that a bad ExtraArgs stops Start before anything is launched.
func TestStartExtraArgs(t *testing.T) {
	t.Run("passed through before -wipe-data", func(t *testing.T) {
		f := newFixture(t)
		f.makeAVD(t, "pixel-test")
		f.start(t, StartOptions{
			Name:      "pixel-test",
			Port:      5570,
			WipeData:  true,
			ExtraArgs: []string{"-gpu", "guest", "-camera-back", "emulated", "-prop", "ro.product.model=Pixel 6"},
			LogPath:   filepath.Join(t.TempDir(), "l"),
		})
		waitFile(t, f.path("emulator.pid"))
		want := "-avd pixel-test -no-window -no-audio -no-snapshot -no-boot-anim -port 5570 -gpu guest -camera-back emulated -prop ro.product.model=Pixel 6 -wipe-data\n"
		if got := f.read(t, "emulator.args"); got != want {
			t.Fatalf("args = %q, want %q", got, want)
		}
	})

	t.Run("extra -gpu replaces the built-in host setting", func(t *testing.T) {
		f := newFixture(t)
		f.makeAVD(t, "pixel-test")
		f.start(t, StartOptions{
			Name:      "pixel-test",
			Port:      5570,
			Window:    true,
			ExtraArgs: []string{"-gpu", "guest"},
			LogPath:   filepath.Join(t.TempDir(), "l"),
		})
		waitFile(t, f.path("emulator.pid"))
		want := "-avd pixel-test -no-audio -no-snapshot -no-boot-anim -port 5570 -gpu guest\n"
		if got := f.read(t, "emulator.args"); got != want {
			t.Fatalf("args = %q, want %q", got, want)
		}
	})

	t.Run("invalid arg fails before launch", func(t *testing.T) {
		f := newFixture(t)
		f.makeAVD(t, "pixel-test")
		logPath := filepath.Join(t.TempDir(), "l")
		_, err := Start(context.Background(), f.env, StartOptions{
			Name:      "pixel-test",
			Port:      5570,
			ExtraArgs: []string{"-gpu", "guest", "-qemu", "-m", "1024"},
			LogPath:   logPath,
		})
		if err == nil || !strings.Contains(err.Error(), "-qemu") {
			t.Fatalf("Start err = %v, want an error naming -qemu", err)
		}
		if fileExists(f.path("emulator.args")) {
			t.Fatal("a rejected Start still launched the emulator")
		}
		if fileExists(logPath) {
			t.Fatal("a rejected Start still created the emulator log")
		}
	})
}

func TestStartRejectsBadInput(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	log := filepath.Join(t.TempDir(), "l")
	cases := map[string]StartOptions{
		"missing AVD":   {Name: "nope", Port: 5570, LogPath: log},
		"odd port":      {Name: "pixel-test", Port: 5571, LogPath: log},
		"port too high": {Name: "pixel-test", Port: 5684, LogPath: log},
		"bad name":      {Name: "../x", Port: 5570, LogPath: log},
		"no log path":   {Name: "pixel-test", Port: 5570},
	}
	for name, opts := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Start(context.Background(), f.env, opts); err == nil {
				t.Fatal("Start accepted bad input")
			}
		})
	}
	if fileExists(f.path("emulator.args")) {
		t.Fatal("a rejected Start still launched the emulator")
	}
}

func TestStartPosterAddsVirtualScene(t *testing.T) {
	base := "-avd pixel-test -no-window -no-audio -no-snapshot -no-boot-anim -port 5570 -gpu host"
	poster := filepath.Join(t.TempDir(), "enroll.png")
	if err := os.WriteFile(poster, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		extra []string
		wipe  bool
		want  string
	}{
		{
			name: "poster adds the virtual scene camera",
			want: base + " -camera-back virtualscene -virtualscene-poster wall=" + poster + "\n",
		},
		{
			name:  "an extra -camera-back is not doubled",
			extra: []string{"-camera-back", "emulated"},
			want:  base + " -camera-back emulated -virtualscene-poster wall=" + poster + "\n",
		},
		{
			name: "poster comes before -wipe-data",
			wipe: true,
			want: base + " -camera-back virtualscene -virtualscene-poster wall=" + poster + " -wipe-data\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.makeAVD(t, "pixel-test")
			f.start(t, StartOptions{
				Name:      "pixel-test",
				Port:      5570,
				WipeData:  tc.wipe,
				ExtraArgs: tc.extra,
				Poster:    poster,
				LogPath:   filepath.Join(t.TempDir(), "l"),
			})
			waitFile(t, f.path("emulator.pid"))
			if got := f.read(t, "emulator.args"); got != tc.want {
				t.Fatalf("args = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStartWithoutPosterHasNoVirtualScene(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.pid"))
	if got := f.read(t, "emulator.args"); strings.Contains(got, "virtualscene") || strings.Contains(got, "camera") {
		t.Fatalf("args without a poster mention the camera: %q", got)
	}
}

func TestStartRejectsBadPoster(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	dir := t.TempDir()
	text := filepath.Join(dir, "qr.gif")
	if err := os.WriteFile(text, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "folder.png")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"relative path":   "qr.png",
		"missing file":    filepath.Join(dir, "missing.png"),
		"wrong extension": text,
		"folder":          folder,
		"control char":    filepath.Join(dir, "qr\n.png"),
	}
	for name, poster := range cases {
		t.Run(name, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "l")
			_, err := Start(context.Background(), f.env, StartOptions{
				Name: "pixel-test", Port: 5570, Poster: poster, LogPath: logPath,
			})
			if err == nil {
				t.Fatal("Start accepted a bad poster")
			}
			if fileExists(f.path("emulator.args")) {
				t.Fatal("a rejected poster still launched the emulator")
			}
			if fileExists(logPath) {
				t.Fatal("a rejected poster still created the emulator log")
			}
		})
	}
}

func TestWaitBootSucceedsAfterPolls(t *testing.T) {
	shrink(t, &bootPollInterval, 10*time.Millisecond)
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.set(t, "ready_after", "2")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})

	if err := WaitBoot(context.Background(), f.env, 5570, 5*time.Second, p.Done); err != nil {
		t.Fatalf("WaitBoot: %v", err)
	}
	if got := strings.TrimSpace(f.read(t, "getprop_count")); got != "3" {
		t.Errorf("getprop calls = %s, want 3", got)
	}
}

func TestWaitBootTimeout(t *testing.T) {
	shrink(t, &bootPollInterval, 10*time.Millisecond)
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.set(t, "ready_after", "1000000")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})

	err := WaitBoot(context.Background(), f.env, 5570, 150*time.Millisecond, p.Done)
	if err == nil || !strings.Contains(err.Error(), "did not finish booting") {
		t.Fatalf("WaitBoot err = %v, want a timeout error", err)
	}
}

func TestWaitBootReportsEmulatorExit(t *testing.T) {
	shrink(t, &bootPollInterval, 10*time.Millisecond)
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.set(t, "ready_after", "1000000")
	f.touch(t, "exit_now")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})

	err := WaitBoot(context.Background(), f.env, 5570, 5*time.Second, p.Done)
	if err == nil || !strings.Contains(err.Error(), "exited before it finished booting") {
		t.Fatalf("WaitBoot err = %v, want an exited error", err)
	}
}

func TestWaitBootHonoursContext(t *testing.T) {
	shrink(t, &bootPollInterval, 10*time.Millisecond)
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	f.set(t, "ready_after", "1000000")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := WaitBoot(ctx, f.env, 5570, time.Minute, nil); err == nil {
		t.Fatal("WaitBoot ignored a cancelled context")
	}
}

func TestStopHonoursEmuKill(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.pid"))
	f.touch(t, "honour_kill")

	began := time.Now()
	if err := Stop(context.Background(), f.env, 5570, p.PID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if time.Since(began) > 5*time.Second {
		t.Errorf("Stop took %s, want a quick adb kill", time.Since(began))
	}
	if alive(p.PID) {
		t.Fatal("emulator still running after Stop")
	}
	waitDone(t, p.Done)
	if log := f.read(t, "adb.log"); !strings.Contains(log, "-s emulator-5570 emu kill") {
		t.Errorf("adb.log = %q, want the emu kill call", log)
	}
	if _, ok := readRunRecords(f.env)["pixel-test"]; ok {
		t.Error("run record still present after Stop")
	}
}

func TestStopEscalatesToSIGKILL(t *testing.T) {
	shrink(t, &stopExitWait, 300*time.Millisecond)
	shrink(t, &stopTermWait, 300*time.Millisecond)
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	// Nothing answers emu kill, and the emulator ignores TERM. Only SIGKILL works.
	f.touch(t, "ignore_term")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.pid"))

	if err := Stop(context.Background(), f.env, 5570, p.PID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if alive(p.PID) {
		t.Fatal("emulator survived SIGKILL")
	}
}

func TestStopAlreadyGone(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	p := f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: filepath.Join(t.TempDir(), "l")})
	waitFile(t, f.path("emulator.pid"))
	f.touch(t, "honour_kill")
	if err := Stop(context.Background(), f.env, 5570, p.PID); err != nil {
		t.Fatal(err)
	}
	waitDone(t, p.Done)
	if err := Stop(context.Background(), f.env, 5570, p.PID); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
}

func TestParseRunningMatchesRecordedPidsOnly(t *testing.T) {
	ps := strings.Join([]string{
		"  101 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -avd pixel-test -no-window -port 5570 -sysdir x",
		"  102 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -avd useremu -no-window -port 5554 -sysdir y",
		"  103 /sdk/emulator/emulator -avd pixel-test -port 5570",
		"  104 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -port 5572",
		"  105 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -avd tail -no-window -port 5576 -sysdir z",
		"  106 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -avd two -no-window -port 5573",
		"  107 /bin/sleep 1000",
		"malformed line",
		"",
	}, "\n")
	recorded := map[string]int{
		"pixel-test": 101, // same pid: ours
		"tail":       999, // record names a different pid: not ours
		"two":        106, // invalid port 5573 (odd): skipped
	}
	got := parseRunning(ps, recorded)
	want := []Running{{Name: "pixel-test", Port: 5570, PID: 101, Window: false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseRunning = %+v\nwant %+v", got, want)
	}
	if parseRunning(ps, nil) != nil {
		t.Fatal("with no run records nothing may match")
	}
}

// TestParseRunningWindowMode covers both qemu binaries. The windowed binary is
// the one a run with a window uses, and only -no-window marks a headless run.
func TestParseRunningWindowMode(t *testing.T) {
	ps := strings.Join([]string{
		"  201 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-headless -avd headless-one -no-audio -no-window -port 5570 -sysdir x",
		"  202 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64 -avd windowed-one -no-audio -gpu host -port 5572 -sysdir y",
		"  203 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64 -avd not-recorded -port 5574",
		"  204 /sdk/emulator/qemu/darwin-aarch64/qemu-system-aarch64-x86 -avd other-arch -port 5576",
		"  205 /bin/sh -c qemu-system-aarch64-headless -avd sneaky -port 5578",
	}, "\n")
	recorded := map[string]int{
		"headless-one": 201,
		"windowed-one": 202,
		"not-recorded": 999,
		"other-arch":   204,
		"sneaky":       205,
	}
	got := parseRunning(ps, recorded)
	want := []Running{
		{Name: "headless-one", Port: 5570, PID: 201, Window: false},
		{Name: "windowed-one", Port: 5572, PID: 202, Window: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseRunning = %+v\nwant %+v", got, want)
	}
}

func TestRunRecordRoundTrip(t *testing.T) {
	env := Env{Home: t.TempDir()}
	if got := readRunRecords(env); len(got) != 0 {
		t.Fatalf("readRunRecords on an empty home = %v", got)
	}
	if err := writeRunRecord(env, "pixel-test", 4242); err != nil {
		t.Fatal(err)
	}
	if got := readRunRecords(env); got["pixel-test"] != 4242 {
		t.Fatalf("readRunRecords = %v, want pixel-test=4242", got)
	}
	forgetRunRecords(env, 4242)
	if got := readRunRecords(env); len(got) != 0 {
		t.Fatalf("record survived forgetRunRecords: %v", got)
	}
}

// TestFindRunningFindsRecordedOnly runs two fake qemu processes (shell scripts
// with that name) under a real ps. Only the one with a run record is returned.
// The other stands in for the user's own emulator.
func TestFindRunningFindsRecordedOnly(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("ps output is checked on macOS only")
	}
	base := t.TempDir()
	env := Env{SDKRoot: base, Home: filepath.Join(base, "home"), AVDHome: filepath.Join(base, "avd"), ADBPort: DefaultADBPort}
	qemu := filepath.Join(base, "qemu-system-aarch64-headless")
	writeScript(t, qemu, "while :; do sleep 1; done\n")

	spawn := func(avd, port string) int {
		cmd := exec.Command(qemu, "-avd", avd, "-no-window", "-port", port)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pid := cmd.Process.Pid
		t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
		return pid
	}
	mine := spawn("pixel-test", "5570")
	spawn("useremu", "5554")
	if err := writeRunRecord(env, "pixel-test", mine); err != nil {
		t.Fatal(err)
	}
	// A windowed run uses the non-headless qemu binary.
	windowedQemu := filepath.Join(base, "qemu-system-aarch64")
	writeScript(t, windowedQemu, "while :; do sleep 1; done\n")
	cmd := exec.Command(windowedQemu, "-avd", "windowed", "-port", "5572", "-gpu", "host")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	windowed := cmd.Process.Pid
	t.Cleanup(func() { _ = syscall.Kill(-windowed, syscall.SIGKILL) })
	if err := writeRunRecord(env, "windowed", windowed); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var got []Running
	for time.Now().Before(deadline) {
		var err error
		got, err = FindRunning(env)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	want := []Running{
		{Name: "pixel-test", Port: 5570, PID: mine, Window: false},
		{Name: "windowed", Port: 5572, PID: windowed, Window: true},
	}
	sort.Slice(got, func(i, j int) bool { return got[i].Name < got[j].Name })
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FindRunning = %+v, want %+v", got, want)
	}
}

func TestStartSerialFlag(t *testing.T) {
	f := newFixture(t)
	f.makeAVD(t, "pixel-test")
	logPath := filepath.Join(t.TempDir(), "emulator.log")
	f.start(t, StartOptions{Name: "pixel-test", Port: 5570, LogPath: logPath, Serial: "DYABC123XYZ9"})
	waitFile(t, f.path("emulator.pid"))
	// The serial follows -port, and the built-in -gpu host comes after it.
	want := "-avd pixel-test -no-window -no-audio -no-snapshot -no-boot-anim -port 5570 -android-serialno DYABC123XYZ9 -gpu host\n"
	if got := f.read(t, "emulator.args"); got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
}

func TestStartRejectsBadSerialWithoutLaunching(t *testing.T) {
	for _, serial := range []string{"abcde", strings.Repeat("A", 21), "DY-12345", "DY 12345", "DY_12345", "DYé12345"} {
		f := newFixture(t)
		f.makeAVD(t, "pixel-test")
		logPath := filepath.Join(t.TempDir(), "emulator.log")
		_, err := Start(context.Background(), f.env, StartOptions{Name: "pixel-test", Port: 5570, LogPath: logPath, Serial: serial})
		if err == nil {
			t.Errorf("serial %q: Start accepted it", serial)
			continue
		}
		if fileExists(f.path("emulator.args")) {
			t.Errorf("serial %q: the emulator was launched", serial)
		}
	}
}

func TestValidSerial(t *testing.T) {
	for _, s := range []string{"ABCDEF", "abcdef", "DY7K2QZ9M4", strings.Repeat("A", 20)} {
		if err := ValidSerial(s); err != nil {
			t.Errorf("ValidSerial(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range []string{"", "ABCDE", strings.Repeat("A", 21), "DY-7K2QZ9M4", "DY 7K2Q", "DY7K2QZ9M4_", "DY7K2QZ9Mé"} {
		if err := ValidSerial(s); err == nil {
			t.Errorf("ValidSerial(%q) = nil, want an error", s)
		}
	}
}
