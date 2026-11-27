package emuconsole

import (
	"fmt"
	"regexp"
	"strings"
)

// Every wrapper validates its arguments fully before it sends anything, and
// builds the command line with fmt.Sprintf from validated values only. No
// wrapper accepts a raw command string.

var (
	numberRe   = regexp.MustCompile(`^\+?[0-9]{3,20}$`)
	snapshotRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

	// snapshotRowIDRe matches the first field of a snapshot row: "--" or a number.
	snapshotRowIDRe = regexp.MustCompile(`^(--|[0-9]+)$`)
)

func oneOf(v string, allowed ...string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

// Battery sets the battery level (0..100), the AC state and the charge
// status. It sends three commands, and it sends none if any argument is bad.
func (c *Conn) Battery(level int, ac bool, status string) error {
	if level < 0 || level > 100 {
		return fmt.Errorf("emuconsole: battery level %d is outside 0..100", level)
	}
	if !oneOf(status, "charging", "discharging", "not-charging", "full", "unknown") {
		return fmt.Errorf("emuconsole: battery status %q is not allowed", status)
	}
	acState := "off"
	if ac {
		acState = "on"
	}
	cmds := []string{
		fmt.Sprintf("power capacity %d", level),
		fmt.Sprintf("power ac %s", acState),
		fmt.Sprintf("power status %s", status),
	}
	for _, cmd := range cmds {
		if _, err := c.Do(cmd); err != nil {
			return err
		}
	}
	return nil
}

// GeoFix sends a GPS fix. Longitude is -180..180 and latitude is -90..90.
// NaN is rejected too.
func (c *Conn) GeoFix(lon, lat float64) error {
	if !(lon >= -180 && lon <= 180) {
		return fmt.Errorf("emuconsole: longitude %v is outside -180..180", lon)
	}
	if !(lat >= -90 && lat <= 90) {
		return fmt.Errorf("emuconsole: latitude %v is outside -90..90", lat)
	}
	_, err := c.Do(fmt.Sprintf("geo fix %.6f %.6f", lon, lat))
	return err
}

// NetworkSpeed sets the emulated network speed from a fixed list.
func (c *Conn) NetworkSpeed(s string) error {
	if !oneOf(s, "gsm", "hscsd", "gprs", "edge", "umts", "hsdpa", "lte", "evdo", "full") {
		return fmt.Errorf("emuconsole: network speed %q is not allowed", s)
	}
	_, err := c.Do(fmt.Sprintf("network speed %s", s))
	return err
}

// NetworkDelay sets the emulated network delay from a fixed list.
func (c *Conn) NetworkDelay(s string) error {
	if !oneOf(s, "gprs", "edge", "umts", "none") {
		return fmt.Errorf("emuconsole: network delay %q is not allowed", s)
	}
	_, err := c.Do(fmt.Sprintf("network delay %s", s))
	return err
}

// Call simulates an incoming call from number.
func (c *Conn) Call(number string) error {
	if !numberRe.MatchString(number) {
		return fmt.Errorf("emuconsole: phone number %q is not valid", number)
	}
	_, err := c.Do(fmt.Sprintf("gsm call %s", number))
	return err
}

// HangUp ends or cancels the call from number.
func (c *Conn) HangUp(number string) error {
	if !numberRe.MatchString(number) {
		return fmt.Errorf("emuconsole: phone number %q is not valid", number)
	}
	_, err := c.Do(fmt.Sprintf("gsm cancel %s", number))
	return err
}

// SMS simulates an incoming SMS from number. The text is 1..140 printable
// ASCII bytes (0x20..0x7e).
func (c *Conn) SMS(number, text string) error {
	if !numberRe.MatchString(number) {
		return fmt.Errorf("emuconsole: phone number %q is not valid", number)
	}
	if len(text) < 1 || len(text) > 140 {
		return fmt.Errorf("emuconsole: SMS text must be 1..140 bytes, got %d", len(text))
	}
	for i := 0; i < len(text); i++ {
		if b := text[i]; b < 0x20 || b > 0x7e {
			return fmt.Errorf("emuconsole: SMS text has a non-printable byte 0x%02x at %d", b, i)
		}
	}
	_, err := c.Do(fmt.Sprintf("sms send %s %s", number, text))
	return err
}

// SnapshotSave saves the emulator state as a named snapshot.
func (c *Conn) SnapshotSave(name string) error {
	return c.snapshot("save", name)
}

// SnapshotLoad loads a named snapshot.
func (c *Conn) SnapshotLoad(name string) error {
	return c.snapshot("load", name)
}

// SnapshotDelete deletes a named snapshot.
func (c *Conn) SnapshotDelete(name string) error {
	return c.snapshot("delete", name)
}

func (c *Conn) snapshot(verb, name string) error {
	if !snapshotRe.MatchString(name) {
		return fmt.Errorf("emuconsole: snapshot name %q is not valid", name)
	}
	_, err := c.Do(fmt.Sprintf("avd snapshot %s %s", verb, name))
	if err != nil && verb == "load" && strings.Contains(err.Error(), "snapshot callback") {
		return fmt.Errorf("could not load snapshot %s: it was most likely saved under a different graphics setting than this run uses, or by an older version; start the device the same way it was when you saved, or save a new snapshot (%w)", name, err)
	}
	return err
}

// SnapshotList returns the snapshot names from `avd snapshot list`, as
// captured from emulator 36.5.11. The reply has an optional "List of ..."
// title, an "ID TAG VM SIZE DATE VM CLOCK" header, and one row per snapshot.
// The tag is the second field of each row. It is returned only when the row
// starts with "--" or a number, and the tag matches snapshotRe. Anything else
// is ignored. The result is never nil.
func (c *Conn) SnapshotList() ([]string, error) {
	out, err := c.Do("avd snapshot list")
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, line := range strings.Split(out, "\n") {
		if name, ok := parseSnapshotRow(line); ok {
			names = append(names, name)
		}
	}
	return names, nil
}

// parseSnapshotRow returns the tag of one snapshot row. It returns false for
// the title, the header and any line that does not fit the row shape.
func parseSnapshotRow(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "List of") {
		return "", false
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 2 || fields[0] == "ID" {
		return "", false
	}
	if !snapshotRowIDRe.MatchString(fields[0]) {
		return "", false
	}
	if !snapshotRe.MatchString(fields[1]) {
		return "", false
	}
	return fields[1], true
}

// Rotate rotates the emulated screen.
func (c *Conn) Rotate() error {
	_, err := c.Do("rotate")
	return err
}
