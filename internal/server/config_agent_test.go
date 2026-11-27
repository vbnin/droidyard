package server

import (
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// agentConfigJSON is the agent part of GET /api/config, read as raw JSON.
func agentConfigJSON(t *testing.T, m *Manager) map[string]any {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/config", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var raw map[string]any
	decode(t, rec, &raw)
	return raw
}

func TestAgentConfigDefaultsOnFreshServer(t *testing.T) {
	m, _ := newTestServer(t)
	raw := agentConfigJSON(t, m)
	if raw["agentEnabled"] != false {
		t.Errorf("agentEnabled: got %v, want false", raw["agentEnabled"])
	}
	if raw["agentMaxLeaseMin"] != float64(60) {
		t.Errorf("agentMaxLeaseMin: got %v, want 60", raw["agentMaxLeaseMin"])
	}
	v, ok := raw["agentTemplates"].([]any)
	if !ok || len(v) != 0 {
		t.Errorf("agentTemplates: got %#v, want an empty JSON array", raw["agentTemplates"])
	}
}

func TestAgentConfigSetAndReadBack(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "pixel-a")
	createViaAPI(t, m, "pixel-b")
	body := `{"agentEnabled":true,"agentMaxLeaseMin":120,"agentTemplates":["pixel-a","pixel-b"]}`
	rec := call(t, m, http.MethodPost, "/api/config", body, nil)
	wantStatus(t, rec, http.StatusOK)

	check := func(raw map[string]any, where string) {
		t.Helper()
		if raw["agentEnabled"] != true {
			t.Errorf("%s agentEnabled: got %v", where, raw["agentEnabled"])
		}
		if raw["agentMaxLeaseMin"] != float64(120) {
			t.Errorf("%s agentMaxLeaseMin: got %v", where, raw["agentMaxLeaseMin"])
		}
		got, _ := raw["agentTemplates"].([]any)
		if len(got) != 2 || got[0] != "pixel-a" || got[1] != "pixel-b" {
			t.Errorf("%s agentTemplates: got %v", where, raw["agentTemplates"])
		}
	}
	var fromPost map[string]any
	decode(t, rec, &fromPost)
	check(fromPost, "POST response")
	check(agentConfigJSON(t, m), "GET")

	reloaded, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.cfg.AgentEnabled || reloaded.cfg.AgentMaxLeaseMin != 120 ||
		strings.Join(reloaded.cfg.AgentTemplates, ",") != "pixel-a,pixel-b" {
		t.Errorf("saved agent config: %+v", reloaded.cfg)
	}
}

func TestAgentLeaseBounds(t *testing.T) {
	cases := map[string]struct {
		body string
		want int
	}{
		"4 is too small":      {`{"agentMaxLeaseMin":4}`, http.StatusBadRequest},
		"1441 is too large":   {`{"agentMaxLeaseMin":1441}`, http.StatusBadRequest},
		"zero is too small":   {`{"agentMaxLeaseMin":0}`, http.StatusBadRequest},
		"5 is the lower edge": {`{"agentMaxLeaseMin":5}`, http.StatusOK},
		"1440 is the upper":   {`{"agentMaxLeaseMin":1440}`, http.StatusOK},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m, _ := newTestServer(t)
			before := m.cfg
			rec := call(t, m, http.MethodPost, "/api/config", tc.body, nil)
			wantStatus(t, rec, tc.want)
			if tc.want == http.StatusBadRequest {
				var e map[string]string
				decode(t, rec, &e)
				if !strings.Contains(e["error"], "agentMaxLeaseMin") {
					t.Errorf("error %q does not name agentMaxLeaseMin", e["error"])
				}
				if m.cfg.AgentMaxLeaseMin != before.AgentMaxLeaseMin {
					t.Errorf("lease changed on a rejected request: %d", m.cfg.AgentMaxLeaseMin)
				}
			}
		})
	}
}

