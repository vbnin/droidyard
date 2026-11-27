package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// screenPNG is a PNG signature followed by a few bytes. adbctl checks only the
// signature, so this is enough to stand in for a screenshot.
const screenPNG = "\x89PNG\r\n\x1a\nPIXELS"

func TestDeviceOpsScreenRoutesAreListed(t *testing.T) {
	m, _ := opsManager(t)
	want := []string{
		"GET /api/device/screenshot", "POST /api/device/power",
		"POST /api/device/input", "POST /api/device/setting", "POST /api/device/config",
	}
	listed := make(map[string]bool)
	for _, rt := range m.routeList() {
		listed[rt.pattern] = true
	}
	for _, p := range want {
		if !listed[p] {
			t.Errorf("%s is not in routeList", p)
		}
	}
}

func TestDeviceOpsScreenshotReturnsThePNG(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) { return screenPNG, nil }
	rec := call(t, m, http.MethodGet, "/api/device/screenshot?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if rec.Body.String() != screenPNG {
		t.Errorf("body %q, want the PNG bytes unchanged", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type %q, want image/png", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", cc)
	}
	if got := fake.joined(); got != "exec-out screencap -p" {
		t.Errorf("adb calls %q, want exec-out screencap -p", got)
	}
	if calls := fake.recorded(); len(calls) != 1 || calls[0].serial != "emulator-5554" {
		t.Errorf("adb serial: %+v, want emulator-5554", calls)
	}
}

func TestDeviceOpsScreenshotRefusesNonPNG(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) { return "<html>error</html>", nil }
	rec := call(t, m, http.MethodGet, "/api/device/screenshot?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusBadGateway)
	if msg := errorText(t, rec.Body.Bytes()); !strings.Contains(msg, "not a PNG") {
		t.Errorf("message %q does not say the output is not a PNG", msg)
	}
}

func TestDeviceOpsScreenshotUnknownStoppedAndMissingID(t *testing.T) {
	m, fake := opsManager(t)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/screenshot?id=d-nope", "", nil), http.StatusNotFound)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/screenshot?id=d-off001", "", nil), http.StatusConflict)
	wantStatus(t, call(t, m, http.MethodGet, "/api/device/screenshot", "", nil), http.StatusBadRequest)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused screenshot requests", n)
	}
}

func TestDeviceOpsPowerSendsTheAction(t *testing.T) {
	want := map[string]string{
		"screen-off": "shell input keyevent KEYCODE_SLEEP",
		"wake":       "shell input keyevent KEYCODE_WAKEUP",
		"home":       "shell input keyevent KEYCODE_HOME",
		"back":       "shell input keyevent KEYCODE_BACK",
		"recents":    "shell input keyevent KEYCODE_APP_SWITCH",
		"reboot":     "reboot",
	}
	for action, cmd := range want {
		t.Run(action, func(t *testing.T) {
			m, fake := opsManager(t)
			body := `{"id":"d-run001","action":"` + action + `"}`
			rec := call(t, m, http.MethodPost, "/api/device/power", body, nil)
			wantStatus(t, rec, http.StatusOK)
			if !strings.Contains(rec.Body.String(), `"ok":true`) {
				t.Errorf("answer %q, want ok:true", rec.Body.String())
			}
			if got := fake.joined(); got != cmd {
				t.Errorf("adb calls %q, want %q", got, cmd)
			}
		})
	}
}

func TestDeviceOpsPowerRefusesBadAction(t *testing.T) {
	m, fake := opsManager(t)
	for _, body := range []string{
		`{"id":"d-run001","action":"lock"}`,
		`{"id":"d-run001","action":""}`,
		`{"id":"d-run001","action":"reboot; rm"}`,
		`{"id":"d-run001"}`,
	} {
		wantStatus(t, call(t, m, http.MethodPost, "/api/device/power", body, nil), http.StatusBadRequest)
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused power requests", n)
	}
}

func TestDeviceOpsInputSendsTheCommand(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"text", `{"id":"d-run001","type":"text","text":"hi there"}`, "shell input text 'hi%sthere'"},
		{"tap", `{"id":"d-run001","type":"tap","x":10,"y":20}`, "shell input tap 10 20"},
		{"swipe", `{"id":"d-run001","type":"swipe","x":1,"y":2,"x2":3,"y2":4,"durationMs":300}`, "shell input swipe 1 2 3 4 300"},
		{"key", `{"id":"d-run001","type":"key","key":"KEYCODE_ENTER"}`, "shell input keyevent KEYCODE_ENTER"},
		{"numeric key", `{"id":"d-run001","type":"key","key":"66"}`, "shell input keyevent 66"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, fake := opsManager(t)
			wantStatus(t, call(t, m, http.MethodPost, "/api/device/input", c.body, nil), http.StatusOK)
			if got := fake.joined(); got != c.want {
				t.Errorf("adb calls %q, want %q", got, c.want)
			}
		})
	}
}

