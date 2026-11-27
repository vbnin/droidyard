package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"droidyard/internal/auth"
)

// enableAgents switches agent access on (or off) and sets the template names,
// straight in the manager's config, so the test does not depend on devices.
func enableAgents(t *testing.T, m *Manager, enabled bool, templates ...string) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg.AgentEnabled = enabled
	m.cfg.AgentMaxLeaseMin = 120
	m.cfg.AgentTemplates = append([]string{}, templates...)
}

// addAgentDevice appends a device to the manager without starting anything.
func addAgentDevice(t *testing.T, m *Manager, name string, state DeviceState) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.devices = append(m.devices, Device{Name: name, Image: testImage, RAMMB: 2048, DiskGB: 6, State: state})
}

// agentGet sends a GET to an agent route from peer, with an optional bearer token.
func agentGet(t *testing.T, m *Manager, peer, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	var headers map[string]string
	if token != "" {
		headers = bearer(token)
	}
	return callFrom(t, m, peer, http.MethodGet, path, "", headers)
}

// wantAgentError checks the status and the agent error code of a response.
func wantAgentError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	wantStatus(t, rec, status)
	var out struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	decode(t, rec, &out)
	if out.Code != code || out.Error == "" {
		t.Errorf("error body %q: code %q, want %q", rec.Body.String(), out.Code, code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

func TestAgentRoutesNeedAnAgentToken(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)

	// Each call comes from its own address, so the failure throttle stays out of it.
	wantAgentError(t, agentGet(t, m, "198.51.100.1:40000", "/api/agent/info", ""), http.StatusUnauthorized, "unauthorized")
	wantAgentError(t, agentGet(t, m, "198.51.100.2:40000", "/api/agent/info", "da_nope"), http.StatusUnauthorized, "unauthorized")
	// The dashboard token is not an agent token, even though it is a Bearer value.
	wantAgentError(t, agentGet(t, m, "198.51.100.3:40000", "/api/agent/info", dash), http.StatusUnauthorized, "unauthorized")
	// A session cookie or the control key do not open the agent API either.
	rec := callFrom(t, m, "198.51.100.4:40000", http.MethodGet, "/api/agent/guide", "", map[string]string{"Cookie": sessionCookie + "=nope"})
	wantAgentError(t, rec, http.StatusUnauthorized, "unauthorized")
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("security headers missing on an agent answer")
	}

	// The real token gets past the token check (and then the enabled check).
	wantStatus(t, agentGet(t, m, "198.51.100.5:40000", "/api/agent/info", token), http.StatusOK)
}

func TestAgentTokenDoesNotOpenTheDashboard(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)

	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/devices", "", bearer(token)), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/info", "", bearer(token)), http.StatusUnauthorized)
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/agent-tokens", "", bearer(token)), http.StatusUnauthorized)
	// The dashboard token still opens the dashboard.
	wantStatus(t, callFrom(t, m, remoteHost, http.MethodGet, "/api/devices", "", bearer(dash)), http.StatusOK)
}

func TestAgentRoutesWorkWithoutADashboardToken(t *testing.T) {
	m := newTestManager(t)
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/agent-tokens", `{"name":"open"}`, nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Token string `json:"token"`
	}
	decode(t, rec, &out)
	enableAgents(t, m, true)
	wantStatus(t, agentGet(t, m, remoteHost, "/api/agent/info", out.Token), http.StatusOK)
}

func TestAgentAccessOffGivesForbidden(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	// Default: switched off.
	wantAgentError(t, agentGet(t, m, "198.51.100.10:40000", "/api/agent/info", token), http.StatusForbidden, "agent_api_disabled")
	wantAgentError(t, agentGet(t, m, "198.51.100.11:40000", "/api/agent/guide", token), http.StatusForbidden, "agent_api_disabled")
	// The token check comes first: a bad token gets 401 even when access is off.
	wantAgentError(t, agentGet(t, m, "198.51.100.12:40000", "/api/agent/info", "da_nope"), http.StatusUnauthorized, "unauthorized")
}