func TestAgentTemplatesLimitAndNames(t *testing.T) {
	m, _ := newTestServer(t)

	names := make([]string, 21)
	for i := range names {
		names[i] = fmt.Sprintf("tpl-%d", i)
	}
	rec := call(t, m, http.MethodPost, "/api/config", `{"agentTemplates":`+jsonList(names)+`}`, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	var e map[string]string
	decode(t, rec, &e)
	if !strings.Contains(e["error"], "agentTemplates") {
		t.Errorf("error %q does not name agentTemplates", e["error"])
	}

	// Twenty names is allowed. None of them is a device, so all are dropped.
	rec = call(t, m, http.MethodPost, "/api/config", `{"agentTemplates":`+jsonList(names[:20])+`}`, nil)
	wantStatus(t, rec, http.StatusOK)
	if got := agentConfigJSON(t, m)["agentTemplates"]; fmt.Sprint(got) != "[]" {
		t.Errorf("agentTemplates for missing devices: got %v, want []", got)
	}

	for name, body := range map[string]string{
		"space inside": `{"agentTemplates":["bad name"]}`,
		"punctuation":  `{"agentTemplates":["pixel!"]}`,
		"too long":     `{"agentTemplates":["` + strings.Repeat("x", 41) + `"]}`,
		"empty name":   `{"agentTemplates":[""]}`,
	} {
		t.Run(name, func(t *testing.T) {
			before := m.cfg
			rec := call(t, m, http.MethodPost, "/api/config", body, nil)
			wantStatus(t, rec, http.StatusBadRequest)
			var e map[string]string
			decode(t, rec, &e)
			if !strings.Contains(e["error"], "agentTemplates") {
				t.Errorf("error %q does not name agentTemplates", e["error"])
			}
			if !reflect.DeepEqual(m.cfg, before) {
				t.Errorf("config changed on a rejected request")
			}
		})
	}
}

func TestAgentTemplatesDropUnknownAndKeepExisting(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "pixel-a")
	// "ghost" names no device and is dropped. "Pixel-A" repeats pixel-a in
	// another letter case, so it is kept once, as typed.
	body := `{"agentTemplates":["pixel-a","ghost"," Pixel-A "]}`
	rec := call(t, m, http.MethodPost, "/api/config", body, nil)
	wantStatus(t, rec, http.StatusOK)
	var c Config
	decode(t, rec, &c)
	if len(c.AgentTemplates) != 1 || c.AgentTemplates[0] != "pixel-a" {
		t.Errorf("agentTemplates: got %q, want [pixel-a]", c.AgentTemplates)
	}
}

func TestAgentTemplatesKeptWhenNotSent(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "pixel-a")
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"agentTemplates":["pixel-a"]}`, nil), http.StatusOK)
	// Without the field the list keeps its value. An empty list clears it.
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"paused":false}`, nil), http.StatusOK)
	if len(m.cfg.AgentTemplates) != 1 {
		t.Errorf("list lost without being sent: %v", m.cfg.AgentTemplates)
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"agentTemplates":[]}`, nil), http.StatusOK)
	raw := agentConfigJSON(t, m)
	if got, ok := raw["agentTemplates"].([]any); !ok || len(got) != 0 {
		t.Errorf("cleared list: got %#v, want []", raw["agentTemplates"])
	}
}

func TestAgentConfigOldStateFileLoadsDefaults(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName), `{"config":{"maxRunning":3},"devices":[]}`)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m.cfg.AgentEnabled || m.cfg.AgentMaxLeaseMin != 60 || m.cfg.AgentTemplates == nil || len(m.cfg.AgentTemplates) != 0 {
		t.Errorf("agent defaults: %+v", m.cfg)
	}
	raw := agentConfigJSON(t, m)
	if got, ok := raw["agentTemplates"].([]any); !ok || len(got) != 0 {
		t.Errorf("agentTemplates in JSON: got %#v, want []", raw["agentTemplates"])
	}
}

func TestAgentConfigStoredValuesAreRepairedOnLoad(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName),
		`{"config":{"agentEnabled":true,"agentMaxLeaseMin":2,"agentTemplates":["ok-name","bad name","ok-name","ghost!"]}}`)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if !m.cfg.AgentEnabled || m.cfg.AgentMaxLeaseMin != minAgentLeaseMin {
		t.Errorf("not repaired: enabled %v, lease %d", m.cfg.AgentEnabled, m.cfg.AgentMaxLeaseMin)
	}
	if strings.Join(m.cfg.AgentTemplates, ",") != "ok-name" {
		t.Errorf("templates: got %q, want [ok-name]", m.cfg.AgentTemplates)
	}
}

// jsonList renders names as a JSON array of strings.
func jsonList(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return "[" + strings.Join(quoted, ",") + "]"
}
