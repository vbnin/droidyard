package emuconsole

import (
	"bufio"
	"context"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const testToken = "secret"

// fakeEmu is a console on 127.0.0.1:0. It sends the banner, checks the auth
// line against testToken, then passes each command to reply. It records every
// line it receives (auth included). It answers only what reply returns.
type fakeEmu struct {
	addr  string
	mu    sync.Mutex
	lines []string
	conn  net.Conn
}

// Lines returns a copy of every line received so far.
func (f *fakeEmu) Lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}

func (f *fakeEmu) record(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, line)
}

const fakeBanner = "Android Console: Authentication required\r\n" +
	"Android Console: Type 'help' for a list of commands\r\n" +
	"OK\r\n"

func okReply(string) string { return "OK\r\n" }

func listen(t *testing.T) (net.Listener, *fakeEmu) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeEmu{addr: ln.Addr().String()}
	t.Cleanup(func() {
		ln.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.conn != nil {
			f.conn.Close()
		}
	})
	return ln, f
}

func startFake(t *testing.T, reply func(cmd string) string) *fakeEmu {
	t.Helper()
	ln, f := listen(t)
	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conn = nc
		f.mu.Unlock()
		r := bufio.NewReader(nc)
		_, _ = io.WriteString(nc, fakeBanner)
		first, err := r.ReadString('\n')
		if err != nil {
			return
		}
		auth := strings.TrimRight(first, "\r\n")
		f.record(auth)
		if auth != "auth "+testToken {
			_, _ = io.WriteString(nc, "KO: invalid password\r\n")
			return
		}
		_, _ = io.WriteString(nc, "OK\r\n")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.TrimRight(line, "\r\n")
			f.record(cmd)
			if out := reply(cmd); out != "" {
				_, _ = io.WriteString(nc, out)
			}
		}
	}()
	return f
}

// startSilent accepts one connection and never writes to it.
func startSilent(t *testing.T) *fakeEmu {
	t.Helper()
	ln, f := listen(t)
	go func() {
		nc, err := ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conn = nc
		f.mu.Unlock()
		_, _ = io.Copy(io.Discard, nc)
	}()
	return f
}

