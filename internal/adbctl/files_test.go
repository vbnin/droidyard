package adbctl

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckDevicePathAccepts(t *testing.T) {
	cases := map[string]string{
		"/sdcard/Download/a.txt":         "/sdcard/Download/a.txt",
		"/sdcard//Download/./a.txt":      "/sdcard/Download/a.txt",
		"/storage/emulated/0/DCIM/x.jpg": "/storage/emulated/0/DCIM/x.jpg",
		"/data/local/tmp/run.sh":         "/data/local/tmp/run.sh",
		"/sdcard/a'; rm -rf /sdcard; '":  "/sdcard/a'; rm -rf /sdcard; '",
	}
	for in, want := range cases {
		got, err := checkDevicePath(in)
		if err != nil {
			t.Errorf("checkDevicePath(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("checkDevicePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckDevicePathRejects(t *testing.T) {
	bad := []string{
		"",
		"sdcard/x",
		"/sdcard",
		"/sdcard/",
		"/storage/emulated/0",
		"/etc/passwd",
		"/data/data/com.example/files",
		"/data/local/tmp",
		"../x",
		"/sdcard/../etc/passwd",
		"/sdcard/a/..",
		"/sdcard/a/../../data/x",
		"/data/local/tmp/../../../etc",
		"/sdcard/a\nb",
		"/sdcard/a\x00b",
		"/sdcard/a\x7fb",
	}
	for _, p := range bad {
		if got, err := checkDevicePath(p); err == nil {
			t.Errorf("checkDevicePath(%q) = %q, want error", p, got)
		}
	}
}

func TestPushRunsPush(t *testing.T) {
	host := filepath.Join(t.TempDir(), "a.bin")
	writeHostFile(t, host)
	r := &fakeRunner{reply: fixed("1 file pushed\n", nil)}
	if err := New(r, "S").Push(context.Background(), host, "/sdcard//Download/./a.bin"); err != nil {
		t.Fatalf("Push: %v", err)
	}
	expectOneCall(t, r, "push", host, "/sdcard/Download/a.bin")
}

func TestPushRunErrorIsReturned(t *testing.T) {
	host := filepath.Join(t.TempDir(), "a.bin")
	writeHostFile(t, host)
	r := &fakeRunner{reply: fixed("", errors.New("remote secure_mkdirs failed"))}
	if err := New(r, "S").Push(context.Background(), host, "/sdcard/Download/a.bin"); err == nil {
		t.Fatal("expected error when adb fails")
	}
}

func TestPushRejects(t *testing.T) {
	dir := t.TempDir()
	host := filepath.Join(dir, "a.bin")
	writeHostFile(t, host)
	folder := filepath.Join(dir, "folder")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	huge := filepath.Join(dir, "huge.bin")
	sparseFile(t, huge, maxPushBytes+1)

	cases := []struct {
		name, host, device string
	}{
		{"relative host path", "a.bin", "/sdcard/a.bin"},
		{"missing host file", filepath.Join(dir, "missing.bin"), "/sdcard/a.bin"},
		{"host directory", folder, "/sdcard/a.bin"},
		{"over 1 GiB", huge, "/sdcard/a.bin"},
		{"device path outside folders", host, "/etc/a.bin"},
		{"device path with ..", host, "/sdcard/../etc/a.bin"},
		{"device path with newline", host, "/sdcard/a\nb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").Push(context.Background(), tc.host, tc.device); err == nil {
				t.Fatal("expected error")
			}
			expectNoCalls(t, r)
		})
	}
}

func TestPullRunsPull(t *testing.T) {
	host := filepath.Join(t.TempDir(), "a.bin")
	r := &fakeRunner{reply: fixed("1 file pulled\n", nil)}
	if err := New(r, "S").Pull(context.Background(), "/sdcard//Download/./a.bin", host); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	expectOneCall(t, r, "pull", "/sdcard/Download/a.bin", host)
}

func TestPullRefusesExistingFile(t *testing.T) {
	host := filepath.Join(t.TempDir(), "a.bin")
	writeHostFile(t, host)
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").Pull(context.Background(), "/sdcard/Download/a.bin", host); err == nil {
		t.Fatal("expected error when the host file exists")
	}
	expectNoCalls(t, r)
	if data, _ := os.ReadFile(host); string(data) != "data" {
		t.Errorf("existing host file changed to %q", data)
	}
}

func TestPullRejects(t *testing.T) {
	dir := t.TempDir()
	dangling := filepath.Join(dir, "dangling.bin")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), dangling); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, device, host string
	}{
		{"missing host folder", "/sdcard/a.bin", filepath.Join(dir, "no-such-dir", "a.bin")},
		{"relative host path", "/sdcard/a.bin", "a.bin"},
		{"existing dangling symlink", "/sdcard/a.bin", dangling},
		{"device path outside folders", "/data/data/x/a.bin", filepath.Join(dir, "a.bin")},
		{"device path with ..", "/sdcard/../a.bin", filepath.Join(dir, "a.bin")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").Pull(context.Background(), tc.device, tc.host); err == nil {
				t.Fatal("expected error")
			}
			expectNoCalls(t, r)
		})
	}
}

func TestDeleteFileRunsRmQuoted(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").DeleteFile(context.Background(), "/sdcard/Download/a.bin"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	expectOneCall(t, r, "shell", "rm", "-f", "'/sdcard/Download/a.bin'")
}

func TestDeleteFileInjectionStaysOneArgument(t *testing.T) {
	p := "/sdcard/a'; rm -rf /sdcard; '"
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").DeleteFile(context.Background(), p); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	expectOneCall(t, r, "shell", "rm", "-f", `'/sdcard/a'\''; rm -rf /sdcard; '\'''`)
}

func TestDeleteFileGlobIsNotExpanded(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").DeleteFile(context.Background(), "/sdcard/Download/*"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	expectOneCall(t, r, "shell", "rm", "-f", "'/sdcard/Download/*'")
}

func TestDeleteFileRejects(t *testing.T) {
	bad := []string{
		"/sdcard/Download/",
		"/sdcard/Download/..",
		"/sdcard",
		"/data/data/com.example/files/x",
		"../etc/passwd",
		"/sdcard/a\nb",
		"",
	}
	for _, p := range bad {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").DeleteFile(context.Background(), p); err == nil {
			t.Errorf("DeleteFile(%q): expected error", p)
		}
		expectNoCalls(t, r)
	}
}

func TestDeleteFileRunError(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").DeleteFile(context.Background(), "/sdcard/a.bin"); err == nil {
		t.Fatal("expected error when adb fails")
	}
}