func TestAgentInfoListsTemplatesAndLimits(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	addAgentDevice(t, m, "pixel-a", DeviceStopped)
	addAgentDevice(t, m, "pixel-b", DeviceRunning)
	addAgentDevice(t, m, "other", DeviceStopped) // not a template
	enableAgents(t, m, true, "pixel-a", "gone", "pixel-b")
	m.mu.Lock()
	m.cfg.MaxRunning = 3
	m.mu.Unlock()

	rec := agentGet(t, m, remoteHost, "/api/agent/info", token)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	var out struct {
		You       string              `json:"you"`
		Templates []agentTemplateView `json:"templates"`
		Limits    agentLimits         `json:"limits"`
		Guide     string              `json:"guide"`
		OpenAPI   string              `json:"openapi"`
	}
	decode(t, rec, &out)
	if out.You != "bot" {
		t.Errorf("you = %q, want bot", out.You)
	}
	// "gone" matches no device and is omitted; config order is kept.
	if len(out.Templates) != 2 || out.Templates[0].Name != "pixel-a" || out.Templates[1].Name != "pixel-b" {
		t.Fatalf("templates = %+v, want pixel-a and pixel-b", out.Templates)
	}
	a := out.Templates[0]
	if a.Image != testImage || a.RAMMB != 2048 || a.DiskGB != 6 || a.State != "stopped" {
		t.Errorf("template pixel-a = %+v", a)
	}
	if a.ImageLabel != agentImageLabel(testImage) || !strings.Contains(a.ImageLabel, "API 35") {
		t.Errorf("imageLabel = %q", a.ImageLabel)
	}
	want := agentLimits{
		MaxLeaseMinutes: 120, DefaultLeaseMinutes: 60, MaxRunning: 3, FreeSlots: 2,
		ExecTimeoutDefaultSec: 120, ExecTimeoutMaxSec: 1800, OutputMaxBytes: 1048576,
	}
	if out.Limits != want {
		t.Errorf("limits = %+v, want %+v", out.Limits, want)
	}
	if out.Guide != "/api/agent/guide" || out.OpenAPI != "/api/agent/openapi.json" {
		t.Errorf("guide %q, openapi %q", out.Guide, out.OpenAPI)
	}

	// Starting, running and stopping devices all use a slot; freeSlots never goes below 0.
	addAgentDevice(t, m, "busy", DeviceStarting)
	addAgentDevice(t, m, "stopping", DeviceStopping)
	rec = agentGet(t, m, remoteHost, "/api/agent/info", token)
	wantStatus(t, rec, http.StatusOK)
	decode(t, rec, &out)
	if out.Limits.FreeSlots != 0 {
		t.Errorf("freeSlots with 4 active of 3 = %d, want 0", out.Limits.FreeSlots)
	}
}

