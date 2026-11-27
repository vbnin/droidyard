package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The agent API (/api/agent/*) is for AI agents. It is separate from the
// dashboard: the dashboard guard lets these paths through (authGuard), and
// agentHandler checks the agent token itself. The dashboard token, the control
// key and session cookies are never accepted here.

// agentPathPrefix is the prefix of every agent route.
const agentPathPrefix = "/api/agent/"

const (
	agentExecTimeoutDefaultSec = 120
	agentExecTimeoutMaxSec     = 1800
	agentOutputMaxBytes        = 1 << 20
	agentDefaultLeaseCapMin    = 60
)

// agentPrincipal is the agent that made a request. Name is the name of its
// token (shown to people). ID is the first 16 hex characters of the token's
// stored hash: it stays the same for that token only, so a new token that
// reuses a revoked name does not inherit the old leases.
type agentPrincipal struct {
	Name string
	ID   string
}

// agentOwnerID is the principal ID of a stored token hash ("" for an empty hash).
func agentOwnerID(hash string) string {
	if len(hash) < 16 {
		return ""
	}
	return hash[:16]
}

// owns reports whether d is leased to this agent. A lease with no OwnerID (data
// saved before the field existed) matches nothing.
func (p agentPrincipal) owns(d Device) bool {
	return d.Lease != nil && p.ID != "" && d.Lease.OwnerID == p.ID
}

// maxAgentInFlight is how many exec, screenshot, logcat and wait requests one
// token may have running at once. More get 429.
const maxAgentInFlight = 4

// agentAcquire takes one in-flight slot of the token. When the token already has
// maxAgentInFlight requests running it answers 429 and returns false. The
// returned release must be called (defer) when the request is done.
func (m *Manager) agentAcquire(w http.ResponseWriter, p agentPrincipal) (func(), bool) {
	m.agentFlightMu.Lock()
	if m.agentFlight == nil {
		m.agentFlight = map[string]int{}
	}
	if m.agentFlight[p.ID] >= maxAgentInFlight {
		m.agentFlightMu.Unlock()
		w.Header().Set("Retry-After", "1")
		agentErr(w, http.StatusTooManyRequests, "capacity", "too many requests in flight for this token")
		return nil, false
	}
	m.agentFlight[p.ID]++
	m.agentFlightMu.Unlock()
	return func() {
		m.agentFlightMu.Lock()
		defer m.agentFlightMu.Unlock()
		if m.agentFlight[p.ID]--; m.agentFlight[p.ID] <= 0 {
			delete(m.agentFlight, p.ID)
		}
	}, true
}

// agentThrottleKey is the login-lockout key for failed agent tokens from ip. It
// has its own prefix, so agent failures and dashboard logins from one address
// never share a counter. failKey returns a string that is not an IP unchanged,
// so the prefix survives. Loopback is exempt, as for the dashboard: it returns
// false and the caller counts nothing.
func agentThrottleKey(ip string) (string, bool) {
	if parsed := net.ParseIP(ip); parsed != nil && parsed.IsLoopback() {
		return "", false
	}
	return "agent:" + failKey(ip), true
}

// agentErr writes an agent error: {"error": "...", "code": "..."}. The code is
// one of the values listed in docs/dev/plans/2026-11-25-mcp.md.
func agentErr(w http.ResponseWriter, status int, code, format string, args ...any) {
	writeJSON(w, status, map[string]string{
		"error": fmt.Sprintf(format, args...),
		"code":  code,
	})
}

// bearerValue returns the token of an "Authorization: Bearer <token>" header.
// The scheme is case-insensitive. It returns "" when the header is missing or
// has another scheme.
func bearerValue(r *http.Request) string {
	scheme, value, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(value)
}

// agentHandler wraps an agent route. Order of checks:
//  1. the per-IP failure throttle for agent tokens (429 when locked). It has its
//     own counter, separate from dashboard login,
//  2. a valid agent token (401 otherwise; a failure counts toward the lockout),
//  3. agent access switched on in Configuration (403 otherwise).
//
// Every agent answer is no-store.
func (m *Manager) agentHandler(h func(w http.ResponseWriter, r *http.Request, p agentPrincipal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		key, counted := agentThrottleKey(remoteIP(r))
		if counted {
			if wait, ok := m.authSt.beginLogin(key); !ok {
				secs := int(wait/time.Second) + 1
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				agentErr(w, http.StatusTooManyRequests, "unauthorized", "too many failed attempts: try again in %d seconds", secs)
				return
			}
		}
		tok, ok := m.findAgentToken(bearerValue(r))
		if !ok {
			agentErr(w, http.StatusUnauthorized, "unauthorized", "invalid or missing agent token")
			return
		}
		if counted {
			m.authSt.clearLogin(key)
		}
		m.mu.Lock()
		enabled := m.cfg.AgentEnabled
		m.mu.Unlock()
		if !enabled {
			agentErr(w, http.StatusForbidden, "agent_api_disabled", "agent access is switched off in Configuration")
			return
		}
		h(w, r, agentPrincipal{Name: tok.Name, ID: agentOwnerID(tok.Hash)})
	}
}

// agentTemplateView is one configured template an agent may create devices from.
type agentTemplateView struct {
	Name       string `json:"name"`
	Image      string `json:"image"`
	ImageLabel string `json:"imageLabel"`
	RAMMB      int    `json:"ramMB"`
	DiskGB     int    `json:"diskGB"`
	State      string `json:"state"`
}

// agentLimits are the limits an agent works within.
type agentLimits struct {
	MaxLeaseMinutes       int `json:"maxLeaseMinutes"`
	DefaultLeaseMinutes   int `json:"defaultLeaseMinutes"`
	MaxRunning            int `json:"maxRunning"`
	FreeSlots             int `json:"freeSlots"`
	ExecTimeoutDefaultSec int `json:"execTimeoutDefaultSec"`
	ExecTimeoutMaxSec     int `json:"execTimeoutMaxSec"`
	OutputMaxBytes        int `json:"outputMaxBytes"`
}

// handleAgentInfo serves GET /api/agent/info: who the agent is, the templates
// it may use (configured names that still exist as devices), and the limits.
func (m *Manager) handleAgentInfo(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	m.mu.Lock()
	cfg := m.cfg
	templates := []agentTemplateView{}
	active := 0
	for _, d := range m.devices {
		switch d.State {
		case DeviceStarting, DeviceRunning, DeviceStopping:
			active++
		}
	}
	for _, name := range cfg.AgentTemplates {
		for _, d := range m.devices {
			// A leased device is a clone, never a template (keepExistingTemplates).
			if !strings.EqualFold(d.Name, name) || d.Lease != nil {
				continue
			}
			templates = append(templates, agentTemplateView{
				Name:       d.Name,
				Image:      d.Image,
				ImageLabel: agentImageLabel(d.Image),
				RAMMB:      d.RAMMB,
				DiskGB:     d.DiskGB,
				State:      string(d.State),
			})
			break
		}
	}
	m.mu.Unlock()

	limits := agentLimits{
		MaxLeaseMinutes:       cfg.AgentMaxLeaseMin,
		DefaultLeaseMinutes:   min(agentDefaultLeaseCapMin, cfg.AgentMaxLeaseMin),
		MaxRunning:            cfg.MaxRunning,
		FreeSlots:             max(cfg.MaxRunning-active, 0),
		ExecTimeoutDefaultSec: agentExecTimeoutDefaultSec,
		ExecTimeoutMaxSec:     agentExecTimeoutMaxSec,
		OutputMaxBytes:        agentOutputMaxBytes,
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"you":       p.Name,
		"templates": templates,
		"limits":    limits,
		"guide":     "/api/agent/guide",
		"openapi":   "/api/agent/openapi.json",
	})
}

// handleAgentGuide serves GET /api/agent/guide: the plain-words guide for agents.
func handleAgentGuide(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = io.WriteString(w, agentGuide)
}

// handleAgentOpenAPI serves GET /api/agent/openapi.json.
func handleAgentOpenAPI(w http.ResponseWriter, r *http.Request, p agentPrincipal) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(agentOpenAPI())
}

// agentImageLabel names a system image the way the dashboard does, for example
// "Android 15 (API 35), Google Play". An id it cannot read is returned unchanged.
func agentImageLabel(id string) string {
	parts := strings.Split(id, ";")
	if len(parts) != 4 || !strings.HasPrefix(parts[1], "android-") {
		return id
	}
	api, err := strconv.Atoi(strings.TrimPrefix(parts[1], "android-"))
	if err != nil {
		return id
	}
	apiText := "API " + strconv.Itoa(api)
	if v := androidVersion(api); v != "" {
		apiText = "Android " + v + " (" + apiText + ")"
	}
	return apiText + ", " + variantLabel(parts[2])
}