// connect starts a fake console that answers OK and dials it.
func connect(t *testing.T, reply func(string) string) (*Conn, *fakeEmu) {
	t.Helper()
	f := startFake(t, reply)
	c, err := dialAddr(context.Background(), f.addr, testToken)
	if err != nil {
		t.Fatalf("dialAddr: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c, f
}

func shortTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := commandTimeout
	commandTimeout = d
	t.Cleanup(func() { commandTimeout = old })
}

func TestDialAddrAuthOKAndDo(t *testing.T) {
	c, f := connect(t, func(cmd string) string {
		if cmd == "help" {
			return "one\r\ntwo\r\nOK\r\n"
		}
		return "OK\r\n"
	})
	got, err := c.Do("help")
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got != "one\ntwo" {
		t.Errorf("Do reply = %q, want %q", got, "one\ntwo")
	}
	want := []string{"auth " + testToken, "help"}
	if lines := f.Lines(); !reflect.DeepEqual(lines, want) {
		t.Errorf("server saw %q, want %q", lines, want)
	}
}

func TestDialAddrWrongToken(t *testing.T) {
	f := startFake(t, okReply)
	_, err := dialAddr(context.Background(), f.addr, "wrong")
	if err == nil {
		t.Fatal("dialAddr with wrong token: want error, got nil")
	}
	if !strings.Contains(err.Error(), "authentication failed") {
		t.Errorf("error = %v, want authentication failure", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("error leaks the token: %v", err)
	}
}

func TestDialAddrRejectsTokenWithControlCharacter(t *testing.T) {
	// The check runs before any connection, so no server is needed.
	_, err := dialAddr(context.Background(), "127.0.0.1:1", "abc\ndef")
	if err == nil || !strings.Contains(err.Error(), "control character") {
		t.Fatalf("error = %v, want control character error", err)
	}
}

func TestDialPortRange(t *testing.T) {
	// Each port fails before the token file is read, so no network is used.
	missing := filepath.Join(t.TempDir(), "no-token")
	for _, port := range []int{-2, 0, 5552, 5553, 5555, 5683, 5684, 5685, 65536} {
		_, err := Dial(context.Background(), port, missing)
		if err == nil || !strings.Contains(err.Error(), "not an emulator console port") {
			t.Errorf("Dial(port %d) error = %v, want port range error", port, err)
		}
	}
}

func TestDialValidPortReadsToken(t *testing.T) {
	// The port is in range, so the missing token file is the first error.
	// Dial never reaches the network here.
	missing := filepath.Join(t.TempDir(), "no-token")
	for _, port := range []int{5554, 5682} {
		_, err := Dial(context.Background(), port, missing)
		if err == nil || !strings.Contains(err.Error(), "read console token") {
			t.Errorf("Dial(port %d) error = %v, want token read error", port, err)
		}
	}
}

func TestDialEmptyTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(" \r\n\t"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Dial(context.Background(), 5554, path)
	if err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Errorf("error = %v, want empty token error", err)
	}
}

func TestDoRejectsBadCommandsBeforeWriting(t *testing.T) {
	cases := map[string]string{
		"CR":       "rotate\r",
		"LF":       "rotate\nsms send 5551234 hi",
		"NUL":      "rotate\x00",
		"DEL":      "rotate\x7f",
		"tab":      "power\tcapacity 5",
		"too long": strings.Repeat("a", maxCommandLen+1),
	}
	for name, cmd := range cases {
		t.Run(name, func(t *testing.T) {
			c, f := connect(t, okReply)
			if _, err := c.Do(cmd); err == nil {
				t.Fatalf("Do(%q): want error, got nil", cmd)
			}
			assertNothingWritten(t, c, f)
		})
	}
}

// assertNothingWritten sends a marker command and checks that the server saw
// nothing between the auth line and the marker.
func assertNothingWritten(t *testing.T, c *Conn, f *fakeEmu) {
	t.Helper()
	if _, err := c.Do("sync"); err != nil {
		t.Fatalf("sync Do: %v", err)
	}
	want := []string{"auth " + testToken, "sync"}
	if lines := f.Lines(); !reflect.DeepEqual(lines, want) {
		t.Errorf("server saw %q, want only %q (bytes were written)", lines, want)
	}
}

func TestDoLengthLimitAllowsExactly300(t *testing.T) {
	c, f := connect(t, okReply)
	cmd := strings.Repeat("a", maxCommandLen)
	if _, err := c.Do(cmd); err != nil {
		t.Fatalf("Do with %d bytes: %v", maxCommandLen, err)
	}
	if got := f.Lines(); len(got) != 2 || got[1] != cmd {
		t.Errorf("server did not receive the full command")
	}
}

func TestDoKOReplyIsErrorAndConnectionStaysUsable(t *testing.T) {
	c, _ := connect(t, func(cmd string) string {
		if cmd == "bogus" {
			return "KO: unknown command\r\n"
		}
		return "OK\r\n"
	})
	_, err := c.Do("bogus")
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("Do(bogus) error = %v, want KO text", err)
	}
	if _, err := c.Do("rotate"); err != nil {
		t.Errorf("Do after KO: %v (a KO reply should not close the connection)", err)
	}
}

func TestDoTimeoutWhenServerSilent(t *testing.T) {
	shortTimeout(t, 200*time.Millisecond)
	c, _ := connect(t, func(cmd string) string {
		if cmd == "silent" {
			return ""
		}
		return "OK\r\n"
	})
	start := time.Now()
	if _, err := c.Do("silent"); err == nil {
		t.Fatal("Do against a silent server: want timeout error, got nil")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("timeout took %v, want about 200ms", elapsed)
	}
	// A timed-out reply stream is out of step, so the connection is closed.
	if _, err := c.Do("rotate"); err == nil {
		t.Error("Do after timeout: want error (connection closed), got nil")
	}
}

