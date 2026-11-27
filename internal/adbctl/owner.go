package adbctl

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Owner is one entry of `dpm list-owners`. Kind is "device-owner",
// "profile-owner" or "managed-profile-owner", or "unknown" when the line has no
// recognised flag word. ParentUser is the parentUserId of a
// managed-profile-owner, and -1 for every other kind.
type Owner struct {
	User       int
	Component  string
	Kind       string
	ParentUser int
}

// Owner kinds, as they appear in Owner.Kind.
const (
	kindDeviceOwner         = "device-owner"
	kindProfileOwner        = "profile-owner"
	kindManagedProfileOwner = "managed-profile-owner"
	kindUnknown             = "unknown"
)

// ownerFlagKinds maps the flag words that dpm prints after admin=<component>
// to an Owner kind. Other words (for example "Affiliated") are ignored.
var ownerFlagKinds = map[string]string{
	"DeviceOwner":         kindDeviceOwner,
	"ProfileOwner":        kindProfileOwner,
	"ManagedProfileOwner": kindManagedProfileOwner,
}

// ownerLine matches "User <n>: admin=<component>[,flag...]". The header
// ("2 owners:") and "no owners" do not match, so they are skipped.
var ownerLine = regexp.MustCompile(`^User\s+(\d+):\s*admin=([^,\s]+)(,.*)?$`)

// parentUserPattern reads parentUserId=<n> from a flag such as
// "ManagedProfileOwner(parentUserId=0)".
var parentUserPattern = regexp.MustCompile(`parentUserId=(\d+)`)

// ParseOwners reads `dpm list-owners` output. It returns one Owner per
// "User <n>: admin=..." line. The header, "no owners", blank lines and any
// other line are skipped. It returns an empty slice, not nil, when nothing
// matches. The first recognised flag word sets Kind; unknown flag words are
// ignored.
func ParseOwners(raw string) []Owner {
	owners := []Owner{}
	for _, line := range nonEmptyLines(raw) {
		m := ownerLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		user, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		o := Owner{User: user, Component: m[2], Kind: kindUnknown, ParentUser: -1}
		found := false
		for _, flag := range strings.Split(m[3], ",") {
			flag = strings.TrimSpace(flag)
			name, args := flag, ""
			if i := strings.IndexByte(flag, '('); i >= 0 {
				name, args = flag[:i], flag[i:]
			}
			kind, ok := ownerFlagKinds[name]
			if !ok || found {
				continue
			}
			found = true
			o.Kind = kind
			if kind == kindManagedProfileOwner {
				if pm := parentUserPattern.FindStringSubmatch(args); pm != nil {
					if p, err := strconv.Atoi(pm[1]); err == nil {
						o.ParentUser = p
					}
				}
			}
		}
		owners = append(owners, o)
	}
	return owners
}

// OwnerSummary returns one plain sentence about the owners. A device owner
// gives "Managed by <package> (device owner)". A profile owner gives "Work
// profile managed by <package> (user <n>)". Any other owner gives "Managed by
// <package> (user <n>)". No owners gives "Not managed". <package> is the part
// of the component before the "/".
func OwnerSummary(owners []Owner) string {
	if len(owners) == 0 {
		return "Not managed"
	}
	for _, o := range owners {
		if o.Kind == kindDeviceOwner {
			return "Managed by " + ownerPackage(o.Component) + " (device owner)"
		}
	}
	for _, o := range owners {
		if o.Kind == kindProfileOwner || o.Kind == kindManagedProfileOwner {
			return fmt.Sprintf("Work profile managed by %s (user %d)", ownerPackage(o.Component), o.User)
		}
	}
	o := owners[0]
	return fmt.Sprintf("Managed by %s (user %d)", ownerPackage(o.Component), o.User)
}

// ownerPackage returns the part of a component before the "/".
func ownerPackage(component string) string {
	if i := strings.IndexByte(component, '/'); i >= 0 {
		return component[:i]
	}
	return component
}
