package adbctl

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	maxScreenshotBytes = 20 << 20
	maxTextBytes       = 500
	maxCoordinate      = 10000
	maxSwipeMillis     = 10000
)

// pngSignature is the 8-byte header every PNG file starts with.
const pngSignature = "\x89PNG\r\n\x1a\n"

// keyPattern accepts a KEYCODE_ name such as KEYCODE_ENTER.
var keyPattern = regexp.MustCompile(`^KEYCODE_[A-Z0-9_]+$`)

// keyNumberPattern accepts a numeric keycode of one to three digits.
var keyNumberPattern = regexp.MustCompile(`^[0-9]{1,3}$`)

// powerKeys maps each power action to its keyevent. "reboot" is handled
// separately. There is no "lock" action: Android has no shell command that
// locks the screen, so lock = screen-off on a device with a screen lock.
var powerKeys = map[string]string{
	"screen-off": "KEYCODE_SLEEP",
	"wake":       "KEYCODE_WAKEUP",
	"home":       "KEYCODE_HOME",
	"back":       "KEYCODE_BACK",
	"recents":    "KEYCODE_APP_SWITCH",
}

// prefixText returns the first 80 bytes of b as a quoted Go string, so that
// binary data shows up as \x escapes in an error message, not as raw bytes.
func prefixText(b []byte) string {
	if len(b) > 80 {
		b = b[:80]
	}
	return strconv.Quote(string(b))
}

// Screenshot captures the screen as PNG bytes (screencap -p). The output must
// start with the PNG signature and be at most maxScreenshotBytes long.
func (c *Client) Screenshot(ctx context.Context) ([]byte, error) {
	out, err := c.R.Run(ctx, c.Serial, "exec-out", "screencap", "-p")
	if err != nil {
		return nil, fmt.Errorf("adbctl: screencap: %w", err)
	}
	if len(out) > maxScreenshotBytes {
		return nil, fmt.Errorf("adbctl: screencap output is %d bytes, limit is %d (first 80 bytes: %s)",
			len(out), maxScreenshotBytes, prefixText([]byte(out)))
	}
	if !strings.HasPrefix(out, pngSignature) {
		return nil, fmt.Errorf("adbctl: screencap output is not a PNG (first 80 bytes: %s)",
			prefixText([]byte(out)))
	}
	return []byte(out), nil
}

// Power sends one power or navigation action. Allowed actions: screen-off,
// wake, home, back, recents, reboot. Any other action is rejected before adb
// runs.
func (c *Client) Power(ctx context.Context, action string) error {
	if action == "reboot" {
		if _, err := c.R.Run(ctx, c.Serial, "reboot"); err != nil {
			return fmt.Errorf("adbctl: reboot: %w", err)
		}
		return nil
	}
	key, ok := powerKeys[action]
	if !ok {
		return fmt.Errorf("adbctl: unknown power action %q", action)
	}
	if _, err := c.R.Run(ctx, c.Serial, "shell", "input", "keyevent", key); err != nil {
		return fmt.Errorf("adbctl: power %s: %w", action, err)
	}
	return nil
}

// SendText types text into the focused field with input text. Spaces are
// sent as %s, which input text turns back into spaces. The text is shell-quoted
// after that, so quotes, ';' and '$(...)' reach the field as plain characters.
//
// Android's input text may drop some symbols and may not handle non-ASCII
// text. The result is unconfirmed on this emulator. A literal "%s" typed by
// the user also becomes a space (unconfirmed).
func (c *Client) SendText(ctx context.Context, text string) error {
	if text == "" {
		return fmt.Errorf("adbctl: text is empty")
	}
	if len(text) > maxTextBytes {
		return fmt.Errorf("adbctl: text is %d bytes, limit is %d", len(text), maxTextBytes)
	}
	if err := checkText("text", text); err != nil {
		return err
	}
	converted := strings.ReplaceAll(text, " ", "%s")
	if _, err := c.R.Run(ctx, c.Serial, "shell", "input", "text", shellQuote(converted)); err != nil {
		return fmt.Errorf("adbctl: send text: %w", err)
	}
	return nil
}

// checkCoordinate accepts a screen coordinate from 0 to maxCoordinate.
func checkCoordinate(name string, v int) error {
	if v < 0 || v > maxCoordinate {
		return fmt.Errorf("adbctl: %s %d is outside 0..%d", name, v, maxCoordinate)
	}
	return nil
}

// Tap taps the screen at (x, y) with input tap.
func (c *Client) Tap(ctx context.Context, x, y int) error {
	if err := checkCoordinate("x", x); err != nil {
		return err
	}
	if err := checkCoordinate("y", y); err != nil {
		return err
	}
	if _, err := c.R.Run(ctx, c.Serial, "shell", "input", "tap",
		strconv.Itoa(x), strconv.Itoa(y)); err != nil {
		return fmt.Errorf("adbctl: tap: %w", err)
	}
	return nil
}

// Swipe drags from (x1, y1) to (x2, y2) over durationMs milliseconds with
// input swipe.
func (c *Client) Swipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	for _, p := range []struct {
		name string
		v    int
	}{{"x1", x1}, {"y1", y1}, {"x2", x2}, {"y2", y2}} {
		if err := checkCoordinate(p.name, p.v); err != nil {
			return err
		}
	}
	if durationMs < 0 || durationMs > maxSwipeMillis {
		return fmt.Errorf("adbctl: swipe duration %d is outside 0..%d ms", durationMs, maxSwipeMillis)
	}
	if _, err := c.R.Run(ctx, c.Serial, "shell", "input", "swipe",
		strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2),
		strconv.Itoa(durationMs)); err != nil {
		return fmt.Errorf("adbctl: swipe: %w", err)
	}
	return nil
}

// Key sends one key event with input keyevent. key is a KEYCODE_ name or a
// numeric keycode of one to three digits. Anything else is rejected before adb
// runs, so the value needs no quoting.
func (c *Client) Key(ctx context.Context, key string) error {
	if !keyPattern.MatchString(key) && !keyNumberPattern.MatchString(key) {
		return fmt.Errorf("adbctl: invalid key %q", key)
	}
	if _, err := c.R.Run(ctx, c.Serial, "shell", "input", "keyevent", key); err != nil {
		return fmt.Errorf("adbctl: key %s: %w", key, err)
	}
	return nil
}