func TestAgentInfoTemplatesIsAnEmptyListNotNull(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)
	rec := agentGet(t, m, remoteHost, "/api/agent/info", token)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"templates":[]`) {
		t.Errorf("templates is not []: %s", rec.Body.String())
	}
}

func TestAgentGuideIsMarkdown(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)
	rec := agentGet(t, m, remoteHost, "/api/agent/guide", token)
	wantStatus(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Errorf("Content-Type = %q", ct)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := rec.Body.String()
	for _, want := range []string{"# DroidYard agent guide", "adb shell", "agent_api_disabled"} {
		if !strings.Contains(body, want) {
			t.Errorf("guide lacks %q", want)
		}
	}
}

func TestAgentOpenAPIParses(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)
	rec := agentGet(t, m, remoteHost, "/api/agent/openapi.json", token)
	wantStatus(t, rec, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var doc struct {
		OpenAPI string                     `json:"openapi"`
		Paths   map[string]json.RawMessage `json:"paths"`
		Comp    struct {
			Security map[string]struct {
				Type   string `json:"type"`
				Scheme string `json:"scheme"`
			} `json:"securitySchemes"`
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	decode(t, rec, &doc)
	for _, p := range []string{"/api/agent/info", "/api/agent/guide", "/api/agent/openapi.json"} {
		if _, ok := doc.Paths[p]; !ok {
			t.Errorf("openapi lacks path %s", p)
		}
	}
	if doc.OpenAPI == "" {
		t.Error("openapi version field is empty")
	}
	if s := doc.Comp.Security["agentToken"]; s.Type != "http" || s.Scheme != "bearer" {
		t.Errorf("security scheme = %+v", s)
	}
	if _, ok := doc.Comp.Schemas["Error"]; !ok {
		t.Error("openapi lacks the Error schema")
	}
}

func TestAgentTokenFailuresAreThrottled(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)
	const peer = "192.0.2.10:40000" // remoteHost: a documentation address, never loopback

	// Wrong tokens: the fifth one locks the address, so the sixth gets 429.
	for i := 1; i <= 5; i++ {
		wantAgentError(t, agentGet(t, m, peer, "/api/agent/info", "da_wrong"), http.StatusUnauthorized, "unauthorized")
	}
	rec := agentGet(t, m, peer, "/api/agent/info", "da_wrong")
	wantAgentError(t, rec, http.StatusTooManyRequests, "unauthorized")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 has no Retry-After")
	}
	// Even the good token is refused while the lockout lasts.
	wantAgentError(t, agentGet(t, m, peer, "/api/agent/info", token), http.StatusTooManyRequests, "unauthorized")

	// Another address is not affected.
	wantStatus(t, agentGet(t, m, "192.0.2.11:40000", "/api/agent/info", token), http.StatusOK)

	// The lockout is in memory and time-based: let it run out (the window and
	// lockout are fixed constants, so the test moves the lock's end instead).
	m.authSt.mu.Lock()
	agentKey, _ := agentThrottleKey("192.0.2.10")
	m.authSt.fails[agentKey].until = time.Now().Add(-time.Second)
	m.authSt.mu.Unlock()
	wantStatus(t, agentGet(t, m, peer, "/api/agent/info", token), http.StatusOK)
}

func TestAgentGoodTokenClearsTheFailures(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)
	const peer = "192.0.2.20:40000"
	for i := 1; i <= 4; i++ {
		wantAgentError(t, agentGet(t, m, peer, "/api/agent/info", "da_wrong"), http.StatusUnauthorized, "unauthorized")
	}
	wantStatus(t, agentGet(t, m, peer, "/api/agent/info", token), http.StatusOK)
	// Four more wrong tokens are still short of the limit, because the good one cleared the count.
	for i := 1; i <= 4; i++ {
		wantAgentError(t, agentGet(t, m, peer, "/api/agent/info", "da_wrong"), http.StatusUnauthorized, "unauthorized")
	}
	wantStatus(t, agentGet(t, m, peer, "/api/agent/info", token), http.StatusOK)
}

func TestDamagedAgentTokensFileIsQuarantined(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, auth.AgentFileName)
	damaged := filepath.Join(root, auth.AgentFileName+".damaged")

	// A parse error moves the file aside.
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, loadErr := auth.LoadAgentTokens(root)
	if loadErr == nil {
		t.Fatal("LoadAgentTokens accepted a damaged file")
	}
	got, err := quarantineDamagedAgentTokens(root, loadErr)
	if err != nil || got != damaged {
		t.Fatalf("quarantine = %q, %v; want %q", got, err, damaged)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the damaged file is still in place: %v", err)
	}
	if b, err := os.ReadFile(damaged); err != nil || string(b) != "{not json" {
		t.Errorf("moved file = %q, %v", b, err)
	}

	// An older .damaged file is replaced by the new one.
	if err := os.WriteFile(path, []byte("[1,2"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, loadErr = auth.LoadAgentTokens(root)
	if _, err := quarantineDamagedAgentTokens(root, loadErr); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(damaged); string(b) != "[1,2" {
		t.Errorf("old .damaged file kept: %q", b)
	}

	// No error, nothing to do.
	if got, err := quarantineDamagedAgentTokens(root, nil); got != "" || err != nil {
		t.Errorf("nil error: %q, %v", got, err)
	}

	// A file that cannot be read is not a damaged file: it stays where it is.
	if err := os.Remove(damaged); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, loadErr = auth.LoadAgentTokens(root)
	if loadErr == nil {
		t.Fatal("LoadAgentTokens accepted a directory")
	}
	if got, err := quarantineDamagedAgentTokens(root, loadErr); got != "" || err != nil {
		t.Errorf("unreadable file: %q, %v; want nothing moved", got, err)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		t.Errorf("unreadable entry was moved: %v", err)
	}
}

// Failed agent tokens from an address do not lock the dashboard login from it.
func TestAgentFailuresDoNotLockDashboardLogin(t *testing.T) {
	m, _ := newProtected(t)
	enableAgents(t, m, true)
	const peer = "192.0.2.40:40000"
	for i := 1; i <= 5; i++ {
		wantAgentError(t, agentGet(t, m, peer, "/api/agent/info", "da_wrong"), http.StatusUnauthorized, "unauthorized")
	}
	wantAgentError(t, agentGet(t, m, peer, "/api/agent/info", "da_wrong"), http.StatusTooManyRequests, "unauthorized")
	if _, ok := m.authSt.beginLogin("192.0.2.40"); !ok {
		t.Error("dashboard login from the same address is locked by agent failures")
	}
}

// A good agent call does not reset the dashboard login count of its address.
func TestAgentSuccessDoesNotResetDashboardLoginCount(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "bot")
	enableAgents(t, m, true)
	const ip = "192.0.2.41"
	for i := 0; i < 4; i++ {
		if _, ok := m.authSt.beginLogin(ip); !ok {
			t.Fatalf("dashboard attempt %d locked", i+1)
		}
	}
	wantStatus(t, agentGet(t, m, ip+":40000", "/api/agent/info", token), http.StatusOK)
	m.authSt.mu.Lock()
	f := m.authSt.fails[failKey(ip)]
	m.authSt.mu.Unlock()
	if f == nil || f.count != 4 {
		t.Errorf("dashboard count after a good agent call is %+v, want 4 kept", f)
	}
}
