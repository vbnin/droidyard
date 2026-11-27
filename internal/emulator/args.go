package emulator

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// MaxExtraArgs is the most tokens StartOptions.ExtraArgs may hold. A flag and
// its value count as two tokens.
const MaxExtraArgs = 24

// maxArgBytes is the longest single token allowed in ExtraArgs.
const maxArgBytes = 200

// maxPropArgs is the most -prop flags one start may pass.
const maxPropArgs = 8

// argRule checks the value of one value flag. It returns the reason the value
// is wrong, phrased to follow the flag name and the value.
type argRule func(value string) error

var (
	reHTTPProxy  = regexp.MustCompile(`^https?://[A-Za-z0-9._-]+(:[0-9]{1,5})?$`)
	reTimezone   = regexp.MustCompile(`^[A-Za-z]+(/[A-Za-z0-9_+-]+){0,2}$`)
	reLocale     = regexp.MustCompile(`^[a-z]{2,3}([-_][A-Za-z]{2,4})?$`)
	reLanguage   = regexp.MustCompile(`^[a-z]{2,3}$`)
	reCountry    = regexp.MustCompile(`^[A-Z]{2}$`)
	reWebcam     = regexp.MustCompile(`^webcam[0-9]$`)
	reProp       = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,60}=[A-Za-z0-9_.,:/ -]{0,80}$`)
	reCores      = regexp.MustCompile(`^[0-9]{1,2}$`)
	rePhone      = regexp.MustCompile(`^\+?[0-9]{3,20}$`)
	reFeature    = regexp.MustCompile(`^-?[A-Za-z0-9_]{1,40}$`)
	reNetspeedUD = regexp.MustCompile(`^[0-9]{1,9}:[0-9]{1,9}$`)
)

// valueFlags are the allowed flags that take one value, with the rule for it.
var valueFlags = map[string]argRule{
	"-gpu":             oneOf("auto", "host", "swiftshader_indirect", "angle_indirect", "guest", "off"),
	"-netspeed":        netspeedRule,
	"-netdelay":        oneOf("gprs", "edge", "umts", "none"),
	"-http-proxy":      matches(reHTTPProxy, "an http or https URL with a host and an optional port, and no user name or password"),
	"-dns-server":      dnsRule,
	"-timezone":        matches(reTimezone, "a time zone name such as Europe/Paris"),
	"-change-locale":   matches(reLocale, "a locale such as en or en-US"),
	"-change-language": matches(reLanguage, "a two or three letter lower case language code"),
	"-change-country":  matches(reCountry, "two upper case letters"),
	"-camera-back":     cameraRule,
	"-camera-front":    cameraRule,
	"-prop":            matches(reProp, "name=value, with a lower case name of up to 61 characters and a value of up to 80"),
	"-cores":           coresRule,
	"-phone-number":    matches(rePhone, "3 to 20 digits with an optional leading +"),
	"-selinux":         oneOf("disabled", "permissive"),
	"-feature":         matches(reFeature, "1 to 40 letters, digits or underscores, optionally with a leading -"),
}

// boolFlags are the allowed flags that take no value.
var boolFlags = map[string]bool{
	"-no-boot-anim":     true,
	"-no-snapshot-load": true,
	"-no-snapshot-save": true,
	"-netfast":          true,
	"-no-audio":         true,
	"-lowram":           true,
	"-writable-system":  true,
	"-no-passive-gps":   true,
	"-delay-adb":        true,
	"-no-sim":           true,
}

// deniedFlags are flags that DroidYard sets itself, or that would reach qemu,
// the shell, ports or files. Nothing here is allowed, even as the value of a
// flag whose rule would otherwise accept it (-feature takes a leading -).
var deniedFlags = map[string]bool{
	"-qemu":                true,
	"-shell":               true,
	"-port":                true,
	"-ports":               true,
	"-avd":                 true,
	"-datadir":             true,
	"-sysdir":              true,
	"-system":              true,
	"-kernel":              true,
	"-wipe-data":           true,
	"-logcat-output":       true,
	"-tcpdump":             true,
	"-unix-pipe":           true,
	"-virtualscene-poster": true,
	"-no-window":           true,
	"-skip-adb-auth":       true,
	// The serial is set only through StartOptions.Serial, so each device keeps
	// its own identity.
	"-android-serialno": true,
}

// deniedPrefixes cover flag families: -grpc, -grpc-port and so on, and -net-tap,
// -net-tap-script and so on.
var deniedPrefixes = []string{"-grpc", "-net-tap"}

// ValidateArgs checks StartOptions.ExtraArgs. Every token must be an allowed
// flag, or the value of the value flag before it. The function returns the
// first problem it finds, and nothing is launched when it returns an error.
func ValidateArgs(args []string) error {
	if len(args) > MaxExtraArgs {
		return fmt.Errorf("extra args: %d tokens, the limit is %d", len(args), MaxExtraArgs)
	}
	props := 0
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if err := checkToken(tok); err != nil {
			return fmt.Errorf("extra arg %.40q %w", tok, err)
		}
		if !strings.HasPrefix(tok, "-") {
			return fmt.Errorf("extra arg %q is not a flag: a value must follow its flag", tok)
		}
		rule, takesValue := valueFlags[tok]
		if !takesValue {
			if !boolFlags[tok] {
				return fmt.Errorf("extra arg %q is not an allowed flag", tok)
			}
			continue
		}
		if i+1 >= len(args) {
			return fmt.Errorf("extra arg %q needs a value", tok)
		}
		i++
		val := args[i]
		if err := checkToken(val); err != nil {
			return fmt.Errorf("extra arg %q value %.40q %w", tok, val, err)
		}
		if isDenied(val) {
			return fmt.Errorf("extra arg %q value %q is not an allowed value", tok, val)
		}
		if err := rule(val); err != nil {
			return fmt.Errorf("extra arg %q: value %q %v", tok, val, err)
		}
		if tok == "-prop" {
			props++
			if props > maxPropArgs {
				return fmt.Errorf("extra arg \"-prop\": at most %d -prop flags", maxPropArgs)
			}
		}
	}
	return nil
}

// extraSetsFlag reports whether flag is one of args, not a value. Call it only
// after ValidateArgs has accepted args.
func extraSetsFlag(args []string, flag string) bool {
	for i := 0; i < len(args); i++ {
		if args[i] == flag {
			return true
		}
		if _, takesValue := valueFlags[args[i]]; takesValue {
			i++ // skip the value
		}
	}
	return false
}

// checkToken rejects a token that is too long or has a control character.
func checkToken(tok string) error {
	if len(tok) > maxArgBytes {
		return fmt.Errorf("is longer than %d bytes", maxArgBytes)
	}
	for i := 0; i < len(tok); i++ {
		if c := tok[i]; c < 0x20 || c == 0x7f {
			return fmt.Errorf("contains a control character (byte 0x%02x)", c)
		}
	}
	return nil
}

func isDenied(tok string) bool {
	if deniedFlags[tok] {
		return true
	}
	for _, p := range deniedPrefixes {
		if strings.HasPrefix(tok, p) {
			return true
		}
	}
	return false
}

// oneOf accepts exactly one of words.
func oneOf(words ...string) argRule {
	return func(v string) error {
		for _, w := range words {
			if v == w {
				return nil
			}
		}
		return fmt.Errorf("must be one of %s", strings.Join(words, ", "))
	}
}

// matches accepts a value that matches re. want describes the rule in the error.
func matches(re *regexp.Regexp, want string) argRule {
	return func(v string) error {
		if re.MatchString(v) {
			return nil
		}
		return errors.New("must be " + want)
	}
}

var netspeedNames = map[string]bool{
	"gsm": true, "hscsd": true, "gprs": true, "edge": true, "umts": true,
	"hsdpa": true, "lte": true, "evdo": true, "full": true,
}

func netspeedRule(v string) error {
	if netspeedNames[v] || reNetspeedUD.MatchString(v) {
		return nil
	}
	return errors.New("must be a network speed name, or two integers as UP:DOWN")
}

func dnsRule(v string) error {
	servers := strings.Split(v, ",")
	if len(servers) > 4 {
		return fmt.Errorf("must list at most 4 servers, got %d", len(servers))
	}
	for _, s := range servers {
		if !validServer(s) {
			return fmt.Errorf("must be a comma-separated list of IPv4 addresses or host names, and %q is neither", s)
		}
	}
	return nil
}

// validServer accepts an IPv4 address, or a host name of letters, digits and
// hyphens with no empty or hyphen-edged label.
func validServer(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	if strings.Trim(s, "0123456789.") == "" {
		// Digits and dots only: it must be a whole IPv4 address.
		ip := net.ParseIP(s)
		return ip != nil && ip.To4() != nil
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			isLetterOrDigit := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
			if !isLetterOrDigit && c != '-' {
				return false
			}
		}
	}
	return true
}

func cameraRule(v string) error {
	switch v {
	case "none", "emulated", "virtualscene":
		return nil
	}
	if reWebcam.MatchString(v) {
		return nil
	}
	return errors.New("must be none, emulated, virtualscene, or webcam0 to webcam9")
}

func coresRule(v string) error {
	if reCores.MatchString(v) {
		if n, _ := strconv.Atoi(v); n >= 1 && n <= 16 {
			return nil
		}
	}
	return errors.New("must be a whole number from 1 to 16")
}
