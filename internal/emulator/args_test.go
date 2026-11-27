package emulator

import (
	"fmt"
	"strings"
	"testing"
)

func TestValidateArgsValueFlags(t *testing.T) {
	cases := []struct {
		flag string
		good []string
		bad  []string
	}{
		{"-gpu",
			[]string{"auto", "host", "swiftshader_indirect", "angle_indirect", "guest", "off"},
			[]string{"metal", "Host", "", "host;rm"}},
		{"-netspeed",
			[]string{"gsm", "hscsd", "gprs", "edge", "umts", "hsdpa", "lte", "evdo", "full", "384:1000"},
			[]string{"fast", "1000", "a:b", "-1:5", ""}},
		{"-netdelay",
			[]string{"gprs", "edge", "umts", "none"},
			[]string{"lte", "", "none2"}},
		{"-http-proxy",
			[]string{"http://proxy.example.com:3128", "https://10.0.0.1", "http://proxy"},
			[]string{"ftp://x", "http://user:pw@proxy:3128", "http://proxy:99999999", "http://proxy/path", "proxy:3128"}},
		{"-dns-server",
			[]string{"8.8.8.8", "8.8.8.8,1.1.1.1", "dns.example.com", "a,b,c,d", "10.0.0.1,ns1.example.com"},
			[]string{"8.8.8", "256.1.1.1", "a,b,c,d,e", "dns_example.com", "-bad.example.com", "a..b", "", "a,,b"}},
		{"-timezone",
			[]string{"Europe/Paris", "America/Argentina/Buenos_Aires", "UTC", "Etc/GMT+5"},
			[]string{"../etc", "Europe//Paris", "Europe/Paris/a/b", "1Europe", "Europe Paris"}},
		{"-change-locale",
			[]string{"en", "en-US", "fr_CA", "zho-Hant"},
			[]string{"EN-us", "english", "en-", "en-U5"}},
		{"-change-language",
			[]string{"en", "fra"},
			[]string{"en-US", "EN", "e"}},
		{"-change-country",
			[]string{"US", "FR"},
			[]string{"us", "USA", "U1"}},
		{"-camera-back",
			[]string{"none", "emulated", "virtualscene", "webcam0", "webcam9"},
			[]string{"webcam10", "webcam", "real", "Emulated"}},
		{"-camera-front",
			[]string{"none", "emulated", "virtualscene", "webcam0", "webcam9"},
			[]string{"webcam10", "webcam", "real", "Emulated"}},
		{"-prop",
			[]string{"ro.product.model=Pixel 6", "persist.sys.foo=a,b:c/d", "a="},
			[]string{"Ro.x=1", "no-equals", "a.b=c=d", "1abc=x", "a=x#", "a=" + strings.Repeat("x", 81), strings.Repeat("a", 62) + "=x"}},
		{"-cores",
			[]string{"1", "4", "16"},
			[]string{"0", "17", "+4", "4.5", "", "100"}},
		{"-phone-number",
			[]string{"+15551234567", "5551234"},
			[]string{"15", "+1-555", "call me", "+"}},
		{"-selinux",
			[]string{"disabled", "permissive"},
			[]string{"enforcing", ""}},
		{"-feature",
			[]string{"Vulkan", "-Vulkan", "GLDMAEnabled"},
			[]string{"", "-", "Vulkan;rm", "-qemu", strings.Repeat("A", 41)}},
	}
	for _, c := range cases {
		t.Run(c.flag, func(t *testing.T) {
			for _, v := range c.good {
				if err := ValidateArgs([]string{c.flag, v}); err != nil {
					t.Errorf("%s %q rejected: %v", c.flag, v, err)
				}
			}
			for _, v := range c.bad {
				err := ValidateArgs([]string{c.flag, v})
				if err == nil {
					t.Errorf("%s %q accepted", c.flag, v)
					continue
				}
				if !strings.Contains(err.Error(), c.flag) {
					t.Errorf("%s %q: error %q does not name the flag", c.flag, v, err)
				}
			}
		})
	}
}

func TestValidateArgsBooleanFlags(t *testing.T) {
	for _, f := range []string{"-no-boot-anim", "-no-snapshot-load", "-no-snapshot-save", "-netfast",
		"-no-audio", "-lowram", "-writable-system", "-no-passive-gps", "-delay-adb", "-no-sim"} {
		if err := ValidateArgs([]string{f}); err != nil {
			t.Errorf("%s rejected: %v", f, err)
		}
		// A boolean flag takes no value, so the next token is not a flag.
		if err := ValidateArgs([]string{f, "yes"}); err == nil {
			t.Errorf("%s followed by a value accepted", f)
		}
	}
}

