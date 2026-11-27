package adbctl

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPutSettingArgs(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").PutSetting(context.Background(), "secure", "adb_enabled", "1"); err != nil {
		t.Fatalf("PutSetting: %v", err)
	}
	expectOneCall(t, r, "shell", "settings", "put", "secure", "adb_enabled", "'1'")
}

func TestPutSettingQuotesValue(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"plain", "Pixel 8", "'Pixel 8'"},
		{"single quote", "a'b", `'a'\''b'`},
		{"semicolon", "x; reboot", "'x; reboot'"},
		{"command substitution", "$(id)", "'$(id)'"},
		{"backticks", "`id`", "'`id`'"},
		{"quote breakout", "a'; rm -rf /; echo '", `'a'\''; rm -rf /; echo '\'''`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := New(r, "S").PutSetting(context.Background(), "global", "device_name", tc.value); err != nil {
				t.Fatalf("PutSetting: %v", err)
			}
			expectOneCall(t, r, "shell", "settings", "put", "global", "device_name", tc.want)
		})
	}
}

func TestPutSettingRejectsNewlineAndControlCharacters(t *testing.T) {
	for _, value := range []string{"a\nb", "a\x00b", "a\tb", "x\x7f", "x\r"} {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").PutSetting(context.Background(), "global", "k", value); err == nil {
			t.Errorf("value %q: expected error", value)
		}
		expectNoCalls(t, r)
	}
}

func TestPutSettingValueLength(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").PutSetting(context.Background(), "global", "k", ""); err == nil {
		t.Error("empty value: expected error")
	}
	expectNoCalls(t, r)

	r = &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").PutSetting(context.Background(), "global", "k", strings.Repeat("v", 501)); err == nil {
		t.Error("501 bytes: expected error")
	}
	expectNoCalls(t, r)

	r = &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").PutSetting(context.Background(), "global", "k", strings.Repeat("v", 500)); err != nil {
		t.Fatalf("500 bytes rejected: %v", err)
	}
	if len(r.calls) != 1 {
		t.Errorf("calls = %d, want 1", len(r.calls))
	}
}

func TestSettingNamespaceAndKeyRejected(t *testing.T) {
	ctx := context.Background()
	ops := []struct {
		name string
		run  func(c *Client, ns, key string) error
	}{
		{"PutSetting", func(c *Client, ns, key string) error { return c.PutSetting(ctx, ns, key, "1") }},
		{"GetSetting", func(c *Client, ns, key string) error { _, err := c.GetSetting(ctx, ns, key); return err }},
		{"DeleteSetting", func(c *Client, ns, key string) error { return c.DeleteSetting(ctx, ns, key) }},
	}
	badNamespaces := []string{"", "Global", "SECURE", "user", "global; reboot", "system ", "global\n"}
	badKeys := []string{"", "a b", "a;b", "$(id)", "a/b", "a'b", "adb_enabled\n", "x\x00", strings.Repeat("k", 81)}

	for _, op := range ops {
		for _, ns := range badNamespaces {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := op.run(New(r, "S"), ns, "ok_key"); err == nil {
				t.Errorf("%s: namespace %q: expected error", op.name, ns)
			}
			expectNoCalls(t, r)
		}
		for _, key := range badKeys {
			r := &fakeRunner{reply: fixed("", nil)}
			if err := op.run(New(r, "S"), "global", key); err == nil {
				t.Errorf("%s: key %q: expected error", op.name, key)
			}
			expectNoCalls(t, r)
		}
	}
}

func TestSettingKeyAtLengthLimit(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").PutSetting(context.Background(), "system", strings.Repeat("k", 80), "1"); err != nil {
		t.Fatalf("80-character key rejected: %v", err)
	}
	if len(r.calls) != 1 {
		t.Errorf("calls = %d, want 1", len(r.calls))
	}
}

func TestGetSettingTrimsAndMapsNull(t *testing.T) {
	cases := map[string]string{
		"  1\n":     "1",
		"null\n":    "",
		"":          "",
		"Pixel\r\n": "Pixel",
	}
	for out, want := range cases {
		r := &fakeRunner{reply: fixed(out, nil)}
		got, err := New(r, "S").GetSetting(context.Background(), "global", "device_name")
		if err != nil {
			t.Fatalf("GetSetting(%q): %v", out, err)
		}
		if got != want {
			t.Errorf("GetSetting output %q = %q, want %q", out, got, want)
		}
		expectOneCall(t, r, "shell", "settings", "get", "global", "device_name")
	}
}

func TestGetSettingRunErrorIsReturned(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if _, err := New(r, "S").GetSetting(context.Background(), "global", "k"); err == nil {
		t.Fatal("expected error when adb fails")
	}
}

func TestDeleteSettingArgs(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").DeleteSetting(context.Background(), "secure", "adb_enabled"); err != nil {
		t.Fatalf("DeleteSetting: %v", err)
	}
	expectOneCall(t, r, "shell", "settings", "delete", "secure", "adb_enabled")
}