func TestDeviceOpsInputRefusesBadInput(t *testing.T) {
	m, fake := opsManager(t)
	for _, body := range []string{
		`{"id":"d-run001","type":"tap","x":-1,"y":5}`,
		`{"id":"d-run001","type":"tap","x":10001,"y":5}`,
		`{"id":"d-run001","type":"tap","x":5}`,
		`{"id":"d-run001","type":"swipe","x":1,"y":2,"x2":3,"y2":4,"durationMs":10001}`,
		`{"id":"d-run001","type":"swipe","x":1,"y":2,"y2":4,"durationMs":300}`,
		`{"id":"d-run001","type":"text","text":""}`,
		`{"id":"d-run001","type":"text","text":"` + strings.Repeat("a", 501) + `"}`,
		`{"id":"d-run001","type":"text","text":"a\nb"}`,
		`{"id":"d-run001","type":"key","key":"KEYCODE_ENTER; rm"}`,
		`{"id":"d-run001","type":"key","key":"1234"}`,
		`{"id":"d-run001","type":"poke"}`,
		`{"id":"d-run001"}`,
	} {
		rec := call(t, m, http.MethodPost, "/api/device/input", body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (body %q)", body, rec.Code, rec.Body.String())
		}
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused input requests", n)
	}
}

func TestDeviceOpsInputBodyIsCapped(t *testing.T) {
	m, fake := opsManager(t)
	body := `{"id":"d-run001","type":"text","text":"` + strings.Repeat("a", 90<<10) + `"}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/input", body, nil), http.StatusRequestEntityTooLarge)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for an oversize body", n)
	}
}

func TestDeviceOpsSettingPut(t *testing.T) {
	m, fake := opsManager(t)
	body := `{"id":"d-run001","op":"put","namespace":"global","key":"time_zone","value":"Europe/Paris"}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/setting", body, nil), http.StatusOK)
	if got, want := fake.joined(), "shell settings put global time_zone 'Europe/Paris'"; got != want {
		t.Errorf("adb calls %q, want %q", got, want)
	}
}

func TestDeviceOpsSettingGetReturnsTheValue(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) { return "  1\n", nil }
	rec := call(t, m, http.MethodPost, "/api/device/setting", `{"id":"d-run001","op":"get","namespace":"secure","key":"adb_enabled"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Value string `json:"value"`
	}
	decode(t, rec, &got)
	if got.Value != "1" {
		t.Errorf("value %q, want 1", got.Value)
	}
	if want := "shell settings get secure adb_enabled"; fake.joined() != want {
		t.Errorf("adb calls %q, want %q", fake.joined(), want)
	}
}

func TestDeviceOpsSettingGetNullIsEmpty(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) { return "null\n", nil }
	rec := call(t, m, http.MethodPost, "/api/device/setting", `{"id":"d-run001","op":"get","namespace":"global","key":"http_proxy"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Value string `json:"value"`
	}
	decode(t, rec, &got)
	if got.Value != "" {
		t.Errorf("value %q, want empty for an unset key", got.Value)
	}
}

func TestDeviceOpsSettingDelete(t *testing.T) {
	m, fake := opsManager(t)
	body := `{"id":"d-run001","op":"delete","namespace":"system","key":"screen_brightness"}`
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/setting", body, nil), http.StatusOK)
	if got, want := fake.joined(), "shell settings delete system screen_brightness"; got != want {
		t.Errorf("adb calls %q, want %q", got, want)
	}
}

func TestDeviceOpsSettingRefusesBadInput(t *testing.T) {
	m, fake := opsManager(t)
	for _, body := range []string{
		`{"id":"d-run001","op":"put","namespace":"bogus","key":"x","value":"1"}`,
		`{"id":"d-run001","op":"get","namespace":"Global","key":"x"}`,
		`{"id":"d-run001","op":"get","namespace":"system","key":"a;b"}`,
		`{"id":"d-run001","op":"poke","namespace":"system","key":"x"}`,
		`{"id":"d-run001","op":"put","namespace":"global","key":"x","value":""}`,
		`{"id":"d-run001","op":"put","namespace":"global","key":"x","value":"` + strings.Repeat("a", 501) + `"}`,
		`{"id":"d-run001","op":"put","namespace":"global","key":"x","value":"a\nb"}`,
		`{"id":"d-run001","op":"delete","namespace":"system"}`,
	} {
		rec := call(t, m, http.MethodPost, "/api/device/setting", body, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (body %q)", body, rec.Code, rec.Body.String())
		}
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused setting requests", n)
	}
}

