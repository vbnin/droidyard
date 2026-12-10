package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// updateCfgJSON returns the disableUpdateCheck field of GET /api/config.
func updateCfgJSON(t *testing.T, m *Manager) any {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/config", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var raw map[string]any
	decode(t, rec, &raw)
	v, ok := raw["disableUpdateCheck"]
	if !ok {
		t.Fatalf("GET /api/config has no disableUpdateCheck: %v", raw)
	}
	return v
}

// savedUpdateCfg reads disableUpdateCheck from the state file on disk.
func savedUpdateCfg(t *testing.T, root string) bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, stateFileName))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Config struct {
			DisableUpdateCheck bool `json:"disableUpdateCheck"`
		} `json:"config"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p.Config.DisableUpdateCheck
}

func TestUpdateCfgRoundTrip(t *testing.T) {
	m := newTestManager(t)
	if got := updateCfgJSON(t, m); got != false {
		t.Errorf("fresh server: disableUpdateCheck = %v, want false", got)
	}

	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"disableUpdateCheck":true}`, nil), http.StatusOK)
	if got := updateCfgJSON(t, m); got != true {
		t.Errorf("after true: GET returned %v", got)
	}
	if !m.cfg.DisableUpdateCheck {
		t.Error("after true: in-memory config is false")
	}
	if !savedUpdateCfg(t, m.root) {
		t.Error("after true: state file does not hold true")
	}

	wantStatus(t, call(t, m, http.MethodPost, "/api/config", `{"disableUpdateCheck":false}`, nil), http.StatusOK)
	if got := updateCfgJSON(t, m); got != false {
		t.Errorf("after false: GET returned %v", got)
	}
	if savedUpdateCfg(t, m.root) {
		t.Error("after false: state file still holds true")
	}
}

func TestUpdateCfgOldStateFileLoadsFalse(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, stateFileName), `{"config":{"maxRunning":3},"devices":[]}`)
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if m.cfg.DisableUpdateCheck {
		t.Error("old state file: DisableUpdateCheck is true, want false")
	}
	if got := updateCfgJSON(t, m); got != false {
		t.Errorf("old state file: GET returned %v, want false", got)
	}
}