func TestToggles(t *testing.T) {
	cases := []struct {
		name string
		call func(c *Client, on bool) error
		args []string
	}{
		{"wifi", func(c *Client, on bool) error { return c.SetWiFi(context.Background(), on) },
			[]string{"shell", "svc", "wifi"}},
		{"mobile data", func(c *Client, on bool) error { return c.SetMobileData(context.Background(), on) },
			[]string{"shell", "svc", "data"}},
		{"airplane", func(c *Client, on bool) error { return c.SetAirplane(context.Background(), on) },
			[]string{"shell", "cmd", "connectivity", "airplane-mode"}},
	}
	for _, tc := range cases {
		for _, on := range []bool{true, false} {
			word := "disable"
			if on {
				word = "enable"
			}
			r := &fakeRunner{reply: fixed("", nil)}
			if err := tc.call(New(r, "S"), on); err != nil {
				t.Fatalf("%s on=%v: %v", tc.name, on, err)
			}
			want := append(append([]string(nil), tc.args...), word)
			expectOneCall(t, r, want...)
		}
	}
}

func TestToggleRunErrorIsReturned(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").SetWiFi(context.Background(), true); err == nil {
		t.Fatal("expected error when adb fails")
	}
}

func TestSetProxyValid(t *testing.T) {
	cases := map[string]string{
		"proxy.example.com:8080": "proxy.example.com:8080",
		"10.0.2.2:8888":          "10.0.2.2:8888",
		"localhost:65535":        "localhost:65535",
		"my-proxy1:1":            "my-proxy1:1",
		"10.0.2.2:08080":         "10.0.2.2:8080",
	}
	for in, want := range cases {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").SetProxy(context.Background(), in); err != nil {
			t.Fatalf("SetProxy(%q): %v", in, err)
		}
		expectOneCall(t, r, "shell", "settings", "put", "global", "http_proxy", "'"+want+"'")
	}
}

func TestSetProxyRejects(t *testing.T) {
	bad := []string{
		"", "proxy", "proxy:", ":8080", "proxy:0", "proxy:65536", "proxy:+80", "proxy:-80",
		"proxy:80a", "proxy:123456", "proxy:80\n", "1.2.3:80", "256.1.1.1:80", "proxy name:80",
		"proxy;rm:80", "$(id):80", "[::1]:8080", "a:b:80", "proxy:  80", "x'y:80",
	}
	for _, in := range bad {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").SetProxy(context.Background(), in); err == nil {
			t.Errorf("SetProxy(%q): expected error", in)
		}
		expectNoCalls(t, r)
	}
}

func TestClearProxyArgs(t *testing.T) {
	r := &fakeRunner{reply: fixed("", nil)}
	if err := New(r, "S").ClearProxy(context.Background()); err != nil {
		t.Fatalf("ClearProxy: %v", err)
	}
	expectOneCall(t, r, "shell", "settings", "put", "global", "http_proxy", "':0'")
}

func TestSetTimeZoneValid(t *testing.T) {
	for _, tz := range []string{"UTC", "Europe/Paris", "America/Argentina/Buenos_Aires", "Etc/GMT+1"} {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").SetTimeZone(context.Background(), tz); err != nil {
			t.Fatalf("SetTimeZone(%q): %v", tz, err)
		}
		expectOneCall(t, r, "shell", "settings", "put", "global", "time_zone", "'"+tz+"'")
	}
}

func TestSetTimeZoneRejects(t *testing.T) {
	bad := []string{
		"", "Europe/", "/Paris", "Europe Paris", "Europe/Paris;rm", "$(id)", "Europe/Paris\n",
		"1Europe", "A/B/C/D", "Europe//Paris", "Europe/Pa'ris", "..", "Europe/Paris`id`",
	}
	for _, tz := range bad {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").SetTimeZone(context.Background(), tz); err == nil {
			t.Errorf("SetTimeZone(%q): expected error", tz)
		}
		expectNoCalls(t, r)
	}
}

func TestSetDeviceNameValid(t *testing.T) {
	cases := map[string]string{
		"Test Phone":            "'Test Phone'",
		"Pixel_8.lab-2":         "'Pixel_8.lab-2'",
		strings.Repeat("a", 60): "'" + strings.Repeat("a", 60) + "'",
	}
	for name, want := range cases {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").SetDeviceName(context.Background(), name); err != nil {
			t.Fatalf("SetDeviceName(%q): %v", name, err)
		}
		expectOneCall(t, r, "shell", "settings", "put", "global", "device_name", want)
	}
}

func TestSetDeviceNameRejects(t *testing.T) {
	bad := []string{
		"", strings.Repeat("a", 61), "a'b", "a;b", "$(id)", "a\nb", "a/b", "café",
		"a`id`", "a\"b", "x'; reboot; '", "a\x00b",
	}
	for _, name := range bad {
		r := &fakeRunner{reply: fixed("", nil)}
		if err := New(r, "S").SetDeviceName(context.Background(), name); err == nil {
			t.Errorf("SetDeviceName(%q): expected error", name)
		}
		expectNoCalls(t, r)
	}
}

func TestSettingsRunErrorIsReturned(t *testing.T) {
	r := &fakeRunner{reply: fixed("", errors.New("device offline"))}
	if err := New(r, "S").PutSetting(context.Background(), "global", "k", "1"); err == nil {
		t.Fatal("expected error when adb fails")
	}
}