func TestDeviceOpsConfigAppliesEachFieldInOrder(t *testing.T) {
	m, fake := opsManager(t)
	body := `{"id":"d-run001","deviceName":"Test Pixel","timezone":"Europe/Paris",` +
		`"proxy":"proxy.local:8080","airplane":false,"mobileData":true,"wifi":false}`
	rec := call(t, m, http.MethodPost, "/api/device/config", body, nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Results []struct {
			Field string `json:"field"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	decode(t, rec, &got)
	var fields []string
	for _, r := range got.Results {
		fields = append(fields, r.Field)
		if !r.OK || r.Error != "" {
			t.Errorf("%s: ok %v error %q, want ok", r.Field, r.OK, r.Error)
		}
	}
	if strings.Join(fields, ",") != "wifi,mobileData,airplane,proxy,timezone,deviceName" {
		t.Errorf("result order %v", fields)
	}
	want := strings.Join([]string{
		"shell svc wifi disable",
		"shell svc data enable",
		"shell cmd connectivity airplane-mode disable",
		"shell settings put global http_proxy 'proxy.local:8080'",
		"shell settings put global time_zone 'Europe/Paris'",
		"shell settings put global device_name 'Test Pixel'",
	}, "\n")
	if fake.joined() != want {
		t.Errorf("adb calls:\n%s\nwant:\n%s", fake.joined(), want)
	}
}

func TestDeviceOpsConfigEmptyProxyClears(t *testing.T) {
	m, fake := opsManager(t)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/config", `{"id":"d-run001","proxy":""}`, nil), http.StatusOK)
	if want := "shell settings put global http_proxy ':0'"; fake.joined() != want {
		t.Errorf("adb calls %q, want %q", fake.joined(), want)
	}
}

func TestDeviceOpsConfigPartialFailureReportsEachField(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		if strings.Join(args, " ") == "shell svc data disable" {
			return "", errors.New("device went away")
		}
		return "", nil
	}
	body := `{"id":"d-run001","wifi":true,"mobileData":false,"proxy":"bad host:80",` +
		`"timezone":"Europe/Paris","deviceName":"Test Pixel"}`
	rec := call(t, m, http.MethodPost, "/api/device/config", body, nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Results []struct {
			Field string `json:"field"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"results"`
	}
	decode(t, rec, &got)
	if len(got.Results) != 5 {
		t.Fatalf("results %+v, want 5 fields", got.Results)
	}
	checks := []struct {
		field, errPart string
		ok             bool
	}{
		{"wifi", "", true},
		{"mobileData", "device went away", false},
		{"proxy", "host", false},
		{"timezone", "", true},
		{"deviceName", "", true},
	}
	for i, c := range checks {
		r := got.Results[i]
		if r.Field != c.field || r.OK != c.ok || !strings.Contains(r.Error, c.errPart) {
			t.Errorf("result %d: %+v, want field %s ok %v error containing %q", i, r, c.field, c.ok, c.errPart)
		}
	}
	// The proxy was refused before adb ran, and the fields after it still ran.
	want := strings.Join([]string{
		"shell svc wifi enable",
		"shell svc data disable",
		"shell settings put global time_zone 'Europe/Paris'",
		"shell settings put global device_name 'Test Pixel'",
	}, "\n")
	if fake.joined() != want {
		t.Errorf("adb calls:\n%s\nwant:\n%s", fake.joined(), want)
	}
}

func TestDeviceOpsConfigStatusWhenNothingApplied(t *testing.T) {
	m, fake := opsManager(t)
	// Every field refused before adb ran: 400, and no adb call.
	rec := call(t, m, http.MethodPost, "/api/device/config", `{"id":"d-run001","proxy":"bad host:80","deviceName":"bad;name"}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused config fields", n)
	}
	// The one field reached adb and failed: 502.
	fake.reply = func(args []string) (string, error) { return "", errors.New("adb offline") }
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/config", `{"id":"d-run001","wifi":true}`, nil), http.StatusBadGateway)
}

func TestDeviceOpsConfigNeedsAFieldAndADevice(t *testing.T) {
	m, fake := opsManager(t)
	for _, c := range []struct {
		body string
		want int
	}{
		{`{"id":"d-run001"}`, http.StatusBadRequest},
		{`{"id":"d-run001","unknown":1}`, http.StatusBadRequest},
		{`{"wifi":true}`, http.StatusBadRequest},
		{`{"id":"d-nope","wifi":true}`, http.StatusNotFound},
		{`{"id":"d-off001","wifi":true}`, http.StatusConflict},
	} {
		rec := call(t, m, http.MethodPost, "/api/device/config", c.body, nil)
		if rec.Code != c.want {
			t.Errorf("%s: status %d, want %d (body %q)", c.body, rec.Code, c.want, rec.Body.String())
		}
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for refused config requests", n)
	}
}

func TestDeviceOpsSettingAndInputUnknownAndStopped(t *testing.T) {
	m, fake := opsManager(t)
	for _, c := range []struct {
		path, body string
		want       int
	}{
		{"/api/device/power", `{"id":"d-nope","action":"wake"}`, http.StatusNotFound},
		{"/api/device/power", `{"id":"d-off001","action":"wake"}`, http.StatusConflict},
		{"/api/device/input", `{"id":"d-off001","type":"tap","x":1,"y":1}`, http.StatusConflict},
		{"/api/device/setting", `{"id":"d-nope","op":"get","namespace":"global","key":"x"}`, http.StatusNotFound},
		{"/api/device/setting", `{"id":"d-off001","op":"delete","namespace":"global","key":"x"}`, http.StatusConflict},
	} {
		wantStatus(t, call(t, m, http.MethodPost, c.path, c.body, nil), c.want)
	}
	if n := len(fake.recorded()); n != 0 {
		t.Errorf("adb was called %d times for unknown or stopped devices", n)
	}
}
