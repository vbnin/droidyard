package adbctl

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

const maxSettingValueBytes = 500

// settingNamespaces are the three tables that "settings" reads and writes.
var settingNamespaces = map[string]bool{"global": true, "secure": true, "system": true}

// settingKeyPattern accepts a settings key such as http_proxy or adb_enabled.
var settingKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_.]{1,80}$`)

// timeZonePattern accepts an IANA-style zone such as UTC, Europe/Paris or
// America/Argentina/Buenos_Aires.
var timeZonePattern = regexp.MustCompile(`^[A-Za-z]+(/[A-Za-z0-9_+-]+){0,2}$`)

// hostnamePattern accepts the host part of a proxy: letters, digits, dots and
// hyphens. IPv4 addresses match it too and get a separate check.
var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)

// proxyPortPattern accepts a port written in digits only. strconv.Atoi would
// also accept a sign, so the digits are checked first.
var proxyPortPattern = regexp.MustCompile(`^[0-9]{1,5}$`)

// deviceNamePattern accepts ASCII letters, digits, space, '.', '_' and '-'.
var deviceNamePattern = regexp.MustCompile(`^[A-Za-z0-9 ._-]{1,60}$`)

// checkSetting rejects a namespace other than global, secure or system, and a
// key that does not match settingKeyPattern. Both are checked before adb runs.
func checkSetting(namespace, key string) error {
	if !settingNamespaces[namespace] {
		return fmt.Errorf("adbctl: settings namespace %q is not global, secure or system", namespace)
	}
	if !settingKeyPattern.MatchString(key) {
		return fmt.Errorf("adbctl: invalid settings key %q", key)
	}
	return nil
}

// runShell runs "adb shell" with the given arguments. The arguments must
// already be safe for the device shell: fixed words or shellQuote output.
func (c *Client) runShell(ctx context.Context, what string, args ...string) error {
	if _, err := c.R.Run(ctx, c.Serial, append([]string{"shell"}, args...)...); err != nil {
		return fmt.Errorf("adbctl: %s: %w", what, err)
	}
	return nil
}

// enableWord returns the word that svc and cmd expect for on or off.
func enableWord(on bool) string {
	if on {
		return "enable"
	}
	return "disable"
}

// PutSetting writes a value with settings put. The namespace must be global,
// secure or system. The key must match settingKeyPattern. The value must be
// 1 to 500 bytes with no control characters, and it is shell-quoted before it
// is sent.
func (c *Client) PutSetting(ctx context.Context, namespace, key, value string) error {
	if err := checkSetting(namespace, key); err != nil {
		return err
	}
	if len(value) < 1 || len(value) > maxSettingValueBytes {
		return fmt.Errorf("adbctl: setting value is %d bytes, want 1..%d", len(value), maxSettingValueBytes)
	}
	if err := checkText("setting value", value); err != nil {
		return err
	}
	return c.runShell(ctx, fmt.Sprintf("put %s %s", namespace, key),
		"settings", "put", namespace, key, shellQuote(value))
}

// GetSetting reads a setting with settings get and returns the trimmed value.
// The device prints "null" for an unset key, and that comes back as "".
func (c *Client) GetSetting(ctx context.Context, namespace, key string) (string, error) {
	if err := checkSetting(namespace, key); err != nil {
		return "", err
	}
	out, err := c.R.Run(ctx, c.Serial, "shell", "settings", "get", namespace, key)
	if err != nil {
		return "", fmt.Errorf("adbctl: get %s %s: %w", namespace, key, err)
	}
	value := strings.TrimSpace(out)
	if value == "null" {
		return "", nil
	}
	return value, nil
}

// DeleteSetting removes a setting with settings delete. The same namespace and
// key rules as PutSetting apply.
func (c *Client) DeleteSetting(ctx context.Context, namespace, key string) error {
	if err := checkSetting(namespace, key); err != nil {
		return err
	}
	return c.runShell(ctx, fmt.Sprintf("delete %s %s", namespace, key),
		"settings", "delete", namespace, key)
}

// SetWiFi turns Wi-Fi on or off with svc wifi.
func (c *Client) SetWiFi(ctx context.Context, on bool) error {
	return c.runShell(ctx, "wifi", "svc", "wifi", enableWord(on))
}

// SetMobileData turns mobile data on or off with svc data.
func (c *Client) SetMobileData(ctx context.Context, on bool) error {
	return c.runShell(ctx, "mobile data", "svc", "data", enableWord(on))
}

// SetAirplane turns airplane mode on or off with cmd connectivity
// airplane-mode. It needs a recent Android release. Unconfirmed on the
// emulator.
func (c *Client) SetAirplane(ctx context.Context, on bool) error {
	return c.runShell(ctx, "airplane mode", "cmd", "connectivity", "airplane-mode", enableWord(on))
}

// checkProxyHost accepts a host name, or an IPv4 address when the host is only
// digits and dots. A digits-and-dots host must parse as IPv4, so "1.2.3" is
// rejected.
func checkProxyHost(host string) error {
	if !hostnamePattern.MatchString(host) {
		return fmt.Errorf("adbctl: proxy host %q is not a host name or IPv4 address", host)
	}
	if strings.Trim(host, "0123456789.") == "" {
		if ip := net.ParseIP(host); ip == nil || ip.To4() == nil {
			return fmt.Errorf("adbctl: proxy host %q is not a valid IPv4 address", host)
		}
	}
	return nil
}

// SetProxy sets the global HTTP proxy to hostPort, which must be host:port. The
// host is checked by checkProxyHost. The port must be 1 to 65535 in digits
// only. The stored value uses the normalised port, so "08080" becomes "8080".
func (c *Client) SetProxy(ctx context.Context, hostPort string) error {
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		return fmt.Errorf("adbctl: proxy %q must be host:port", hostPort)
	}
	if err := checkProxyHost(host); err != nil {
		return err
	}
	if !proxyPortPattern.MatchString(port) {
		return fmt.Errorf("adbctl: proxy port %q must be digits only", port)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("adbctl: proxy port %q is outside 1..65535", port)
	}
	return c.PutSetting(ctx, "global", "http_proxy", host+":"+strconv.Itoa(n))
}

// ClearProxy turns the global HTTP proxy off. Android treats ":0" as no proxy.
func (c *Client) ClearProxy(ctx context.Context) error {
	return c.PutSetting(ctx, "global", "http_proxy", ":0")
}

// SetTimeZone writes the global time_zone setting. The zone must look like
// Europe/Paris or UTC. The key name and the runtime effect are unconfirmed:
// Android may not read this setting. The emulator -timezone start flag is the
// sure way to set the zone.
func (c *Client) SetTimeZone(ctx context.Context, tz string) error {
	if !timeZonePattern.MatchString(tz) {
		return fmt.Errorf("adbctl: time zone %q is not a zone name such as Europe/Paris", tz)
	}
	return c.PutSetting(ctx, "global", "time_zone", tz)
}

// SetDeviceName sets the global device_name setting. The name is 1 to 60
// characters of ASCII letters, digits, space, '.', '_' and '-'.
func (c *Client) SetDeviceName(ctx context.Context, name string) error {
	if !deviceNamePattern.MatchString(name) {
		return fmt.Errorf("adbctl: device name %q must be 1 to 60 ASCII letters, digits, spaces, '.', '_' or '-'", name)
	}
	return c.PutSetting(ctx, "global", "device_name", name)
}
