package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

// fakeOpenURLToken is a token in the shape of an enrollment link. It must never
// reach a log line.
const fakeOpenURLToken = "TESTTOKEN12345678"

// fakeEnrollmentLink is an enrollment link for the test device.
const fakeEnrollmentLink = "https://enterprise.google.com/android/enroll?et=" + fakeOpenURLToken

// openURLBody is the JSON body of POST /api/device/open-url for one URL.
func openURLBody(url string) string {
	return `{"id":"d-run001","url":"` + url + `"}`
}

// TestOpenEnrollmentLinkTurnsRelayOnBeforeOpen: an enrollment link on a device
// with the relay off turns the relay on once, before the link is opened. The
// relay stays on, and the step is logged without the link or the token.
func TestOpenEnrollmentLinkTurnsRelayOnBeforeOpen(t *testing.T) {
	m, fake, h := relayManager(t)
	logs := captureEnrollLog(t)

	wantStatus(t, call(t, m, http.MethodPost, "/api/device/open-url", openURLBody(fakeEnrollmentLink), nil), http.StatusOK)

	calls := fake.joined()
	if n := strings.Count(calls, relaySetArg); n != 1 {
		t.Errorf("the proxy was set %d times, want once; calls:\n%s", n, calls)
	}
	setAt := strings.Index(calls, relaySetArg)
	openAt := strings.Index(calls, fakeEnrollmentLink)
	if openAt < 0 {
		t.Fatalf("the link was not opened; calls:\n%s", calls)
	}
	if setAt < 0 || setAt > openAt {
		t.Errorf("the relay was turned on after the link was opened (proxy at %d, link at %d); calls:\n%s", setAt, openAt, calls)
	}
	if on, _ := deviceFlag(t, m, "d-run001"); !on {
		t.Errorf("the relay flag is off after the open, want it left on")
	}
	if running := h.running(); running != 1 {
		t.Errorf("%d relays running after the open, want 1", running)
	}
	out := logs.String()
	if !strings.Contains(out, "Turned on the IPv4 relay") {
		t.Errorf("the relay step was not logged; log:\n%s", out)
	}
	if strings.Contains(out, fakeOpenURLToken) || strings.Contains(out, "enterprise.google.com") {
		t.Errorf("the log holds the link or the token: %s", out)
	}
}

// TestOpenEnrollmentLinkLeavesOnRelayAlone: a device whose relay is already on
// gets no second proxy change, no relay start and no relay step. The link still
// opens.
func TestOpenEnrollmentLinkLeavesOnRelayAlone(t *testing.T) {
	m, fake, h := relayManager(t)
	m.mu.Lock()
	m.devices[0].IPv4Relay = true
	m.mu.Unlock()
	logs := captureEnrollLog(t)

	wantStatus(t, call(t, m, http.MethodPost, "/api/device/open-url", openURLBody(fakeEnrollmentLink), nil), http.StatusOK)

	calls := fake.joined()
	if strings.Contains(calls, "http_proxy") {
		t.Errorf("the proxy was set for a device with the relay already on; calls:\n%s", calls)
	}
	if h.last() != nil {
		t.Errorf("a relay was made for a device with the relay already on")
	}
	if !strings.Contains(calls, fakeEnrollmentLink) {
		t.Errorf("the link was not opened; calls:\n%s", calls)
	}
	if on, _ := deviceFlag(t, m, "d-run001"); !on {
		t.Errorf("the relay flag went off")
	}
	if out := logs.String(); strings.Contains(out, "IPv4 relay") {
		t.Errorf("a relay step was logged for a device with the relay on; log:\n%s", out)
	}
}

// TestOpenOtherURLLeavesRelayAlone: a URL that is not an enrollment link opens as
// before and does not touch the relay, even when the relay is off.
func TestOpenOtherURLLeavesRelayAlone(t *testing.T) {
	cases := []struct {
		name, url string
	}{
		{"plain https page", "https://example.com/a"},
		{"enrollment path on another host", "https://example.com/android/enroll?et=" + fakeOpenURLToken},
		{"enterprise host without a token", "https://enterprise.google.com/android/enroll"},
		{"enterprise host with an empty token", "https://enterprise.google.com/android/enroll?et="},
		{"enterprise link over http", "http://enterprise.google.com/android/enroll?et=" + fakeOpenURLToken},
		{"enterprise host on another path", "https://enterprise.google.com/other?et=" + fakeOpenURLToken},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, fake, h := relayManager(t)

			wantStatus(t, call(t, m, http.MethodPost, "/api/device/open-url", openURLBody(c.url), nil), http.StatusOK)

			if calls := fake.joined(); strings.Contains(calls, "http_proxy") {
				t.Errorf("the relay was touched for %q; calls:\n%s", c.url, calls)
			}
			if h.last() != nil {
				t.Errorf("a relay was made for %q", c.url)
			}
			if on, _ := deviceFlag(t, m, "d-run001"); on {
				t.Errorf("the relay flag turned on for %q", c.url)
			}
		})
	}
}

// TestOpenEnrollmentLinkOpensWhenRelayFails: when the relay cannot start, or the
// device refuses the proxy, the link still opens. The failure is logged without
// the link or the token, and the relay flag stays off.
func TestOpenEnrollmentLinkOpensWhenRelayFails(t *testing.T) {
	cases := []struct {
		name      string
		startErr  error
		failProxy bool
	}{
		{"relay cannot bind", errors.New("listen tcp 127.0.0.1:18899: address already in use"), false},
		{"device refuses the proxy", nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, fake, h := relayManager(t)
			h.startErr = c.startErr
			if c.failProxy {
				fake.reply = func(args []string) (string, error) {
					if strings.Contains(strings.Join(args, " "), "http_proxy") {
						return "", errors.New("adb: device refused the proxy")
					}
					return "Success\n", nil
				}
			}
			logs := captureEnrollLog(t)

			wantStatus(t, call(t, m, http.MethodPost, "/api/device/open-url", openURLBody(fakeEnrollmentLink), nil), http.StatusOK)

			if calls := fake.joined(); !strings.Contains(calls, fakeEnrollmentLink) {
				t.Errorf("the link was not opened after the relay failed; calls:\n%s", calls)
			}
			if on, _ := deviceFlag(t, m, "d-run001"); on {
				t.Errorf("the relay flag is on after a failed turn-on, want off")
			}
			out := logs.String()
			if !strings.Contains(out, "Could not turn on the IPv4 relay") {
				t.Errorf("the failure was not logged; log:\n%s", out)
			}
			if strings.Contains(out, fakeOpenURLToken) || strings.Contains(out, "enterprise.google.com") {
				t.Errorf("the log holds the link or the token: %s", out)
			}
		})
	}
}
