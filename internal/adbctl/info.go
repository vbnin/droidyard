package adbctl

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// Info describes the device. Owners holds the raw lines of `dpm list-owners`
// (kept for compatibility). OwnerList is the same output parsed by ParseOwners,
// and OwnerSummary is its one-sentence description. OwnerSummary stays empty
// when the dpm call failed, because the state is then unknown.
type Info struct {
	Model         string
	Release       string
	SDK           string
	ABI           string
	Manufacturer  string
	BootCompleted bool
	GMS           bool
	Owners        []string
	OwnerList     []Owner
	OwnerSummary  string
}

// propLine matches one line of `getprop` output: [name]: [value].
var propLine = regexp.MustCompile(`^\[([^\]]+)\]: \[(.*)\]$`)

// Info reads the device properties and the Google Play services and device
// owner state. An error from getprop is returned. An error from the package
// listing or from `dpm list-owners` is not: GMS stays false and Owners stays
// empty.
func (c *Client) Info(ctx context.Context) (Info, error) {
	var info Info
	out, err := c.R.Run(ctx, c.Serial, "shell", "getprop")
	if err != nil {
		return info, fmt.Errorf("adbctl: getprop: %w", err)
	}
	props := parseProps(out)
	info.Model = props["ro.product.model"]
	info.Release = props["ro.build.version.release"]
	info.SDK = props["ro.build.version.sdk"]
	info.ABI = props["ro.product.cpu.abi"]
	info.Manufacturer = props["ro.product.manufacturer"]
	info.BootCompleted = props["sys.boot_completed"] == "1"

	pkgs, err := c.R.Run(ctx, c.Serial, "shell", "pm", "list", "packages", "com.google.android.gms")
	if err == nil {
		info.GMS = strings.Contains(pkgs, "com.google.android.gms")
	}

	info.OwnerList = []Owner{}
	owners, err := c.R.Run(ctx, c.Serial, "shell", "dpm", "list-owners")
	if err == nil {
		info.Owners = ownerLines(owners)
		info.OwnerList = ParseOwners(owners)
		switch {
		case len(info.OwnerList) > 0:
			info.OwnerSummary = OwnerSummary(info.OwnerList)
		case len(info.Owners) == 0:
			info.OwnerSummary = OwnerSummary(nil)
		default:
			// Output that is not "no owners" but has no parseable line: say
			// so rather than claim the device is unmanaged.
			info.OwnerSummary = "Owner state unknown"
		}
	}
	return info, nil
}

// noOwners is the line `dpm list-owners` prints when the device has no owner.
const noOwners = "no owners"

// ownerLines returns the non-empty lines of `dpm list-owners` output, minus the
// "no owners" line (compared case-insensitively). Other lines stay raw. It
// returns an empty slice, not nil, when none are left, so JSON shows [].
func ownerLines(out string) []string {
	lines := []string{}
	for _, line := range nonEmptyLines(out) {
		if strings.EqualFold(line, noOwners) {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// parseProps reads getprop output into a map from property name to value.
// Lines that do not match the [name]: [value] shape are skipped.
func parseProps(out string) map[string]string {
	props := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		m := propLine.FindStringSubmatch(strings.TrimSpace(line))
		if m != nil {
			props[m[1]] = m[2]
		}
	}
	return props
}

// nonEmptyLines returns each trimmed, non-empty line of out. It returns nil
// when there are none.
func nonEmptyLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			lines = append(lines, t)
		}
	}
	return lines
}
