package adbctl

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	maxAPKBytes  = 500 << 20
	maxURLLength = 2048
)

// packageName is the shape of an Android package name, such as com.example.app.
var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

// urlSchemes are the schemes OpenURL will hand to the device.
var urlSchemes = map[string]bool{
	"http": true, "https": true, "mailto": true, "tel": true, "geo": true, "market": true,
}

// shellQuote wraps s in single quotes for the device shell. adb joins its
// arguments with spaces and the device shell parses them again, so every
// host-supplied string that goes after "shell" must pass through here. Each
// single quote inside s closes the quoting, adds an escaped quote and reopens
// it. Callers run checkText first.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// checkText rejects control characters (below 0x20, and 0x7f) in a host-supplied
// string such as a path, a URL or a name.
func checkText(what, s string) error {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == 0x7f {
			return fmt.Errorf("adbctl: %s contains a control character", what)
		}
	}
	return nil
}

// checkPackage accepts only a well-formed package name, so it can never be
// mistaken for an option or carry shell syntax.
func checkPackage(pkg string) error {
	if !packageName.MatchString(pkg) {
		return fmt.Errorf("adbctl: invalid package name %q", pkg)
	}
	return nil
}

// InstallAPK installs an APK from the host with -r (replace) and -g (grant all
// runtime permissions). It returns adb's output. Success needs "Success" in
// that output.
func (c *Client) InstallAPK(ctx context.Context, hostPath string) (string, error) {
	if err := checkText("APK path", hostPath); err != nil {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(filepath.Base(hostPath)), ".apk") {
		return "", fmt.Errorf("adbctl: %q is not an .apk file", hostPath)
	}
	if err := checkHostFile(hostPath, maxAPKBytes); err != nil {
		return "", err
	}
	out, err := c.R.Run(ctx, c.Serial, "install", "-r", "-g", hostPath)
	if err != nil {
		return out, fmt.Errorf("adbctl: install %s: %w", filepath.Base(hostPath), err)
	}
	if !strings.Contains(out, "Success") {
		return out, fmt.Errorf("adbctl: install %s failed: %s", filepath.Base(hostPath), strings.TrimSpace(out))
	}
	return out, nil
}

// Uninstall removes a package. Success needs "Success" in adb's output.
func (c *Client) Uninstall(ctx context.Context, pkg string) error {
	if err := checkPackage(pkg); err != nil {
		return err
	}
	out, err := c.R.Run(ctx, c.Serial, "uninstall", pkg)
	if err != nil {
		return fmt.Errorf("adbctl: uninstall %s: %w", pkg, err)
	}
	if !strings.Contains(out, "Success") {
		return fmt.Errorf("adbctl: uninstall %s failed: %s", pkg, strings.TrimSpace(out))
	}
	return nil
}

// ListPackages returns the installed package names, sorted, without
// duplicates. With thirdPartyOnly it lists only non-system packages (pm -3).
func (c *Client) ListPackages(ctx context.Context, thirdPartyOnly bool) ([]string, error) {
	args := []string{"shell", "pm", "list", "packages"}
	if thirdPartyOnly {
		args = append(args, "-3")
	}
	out, err := c.R.Run(ctx, c.Serial, args...)
	if err != nil {
		return nil, fmt.Errorf("adbctl: pm list packages: %w", err)
	}
	seen := make(map[string]bool)
	var pkgs []string
	for _, line := range strings.Split(out, "\n") {
		name, ok := strings.CutPrefix(strings.TrimSpace(line), "package:")
		if !ok || name == "" || seen[name] {
			continue
		}
		seen[name] = true
		pkgs = append(pkgs, name)
	}
	sort.Strings(pkgs)
	return pkgs, nil
}

// StartApp opens the package's launcher activity with monkey.
func (c *Client) StartApp(ctx context.Context, pkg string) error {
	if err := checkPackage(pkg); err != nil {
		return err
	}
	out, err := c.R.Run(ctx, c.Serial, "shell", "monkey", "-p", shellQuote(pkg),
		"-c", "android.intent.category.LAUNCHER", "1")
	if err != nil {
		return fmt.Errorf("adbctl: start %s: %w", pkg, err)
	}
	if strings.Contains(out, "No activities found") || strings.Contains(out, "monkey aborted") {
		return fmt.Errorf("adbctl: start %s: %s", pkg, strings.TrimSpace(out))
	}
	return nil
}

// ForceStop stops every process of the package.
func (c *Client) ForceStop(ctx context.Context, pkg string) error {
	if err := checkPackage(pkg); err != nil {
		return err
	}
	if _, err := c.R.Run(ctx, c.Serial, "shell", "am", "force-stop", shellQuote(pkg)); err != nil {
		return fmt.Errorf("adbctl: force-stop %s: %w", pkg, err)
	}
	return nil
}

// OpenURL sends a VIEW intent for rawURL. Only the schemes in urlSchemes are
// allowed, and the URL is capped at maxURLLength bytes.
//
// An Android Enterprise enrollment link (isEnrollURL) goes to Google Play
// services first, because a plain VIEW intent opens a Chrome page whose link
// does nothing on Play images. If that intent cannot start, the plain intent
// is tried once more.
func (c *Client) OpenURL(ctx context.Context, rawURL string) error {
	if len(rawURL) > maxURLLength {
		return fmt.Errorf("adbctl: URL is %d bytes, limit is %d", len(rawURL), maxURLLength)
	}
	if err := checkText("URL", rawURL); err != nil {
		return err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("adbctl: invalid URL: %w", err)
	}
	if !urlSchemes[u.Scheme] {
		return fmt.Errorf("adbctl: URL scheme %q is not allowed", u.Scheme)
	}
	plain := []string{"shell", "am", "start",
		"-a", "android.intent.action.VIEW", "-d", shellQuote(rawURL)}
	if !isEnrollURL(u) {
		out, err := c.R.Run(ctx, c.Serial, plain...)
		if err != nil {
			return fmt.Errorf("adbctl: open URL: %w", err)
		}
		if strings.Contains(out, "Error") {
			return fmt.Errorf("adbctl: open URL: %s", strings.TrimSpace(out))
		}
		return nil
	}

	withPkg := []string{"shell", "am", "start",
		"-a", "android.intent.action.VIEW", "-c", "android.intent.category.BROWSABLE",
		"-p", gmsPackage, "-d", shellQuote(rawURL)}
	out, err := c.R.Run(ctx, c.Serial, withPkg...)
	if err != nil {
		return fmt.Errorf("adbctl: open URL: %w", err)
	}
	if !strings.Contains(out, "Error") && !strings.Contains(out, "unable to resolve") {
		return nil
	}
	first := strings.TrimSpace(out)
	out, err = c.R.Run(ctx, c.Serial, plain...)
	if err != nil {
		return fmt.Errorf("adbctl: open URL: with %s: %s; plain intent: %w", gmsPackage, first, err)
	}
	if strings.Contains(out, "Error") {
		return fmt.Errorf("adbctl: open URL: with %s: %s; plain intent: %s",
			gmsPackage, first, strings.TrimSpace(out))
	}
	return nil
}

// gmsPackage is Google Play services, which handles enrollment links on Play images.
const gmsPackage = "com.google.android.gms"

// isEnrollURL reports whether u is an Android Enterprise enrollment link:
// https://enterprise.google.com/android/enroll?et=<token>.
func isEnrollURL(u *url.URL) bool {
	return u.Scheme == "https" && strings.EqualFold(u.Host, "enterprise.google.com") &&
		strings.HasPrefix(u.Path, "/android/enroll")
}
