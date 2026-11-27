package adbctl

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// expectCall checks that the fake runner saw exactly one call with these args
// on serial "S".
func expectCall(t *testing.T, r *fakeRunner, args ...string) {
	t.Helper()
	if len(r.calls) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(r.calls))
	}
	want := fakeCall{serial: "S", args: args}
	if !reflect.DeepEqual(r.calls[0], want) {
		t.Errorf("call = %+v, want %+v", r.calls[0], want)
	}
}

func pngBytes(n int) string {
	return pngSignature + strings.Repeat("a", n)
}

func TestScreenshotReturnsPNG(t *testing.T) {
	want := pngBytes(64)
	r := &fakeRunner{reply: fixed(want, nil)}
	got, err := New(r, "S").Screenshot(context.Background())
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	expectCall(t, r, "exec-out", "screencap", "-p")
	if string(got) != want {
		t.Errorf("returned %d bytes, want the %d PNG bytes unchanged", len(got), len(want))
	}
}

func TestScreenshotAcceptsSizeLimit(t *testing.T) {
	out := pngBytes(maxScreenshotBytes - len(pngSignature))
	r := &fakeRunner{reply: fixed(out, nil)}
	got, err := New(r, "S").Screenshot(context.Background())
	if err != nil {
		t.Fatalf("PNG of exactly %d bytes rejected: %v", maxScreenshotBytes, err)
	}
	if len(got) != maxScreenshotBytes {
		t.Errorf("len = %d, want %d", len(got), maxScreenshotBytes)
	}
}

func TestScreenshotRejectsWrongSignature(t *testing.T) {
	out := "GIF89a" + strings.Repeat("x", 200)
	r := &fakeRunner{reply: fixed(out, nil)}
	got, err := New(r, "S").Screenshot(context.Background())
	if err == nil {
		t.Fatal("expected error for non-PNG output")
	}
	if got != nil {
		t.Errorf("returned %d bytes with an error, want nil", len(got))
	}
	msg := err.Error()
	if !strings.Contains(msg, "GIF89a") {
		t.Errorf("error %q does not show the start of the output as text", msg)
	}
	if n := strings.Count(msg, "x"); n != 80-len("GIF89a") {
		t.Errorf("error shows %d bytes of the output, want exactly 80 bytes", n+len("GIF89a"))
	}
}

func TestScreenshotBinaryPrefixShownAsText(t *testing.T) {
	// Not a PNG. The error must show the bytes as escapes, never raw.
	out := "\x00\x01\x02ABC" + strings.Repeat("\xff", 100)
	r := &fakeRunner{reply: fixed(out, nil)}
	_, err := New(r, "S").Screenshot(context.Background())
	if err == nil {
		t.Fatal("expected error for binary non-PNG output")
	}
	msg := err.Error()
	for i := 0; i < len(msg); i++ {
		if c := msg[i]; c < 0x20 || c == 0x7f {
			t.Fatalf("error contains control byte 0x%02x: %q", c, msg)
		}
	}
	if !strings.Contains(msg, `\x00\x01\x02ABC`) {
		t.Errorf("error %q does not show the escaped prefix", msg)
	}
}

func TestScreenshotRejectsOversize(t *testing.T) {
	out := pngBytes(maxScreenshotBytes)
	r := &fakeRunner{reply: fixed(out, nil)}
	got, err := New(r, "S").Screenshot(context.Background())
	if err == nil {
		t.Fatalf("expected error for %d bytes, limit is %d", len(out), maxScreenshotBytes)
	}
	if got != nil {
		t.Error("returned bytes with an oversize error, want nil")
	}
	if !strings.Contains(err.Error(), `\x89PNG`) {
		t.Errorf("oversize error %q does not show the first bytes as text", err)
	}
}

func TestScreenshotRunError(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if _, err := New(r, "S").Screenshot(context.Background()); err == nil {
		t.Fatal("expected error when screencap fails")
	}
}

func TestPowerActions(t *testing.T) {
	cases := map[string][]string{
		"screen-off": {"shell", "input", "keyevent", "KEYCODE_SLEEP"},
		"wake":       {"shell", "input", "keyevent", "KEYCODE_WAKEUP"},
		"home":       {"shell", "input", "keyevent", "KEYCODE_HOME"},
		"back":       {"shell", "input", "keyevent", "KEYCODE_BACK"},
		"recents":    {"shell", "input", "keyevent", "KEYCODE_APP_SWITCH"},
		"reboot":     {"reboot"},
	}
	for action, args := range cases {
		t.Run(action, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").Power(context.Background(), action); err != nil {
				t.Fatalf("Power(%q): %v", action, err)
			}
			expectCall(t, r, args...)
		})
	}
}

func TestPowerRejectsUnknownAction(t *testing.T) {
	// "lock" is not an action: Android has no shell lock command.
	for _, action := range []string{"", "lock", "Home", "shutdown", "home; reboot", "KEYCODE_HOME"} {
		r := &fakeRunner{reply: fixed("", nil)}
		err := New(r, "S").Power(context.Background(), action)
		if err == nil || !strings.Contains(err.Error(), "unknown power action") {
			t.Errorf("Power(%q) error = %v, want unknown power action", action, err)
		}
		expectNoCalls(t, r)
	}
}