func TestValidateArgsRejectsFlags(t *testing.T) {
	rejected := []string{
		"-qemu", "-shell", "-port", "-ports", "-avd", "-datadir", "-sysdir", "-system",
		"-kernel", "-wipe-data", "-grpc", "-grpc-port", "-logcat-output", "-tcpdump",
		"-unix-pipe", "-net-tap", "-net-tap-script", "-virtualscene-poster", "-no-window",
		"-skip-adb-auth", "-no-snapshot", "-unknown-flag",
	}
	for _, f := range rejected {
		if err := ValidateArgs([]string{f}); err == nil || !strings.Contains(err.Error(), f) {
			t.Errorf("%s alone: err = %v, want an error naming it", f, err)
		}
		if err := ValidateArgs([]string{"-no-audio", f, "5570"}); err == nil || !strings.Contains(err.Error(), f) {
			t.Errorf("%s after -no-audio: err = %v, want an error naming it", f, err)
		}
	}
}

func TestValidateArgsQemuAndTail(t *testing.T) {
	cases := [][]string{
		{"-qemu", "-cpu", "max"},
		{"-no-audio", "-qemu", "-m", "2048"},
		{"-gpu", "host", "-qemu"},
	}
	for _, args := range cases {
		err := ValidateArgs(args)
		if err == nil || !strings.Contains(err.Error(), "-qemu") {
			t.Errorf("ValidateArgs(%q) = %v, want an error naming -qemu", args, err)
		}
	}
}

func TestValidateArgsNonFlagTokens(t *testing.T) {
	for _, args := range [][]string{{"host"}, {""}, {"-no-audio", "stray"}} {
		if err := ValidateArgs(args); err == nil {
			t.Errorf("ValidateArgs(%q) accepted a token that is not a flag", args)
		}
	}
	if err := ValidateArgs(nil); err != nil {
		t.Errorf("ValidateArgs(nil) = %v", err)
	}
}

func TestValidateArgsCountLimit(t *testing.T) {
	ok := make([]string, MaxExtraArgs)
	for i := range ok {
		ok[i] = "-no-audio"
	}
	if err := ValidateArgs(ok); err != nil {
		t.Errorf("%d tokens rejected: %v", MaxExtraArgs, err)
	}
	tooMany := append(ok, "-no-audio")
	if err := ValidateArgs(tooMany); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("%d tokens: err = %v, want a limit error", len(tooMany), err)
	}
	if MaxExtraArgs != 24 {
		t.Errorf("MaxExtraArgs = %d, want 24", MaxExtraArgs)
	}
}

func TestValidateArgsPropLimit(t *testing.T) {
	var eight, nine []string
	for i := 0; i < 9; i++ {
		eight = append(eight, "-prop", fmt.Sprintf("vendor.test%d=1", i))
		if i < 8 {
			nine = append(nine, "-prop", fmt.Sprintf("vendor.test%d=1", i))
		}
	}
	if err := ValidateArgs(nine); err != nil {
		t.Errorf("8 -prop flags rejected: %v", err)
	}
	// Nine -prop flags are 18 tokens: the count limit is the one that fires.
	err := ValidateArgs(eight)
	if err == nil || !strings.Contains(err.Error(), "-prop") {
		t.Errorf("9 -prop flags: err = %v, want an error naming -prop", err)
	}
}

func TestValidateArgsRejectsControlCharacters(t *testing.T) {
	for _, args := range [][]string{
		{"-gpu", "host\n"},
		{"-gpu", "ho\x00st"},
		{"-no-audio\t"},
		{"-cores", "4\x7f"},
		{"-prop", "ro.a=b\r"},
	} {
		err := ValidateArgs(args)
		if err == nil || !strings.Contains(err.Error(), "control") {
			t.Errorf("ValidateArgs(%q) = %v, want a control character error", args, err)
		}
	}
}

func TestValidateArgsRejectsLongTokens(t *testing.T) {
	long := "-" + strings.Repeat("a", 200) // 201 bytes
	if err := ValidateArgs([]string{long}); err == nil || !strings.Contains(err.Error(), "longer") {
		t.Errorf("201-byte flag: err = %v, want a length error", err)
	}
	if err := ValidateArgs([]string{"-prop", "a=" + strings.Repeat("x", 200)}); err == nil {
		t.Error("a 200-byte -prop value accepted")
	}
}

// The serial comes only from StartOptions.Serial, so a flag the user passes must
// not set it, whether it stands alone or is taken as a value.
func TestValidateArgsRejectsSerialFlag(t *testing.T) {
	for _, args := range [][]string{
		{"-android-serialno", "DYABC123"},
		{"-no-audio", "-android-serialno", "DYABC123"},
		{"-feature", "-android-serialno"},
		{"-android-serialno"},
	} {
		if err := ValidateArgs(args); err == nil || !strings.Contains(err.Error(), "-android-serialno") {
			t.Errorf("ValidateArgs(%q) = %v, want an error naming -android-serialno", args, err)
		}
	}
}
