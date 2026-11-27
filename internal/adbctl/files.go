package adbctl

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxPushBytes = 1 << 30

// devicePrefixes are the only places on the device that file operations may
// touch. Each ends in "/", so a bare "/sdcard" is not accepted.
var devicePrefixes = []string{"/sdcard/", "/storage/emulated/0/", "/data/local/tmp/"}

// checkDevicePath validates a device path and returns it cleaned. It must be
// absolute, must not contain a ".." segment, must sit under one of
// devicePrefixes and must not contain control characters.
func checkDevicePath(p string) (string, error) {
	if err := checkText("device path", p); err != nil {
		return "", err
	}
	if !path.IsAbs(p) {
		return "", fmt.Errorf("adbctl: device path %q is not absolute", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("adbctl: device path %q contains ..", p)
		}
	}
	clean := path.Clean(p)
	for _, prefix := range devicePrefixes {
		if strings.HasPrefix(clean, prefix) && len(clean) > len(prefix) {
			return clean, nil
		}
	}
	return "", fmt.Errorf("adbctl: device path %q is outside the allowed folders", p)
}

// checkHostFile requires an absolute path to a regular file of at most
// maxBytes.
func checkHostFile(hostPath string, maxBytes int64) error {
	if err := checkText("host path", hostPath); err != nil {
		return err
	}
	if !filepath.IsAbs(hostPath) {
		return fmt.Errorf("adbctl: host path %q is not absolute", hostPath)
	}
	fi, err := os.Stat(hostPath)
	if err != nil {
		return fmt.Errorf("adbctl: host file: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("adbctl: %s is not a regular file", hostPath)
	}
	if fi.Size() > maxBytes {
		return fmt.Errorf("adbctl: %s is %d bytes, limit is %d", hostPath, fi.Size(), maxBytes)
	}
	return nil
}

// Push copies a host file to the device.
func (c *Client) Push(ctx context.Context, hostPath, devicePath string) error {
	dp, err := checkDevicePath(devicePath)
	if err != nil {
		return err
	}
	if err := checkHostFile(hostPath, maxPushBytes); err != nil {
		return err
	}
	if _, err := c.R.Run(ctx, c.Serial, "push", hostPath, dp); err != nil {
		return fmt.Errorf("adbctl: push %s: %w", dp, err)
	}
	return nil
}

// Pull copies a device file to the host. The host directory must exist and
// the host file must not exist yet, so a pull never overwrites anything.
func (c *Client) Pull(ctx context.Context, devicePath, hostPath string) error {
	dp, err := checkDevicePath(devicePath)
	if err != nil {
		return err
	}
	if err := checkText("host path", hostPath); err != nil {
		return err
	}
	if !filepath.IsAbs(hostPath) {
		return fmt.Errorf("adbctl: host path %q is not absolute", hostPath)
	}
	dir, err := os.Stat(filepath.Dir(hostPath))
	if err != nil {
		return fmt.Errorf("adbctl: pull: host folder: %w", err)
	}
	if !dir.IsDir() {
		return fmt.Errorf("adbctl: pull: %s is not a folder", filepath.Dir(hostPath))
	}
	if _, err := os.Lstat(hostPath); err == nil {
		return fmt.Errorf("adbctl: pull: %s already exists", hostPath)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("adbctl: pull: host file: %w", err)
	}
	if _, err := c.R.Run(ctx, c.Serial, "pull", dp, hostPath); err != nil {
		return fmt.Errorf("adbctl: pull %s: %w", dp, err)
	}
	return nil
}

// DeleteFile removes one file on the device with rm -f. A path ending in "/"
// is refused, so a folder is never named.
func (c *Client) DeleteFile(ctx context.Context, devicePath string) error {
	if strings.HasSuffix(devicePath, "/") {
		return fmt.Errorf("adbctl: refusing to delete %q: it ends in /", devicePath)
	}
	dp, err := checkDevicePath(devicePath)
	if err != nil {
		return err
	}
	if _, err := c.R.Run(ctx, c.Serial, "shell", "rm", "-f", shellQuote(dp)); err != nil {
		return fmt.Errorf("adbctl: delete %s: %w", dp, err)
	}
	return nil
}