func TestPowerRunError(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").Power(context.Background(), "home"); err == nil {
		t.Fatal("expected error when input fails")
	}
	if err := New(r, "S").Power(context.Background(), "reboot"); err == nil {
		t.Fatal("expected error when reboot fails")
	}
}

func TestSendTextQuotesAndConvertsSpaces(t *testing.T) {
	cases := map[string]string{
		"hello world":  "'hello%sworld'",
		"it's":         `'it'\''s'`,
		"a; rm -rf /":  "'a;%srm%s-rf%s/'",
		"x $(id) `id`": "'x%s$(id)%s`id`'",
		"$HOME":        "'$HOME'",
		`say "hi"`:     `'say%s"hi"'`,
	}
	for text, quoted := range cases {
		t.Run(text, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").SendText(context.Background(), text); err != nil {
				t.Fatalf("SendText(%q): %v", text, err)
			}
			expectCall(t, r, "shell", "input", "text", quoted)
		})
	}
}

func TestSendTextRejects(t *testing.T) {
	cases := map[string]string{
		"empty":        "",
		"too long":     strings.Repeat("a", maxTextBytes+1),
		"newline":      "a\nb",
		"tab":          "a\tb",
		"DEL":          "a\x7fb",
		"carriage ret": "a\rb",
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").SendText(context.Background(), text); err == nil {
				t.Error("expected error")
			}
			expectNoCalls(t, r)
		})
	}
}

func TestSendTextAcceptsLimit(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	text := strings.Repeat("a", maxTextBytes)
	if err := New(r, "S").SendText(context.Background(), text); err != nil {
		t.Fatalf("text at the limit rejected: %v", err)
	}
	expectCall(t, r, "shell", "input", "text", "'"+text+"'")
}

func TestTap(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").Tap(context.Background(), 10, 20); err != nil {
		t.Fatalf("Tap: %v", err)
	}
	expectCall(t, r, "shell", "input", "tap", "10", "20")
}

func TestTapBounds(t *testing.T) {
	for _, p := range [][2]int{{0, 0}, {maxCoordinate, maxCoordinate}} {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").Tap(context.Background(), p[0], p[1]); err != nil {
			t.Errorf("Tap(%d,%d) rejected: %v", p[0], p[1], err)
		}
	}
	for _, p := range [][2]int{{-1, 0}, {0, -1}, {maxCoordinate + 1, 0}, {0, maxCoordinate + 1}} {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").Tap(context.Background(), p[0], p[1]); err == nil {
			t.Errorf("Tap(%d,%d) accepted, want error", p[0], p[1])
		}
		expectNoCalls(t, r)
	}
}

func TestSwipe(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").Swipe(context.Background(), 1, 2, 3, 4, 300); err != nil {
		t.Fatalf("Swipe: %v", err)
	}
	expectCall(t, r, "shell", "input", "swipe", "1", "2", "3", "4", "300")
}

func TestSwipeBounds(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").Swipe(context.Background(), 0, 0, maxCoordinate, maxCoordinate, maxSwipeMillis); err != nil {
		t.Fatalf("Swipe at the upper limits rejected: %v", err)
	}
	if err := New(r, "S").Swipe(context.Background(), 0, 0, 0, 0, 0); err != nil {
		t.Fatalf("Swipe at zero rejected: %v", err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("runner calls = %d, want 2", len(r.calls))
	}
}

func TestSwipeRejects(t *testing.T) {
	cases := []struct {
		name                  string
		x1, y1, x2, y2, durMs int
	}{
		{"x1 negative", -1, 0, 0, 0, 0},
		{"y1 too large", 0, maxCoordinate + 1, 0, 0, 0},
		{"x2 negative", 0, 0, -1, 0, 0},
		{"y2 too large", 0, 0, 0, maxCoordinate + 1, 0},
		{"duration negative", 0, 0, 0, 0, -1},
		{"duration too long", 0, 0, 0, 0, maxSwipeMillis + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").Swipe(context.Background(), tc.x1, tc.y1, tc.x2, tc.y2, tc.durMs); err == nil {
				t.Error("expected error")
			}
			expectNoCalls(t, r)
		})
	}
}

func TestKeyAccepts(t *testing.T) {
	cases := []string{"KEYCODE_ENTER", "KEYCODE_A1_B2", "66", "0", "999"}
	for _, key := range cases {
		t.Run(key, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").Key(context.Background(), key); err != nil {
				t.Fatalf("Key(%q): %v", key, err)
			}
			expectCall(t, r, "shell", "input", "keyevent", key)
		})
	}
}

func TestKeyRejects(t *testing.T) {
	cases := []string{
		"",
		"1234",
		"-1",
		" 66",
		"66\n",
		"keycode_enter",
		"KEYCODE_",
		"KEYCODE-ENTER",
		"KEYCODE_ENTER; reboot",
		"KEYCODE_ENTER'",
		"66 ; reboot",
		"KEYCODE_ENTER\n",
	}
	for _, key := range cases {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").Key(context.Background(), key); err == nil {
			t.Errorf("Key(%q) accepted, want error", key)
		}
		expectNoCalls(t, r)
	}
}