func TestDialTimeoutWhenBannerSilent(t *testing.T) {
	shortTimeout(t, 200*time.Millisecond)
	f := startSilent(t)
	start := time.Now()
	_, err := dialAddr(context.Background(), f.addr, testToken)
	if err == nil {
		t.Fatal("dialAddr against a silent server: want error, got nil")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("dial timeout took %v, want about 200ms", elapsed)
	}
}

func TestDialCancelledContextAbortsHandshake(t *testing.T) {
	f := startSilent(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if _, err := dialAddr(ctx, f.addr, testToken); err == nil {
		t.Fatal("dialAddr with cancelled context: want error, got nil")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("cancel took %v, want about 100ms", elapsed)
	}
}

func TestWrappersSendExactCommandLines(t *testing.T) {
	cases := []struct {
		name string
		call func(c *Conn) error
		want []string
	}{
		{"battery charging", func(c *Conn) error { return c.Battery(50, true, "charging") },
			[]string{"power capacity 50", "power ac on", "power status charging"}},
		{"battery off unknown", func(c *Conn) error { return c.Battery(0, false, "unknown") },
			[]string{"power capacity 0", "power ac off", "power status unknown"}},
		{"battery full 100", func(c *Conn) error { return c.Battery(100, false, "full") },
			[]string{"power capacity 100", "power ac off", "power status full"}},
		{"battery not-charging", func(c *Conn) error { return c.Battery(7, false, "not-charging") },
			[]string{"power capacity 7", "power ac off", "power status not-charging"}},
		{"battery discharging", func(c *Conn) error { return c.Battery(1, false, "discharging") },
			[]string{"power capacity 1", "power ac off", "power status discharging"}},
		{"geo fix", func(c *Conn) error { return c.GeoFix(-122.4194, 37.7749) },
			[]string{"geo fix -122.419400 37.774900"}},
		{"geo fix limits", func(c *Conn) error { return c.GeoFix(180, -90) },
			[]string{"geo fix 180.000000 -90.000000"}},
		{"network speed", func(c *Conn) error { return c.NetworkSpeed("lte") },
			[]string{"network speed lte"}},
		{"network speed full", func(c *Conn) error { return c.NetworkSpeed("full") },
			[]string{"network speed full"}},
		{"network delay", func(c *Conn) error { return c.NetworkDelay("none") },
			[]string{"network delay none"}},
		{"call with plus", func(c *Conn) error { return c.Call("+14155550123") },
			[]string{"gsm call +14155550123"}},
		{"call short", func(c *Conn) error { return c.Call("123") },
			[]string{"gsm call 123"}},
		{"hang up", func(c *Conn) error { return c.HangUp("5551234") },
			[]string{"gsm cancel 5551234"}},
		{"sms", func(c *Conn) error { return c.SMS("5551234", "Hello, world ~!") },
			[]string{"sms send 5551234 Hello, world ~!"}},
		{"sms 140 bytes", func(c *Conn) error { return c.SMS("5551234", strings.Repeat("x", 140)) },
			[]string{"sms send 5551234 " + strings.Repeat("x", 140)}},
		{"snapshot save", func(c *Conn) error { return c.SnapshotSave("boot_1-a") },
			[]string{"avd snapshot save boot_1-a"}},
		{"snapshot load", func(c *Conn) error { return c.SnapshotLoad("qa") },
			[]string{"avd snapshot load qa"}},
		{"snapshot delete", func(c *Conn) error { return c.SnapshotDelete(strings.Repeat("z", 40)) },
			[]string{"avd snapshot delete " + strings.Repeat("z", 40)}},
		{"rotate", func(c *Conn) error { return c.Rotate() },
			[]string{"rotate"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, f := connect(t, okReply)
			if err := tc.call(c); err != nil {
				t.Fatalf("wrapper: %v", err)
			}
			// The server records each line before it answers, so after the
			// wrapper returns every command it sent is already recorded.
			got := f.Lines()[1:]
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("commands = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWrappersRejectBadArgumentsBeforeWriting(t *testing.T) {
	cases := []struct {
		name string
		call func(c *Conn) error
	}{
		{"battery level high", func(c *Conn) error { return c.Battery(101, false, "full") }},
		{"battery level low", func(c *Conn) error { return c.Battery(-1, false, "full") }},
		{"battery bad status", func(c *Conn) error { return c.Battery(50, true, "boosting") }},
		{"battery status injection", func(c *Conn) error { return c.Battery(50, true, "full\nrotate") }},
		{"geo lon high", func(c *Conn) error { return c.GeoFix(180.1, 0) }},
		{"geo lon low", func(c *Conn) error { return c.GeoFix(-181, 0) }},
		{"geo lat high", func(c *Conn) error { return c.GeoFix(0, 90.5) }},
		{"geo lat low", func(c *Conn) error { return c.GeoFix(0, -91) }},
		{"geo lon NaN", func(c *Conn) error { return c.GeoFix(math.NaN(), 0) }},
		{"geo lat NaN", func(c *Conn) error { return c.GeoFix(0, math.NaN()) }},
		{"speed unknown", func(c *Conn) error { return c.NetworkSpeed("5g") }},
		{"speed injection", func(c *Conn) error { return c.NetworkSpeed("lte\nrotate") }},
		{"speed empty", func(c *Conn) error { return c.NetworkSpeed("") }},
		{"delay full is not a delay", func(c *Conn) error { return c.NetworkDelay("full") }},
		{"delay unknown", func(c *Conn) error { return c.NetworkDelay("lte") }},
		{"call too short", func(c *Conn) error { return c.Call("12") }},
		{"call too long", func(c *Conn) error { return c.Call("1234567890123456789012345") }},
		{"call letters", func(c *Conn) error { return c.Call("555-1234") }},
		{"call bare plus", func(c *Conn) error { return c.Call("+") }},
		{"call newline", func(c *Conn) error { return c.Call("5551234\nrotate") }},
		{"call trailing newline", func(c *Conn) error { return c.Call("5551234\n") }},
		{"hang up letters", func(c *Conn) error { return c.HangUp("abc") }},
		{"sms empty text", func(c *Conn) error { return c.SMS("5551234", "") }},
		{"sms newline", func(c *Conn) error { return c.SMS("5551234", "a\nb") }},
		{"sms carriage return", func(c *Conn) error { return c.SMS("5551234", "a\rb") }},
		{"sms 141 bytes", func(c *Conn) error { return c.SMS("5551234", strings.Repeat("x", 141)) }},
		{"sms non-ASCII", func(c *Conn) error { return c.SMS("5551234", "café") }},
		{"sms DEL", func(c *Conn) error { return c.SMS("5551234", "a\x7fb") }},
		{"sms bad number", func(c *Conn) error { return c.SMS("12", "hi") }},
		{"snapshot save newline", func(c *Conn) error { return c.SnapshotSave("a\nb") }},
		{"snapshot save trailing newline", func(c *Conn) error { return c.SnapshotSave("qa\n") }},
		{"snapshot empty", func(c *Conn) error { return c.SnapshotSave("") }},
		{"snapshot space", func(c *Conn) error { return c.SnapshotLoad("has space") }},
		{"snapshot too long", func(c *Conn) error { return c.SnapshotDelete(strings.Repeat("a", 41)) }},
		{"snapshot slash", func(c *Conn) error { return c.SnapshotDelete("../x") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, f := connect(t, okReply)
			if err := tc.call(c); err == nil {
				t.Fatal("want error, got nil")
			}
			assertNothingWritten(t, c, f)
		})
	}
}

// Captured live from emulator 36.5.11 with one snapshot. The title line text
// is the one part not seen in a second capture.
const (
	snapTitle  = "List of snapshots present on all disks:"
	snapHeader = "ID        TAG                 VM SIZE                DATE       VM CLOCK"
	snapRow1   = "--        snap1                   68M 2026-11-24 00:42:08   00:01:36.274"
	snapRow2   = "--        boot_2                  12M 2026-11-24 01:10:00   00:03:12.001"
	snapRowNum = "3         qa                      40M 2026-11-24 01:11:30   00:04:02.500"
)

func TestSnapshotListParsesLines(t *testing.T) {
	cases := []struct {
		name  string
		reply string
		want  []string
	}{
		{"captured with title line", snapTitle + "\r\n" + snapHeader + "\r\n" + snapRow1 + "\r\nOK\r\n", []string{"snap1"}},
		{"captured without title line", snapHeader + "\r\n" + snapRow1 + "\r\nOK\r\n", []string{"snap1"}},
		{"two snapshots", snapTitle + "\r\n" + snapHeader + "\r\n" + snapRow1 + "\r\n" + snapRow2 + "\r\nOK\r\n", []string{"snap1", "boot_2"}},
		{"numeric id row", snapHeader + "\r\n" + snapRowNum + "\r\nOK\r\n", []string{"qa"}},
		{"none, with title and header", snapTitle + "\r\n" + snapHeader + "\r\nOK\r\n", []string{}},
		{"header only, no title", snapHeader + "\r\nOK\r\n", []string{}},
		{"empty reply", "OK\r\n", []string{}},
		{"garbage lines are ignored", "stuff here\r\n-- bad!tag 68M\r\n--\r\n7\r\nbad name spaces\r\n" + snapRow1 + "\r\nOK\r\n", []string{"snap1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, f := connect(t, func(cmd string) string {
				if cmd == "avd snapshot list" {
					return tc.reply
				}
				return "OK\r\n"
			})
			got, err := c.SnapshotList()
			if err != nil {
				t.Fatalf("SnapshotList: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("SnapshotList = %q, want %q", got, tc.want)
			}
			if lines := f.Lines(); lines[len(lines)-1] != "avd snapshot list" {
				t.Errorf("last command = %q, want avd snapshot list", lines[len(lines)-1])
			}
		})
	}
}

// Old garbage: a KO answer must come back as an error, never as names.
func TestSnapshotListKOReplyIsNotNames(t *testing.T) {
	c, _ := connect(t, func(cmd string) string {
		if cmd == "avd snapshot list" {
			return "KO: snapshots unavailable\r\n"
		}
		return "OK\r\n"
	})
	got, err := c.SnapshotList()
	if err == nil {
		t.Fatalf("SnapshotList = %q, want error", got)
	}
	if got != nil {
		t.Errorf("SnapshotList names = %q, want none", got)
	}
}

func TestWrapperKOReplyIsError(t *testing.T) {
	c, _ := connect(t, func(cmd string) string {
		if cmd == "rotate" {
			return "KO: no such thing\r\n"
		}
		return "OK\r\n"
	})
	err := c.Rotate()
	if err == nil || !strings.Contains(err.Error(), "no such thing") {
		t.Errorf("Rotate error = %v, want KO text", err)
	}
}

func TestSnapshotLoadCallbackErrorIsPlain(t *testing.T) {
	c, _ := connect(t, func(cmd string) string {
		if cmd == "avd snapshot load X" {
			return "KO: Error -1 from the snapshot callback\r\n"
		}
		return "OK\r\n"
	})
	err := c.SnapshotLoad("X")
	if err == nil {
		t.Fatal("SnapshotLoad error = nil, want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "could not load snapshot X") {
		t.Errorf("SnapshotLoad error = %q, want plain-words text naming snapshot X", msg)
	}
	if !strings.Contains(msg, "Error -1 from the snapshot callback") {
		t.Errorf("SnapshotLoad error = %q, want original KO text kept", msg)
	}
}

func TestSnapshotLoadOtherKOIsNotRewritten(t *testing.T) {
	c, _ := connect(t, func(cmd string) string {
		if cmd == "avd snapshot load X" {
			return "KO: no such snapshot\r\n"
		}
		return "OK\r\n"
	})
	err := c.SnapshotLoad("X")
	if err == nil {
		t.Fatal("SnapshotLoad error = nil, want error")
	}
	msg := err.Error()
	if strings.Contains(msg, "could not load snapshot") {
		t.Errorf("SnapshotLoad error = %q, want unchanged KO text", msg)
	}
	if !strings.Contains(msg, "no such snapshot") {
		t.Errorf("SnapshotLoad error = %q, want KO text", msg)
	}
}
