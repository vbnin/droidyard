package server

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"droidyard/internal/auth"
)

// agentCall sends a request through the dashboard guard with the dashboard token.
func agentCall(t *testing.T, m *Manager, dash, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return callFrom(t, m, remoteHost, method, path, body, bearer(dash))
}

// createAgentToken creates a token through the route and returns the plain token.
func createAgentToken(t *testing.T, m *Manager, dash, name string) string {
	t.Helper()
	rec := agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens", `{"name":"`+name+`"}`)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Name      string    `json:"name"`
		Token     string    `json:"token"`
		CreatedAt time.Time `json:"createdAt"`
	}
	decode(t, rec, &out)
	if out.Name != name || !strings.HasPrefix(out.Token, "da_") || out.CreatedAt.IsZero() {
		t.Fatalf("create answer %+v", out)
	}
	return out.Token
}

// listedNames returns the names in GET /api/agent-tokens.
func listedNames(t *testing.T, m *Manager, dash string) []string {
	t.Helper()
	rec := agentCall(t, m, dash, http.MethodGet, "/api/agent-tokens", "")
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Tokens []struct {
			Name string `json:"name"`
		} `json:"tokens"`
	}
	decode(t, rec, &out)
	names := []string{}
	for _, tk := range out.Tokens {
		names = append(names, tk.Name)
	}
	return names
}

func TestAgentTokenRoundTrip(t *testing.T) {
	var logs bytes.Buffer
	prevLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prevLog)

	m, dash := newProtected(t)
	rec := agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens", `{"name":"ci-bot"}`)
	wantStatus(t, rec, http.StatusOK)
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("create Cache-Control = %q, want no-store", cc)
	}
	var created struct {
		Token string `json:"token"`
	}
	decode(t, rec, &created)
	token := created.Token

	rec = agentCall(t, m, dash, http.MethodGet, "/api/agent-tokens", "")
	wantStatus(t, rec, http.StatusOK)
	body := rec.Body.String()
	if strings.Contains(body, token) || strings.Contains(body, auth.Hash(token)) {
		t.Errorf("list leaks the token or its hash: %s", body)
	}
	if strings.Contains(body, `"hash"`) {
		t.Errorf("list has a hash key: %s", body)
	}
	var listed struct {
		Tokens []map[string]any `json:"tokens"`
	}
	decode(t, rec, &listed)
	if len(listed.Tokens) != 1 {
		t.Fatalf("list has %d tokens, want 1: %s", len(listed.Tokens), body)
	}
	entry := listed.Tokens[0]
	if entry["name"] != "ci-bot" || entry["lastUsed"] != "" || entry["createdAt"] == nil {
		t.Errorf("list entry = %v, want name ci-bot, lastUsed empty, createdAt set", entry)
	}
	if len(entry) != 3 {
		t.Errorf("list entry has keys %v, want exactly name, createdAt, lastUsed", entry)
	}

	rec = agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"ci-bot"}`)
	wantStatus(t, rec, http.StatusOK)
	if got := rec.Body.String(); strings.TrimSpace(got) != `{"revoked":true}` {
		t.Errorf("revoke answer = %s", got)
	}
	rec = agentCall(t, m, dash, http.MethodGet, "/api/agent-tokens", "")
	if !strings.Contains(rec.Body.String(), `"tokens":[]`) {
		t.Errorf("after revoke list = %s, want an empty array", rec.Body.String())
	}
	wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"ci-bot"}`), http.StatusNotFound)

	if strings.Contains(logs.String(), token) {
		t.Errorf("the log holds the token: %s", logs.String())
	}
}

func TestAgentTokenLastUsedIsRecorded(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "reader")
	if _, ok := m.findAgentToken(token); !ok {
		t.Fatal("findAgentToken did not accept the token")
	}
	rec := agentCall(t, m, dash, http.MethodGet, "/api/agent-tokens", "")
	if strings.Contains(rec.Body.String(), `"lastUsed":""`) {
		t.Errorf("lastUsed still empty after a use: %s", rec.Body.String())
	}
	// A token made again under the same name starts with no use recorded.
	wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"reader"}`), http.StatusOK)
	createAgentToken(t, m, dash, "reader")
	rec = agentCall(t, m, dash, http.MethodGet, "/api/agent-tokens", "")
	if !strings.Contains(rec.Body.String(), `"lastUsed":""`) {
		t.Errorf("a new token inherited lastUsed: %s", rec.Body.String())
	}
}

func TestAgentTokenPersistsAcrossManagers(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "persisted")

	// The file holds the hash, never the token.
	data, err := os.ReadFile(filepath.Join(m.root, auth.AgentFileName))
	if err != nil {
		t.Fatalf("read %s: %v", auth.AgentFileName, err)
	}
	if strings.Contains(string(data), token) || !strings.Contains(string(data), auth.Hash(token)) {
		t.Errorf("%s does not hold exactly the hash: %s", auth.AgentFileName, data)
	}

	m2, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatalf("New on the same root: %v", err)
	}
	tok, ok := m2.findAgentToken(token)
	if !ok || tok.Name != "persisted" {
		t.Fatalf("second manager: findAgentToken = %+v, %v", tok, ok)
	}
	if got := listedNames(t, m2, dash); len(got) != 1 || got[0] != "persisted" {
		t.Errorf("second manager lists %v, want [persisted]", got)
	}
}

func TestAgentTokenDuplicateNameIsRefused(t *testing.T) {
	m, dash := newProtected(t)
	createAgentToken(t, m, dash, "ci-bot")
	for _, name := range []string{"ci-bot", "CI-BOT", "Ci-Bot"} {
		wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens", `{"name":"`+name+`"}`), http.StatusConflict)
	}
	if got := listedNames(t, m, dash); len(got) != 1 {
		t.Errorf("after duplicates list = %v, want one token", got)
	}
}

func TestAgentTokenLimitIsTwenty(t *testing.T) {
	m, dash := newProtected(t)
	for i := 0; i < auth.MaxAgentTokens; i++ {
		createAgentToken(t, m, dash, fmt.Sprintf("bot-%02d", i))
	}
	wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens", `{"name":"bot-extra"}`), http.StatusConflict)
	if got := listedNames(t, m, dash); len(got) != auth.MaxAgentTokens {
		t.Fatalf("list has %d tokens, want %d", len(got), auth.MaxAgentTokens)
	}
	// Revoking one frees a slot.
	wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"bot-00"}`), http.StatusOK)
	createAgentToken(t, m, dash, "bot-extra")
}

func TestAgentTokenBadNameIsRefused(t *testing.T) {
	m, dash := newProtected(t)
	bodies := []string{
		`{"name":""}`,
		`{"name":"a b"}`,
		`{"name":"x/y"}`,
		`{"name":"dot.name"}`,
		`{"name":"café"}`,
		`{"name":"` + strings.Repeat("a", 33) + `"}`,
		`{"name":`,
		`{}`,
	}
	for _, body := range bodies {
		rec := agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %s: got %d, want 400", body, rec.Code)
		}
	}
	if got := listedNames(t, m, dash); len(got) != 0 {
		t.Errorf("bad names created tokens: %v", got)
	}
	// The longest allowed name still works.
	createAgentToken(t, m, dash, strings.Repeat("a", 32))
}

func TestAgentTokenRevokeUnknownIs404(t *testing.T) {
	m, dash := newProtected(t)
	wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"nobody"}`), http.StatusNotFound)
}

func TestAgentTokenRevokedTokenStopsWorking(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "short-lived")
	if _, ok := m.findAgentToken(token); !ok {
		t.Fatal("new token not found")
	}
	wantStatus(t, agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"short-lived"}`), http.StatusOK)
	if _, ok := m.findAgentToken(token); ok {
		t.Error("revoked token still found on the first manager")
	}
	m2, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := m2.findAgentToken(token); ok {
		t.Error("revoked token still found after a restart")
	}
}

func TestAgentTokenDamagedFileStartsEmpty(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, auth.AgentFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("New with a damaged agent-tokens.json: %v", err)
	}
	if got := m.agentTokensSnapshot(); len(got) != 0 {
		t.Errorf("damaged file loaded %d tokens, want 0", len(got))
	}
	if _, ok := m.findAgentToken("da_anything"); ok {
		t.Error("a token matched on a damaged file")
	}
	rec := callFrom(t, m, remoteHost, http.MethodGet, "/api/agent-tokens", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"tokens":[]`) {
		t.Errorf("list on a damaged file = %s", rec.Body.String())
	}
}

func TestAgentTokenSaveFailureKeepsOldList(t *testing.T) {
	m, dash := newProtected(t)
	token := createAgentToken(t, m, dash, "keep")

	// A directory where the file should be makes the atomic rename fail.
	path := filepath.Join(m.root, auth.AgentFileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)

	rec := agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens", `{"name":"second"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("create with a failing save: got %d, want 500", rec.Code)
	}
	rec = agentCall(t, m, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"keep"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("revoke with a failing save: got %d, want 500", rec.Code)
	}
	if got := listedNames(t, m, dash); len(got) != 1 || got[0] != "keep" {
		t.Errorf("after failed saves list = %v, want [keep]", got)
	}
	if _, ok := m.findAgentToken(token); !ok {
		t.Error("the old token stopped working after a failed save")
	}
}

// TestAgentTokenUnreadableFileBlocksSaves: a file that exists but cannot be
// read must not be overwritten. Create and revoke answer 503 and the file keeps
// its bytes; the list still answers, empty.
func TestAgentTokenUnreadableFileBlocksSaves(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a chmod 000 file, so it cannot be made unreadable here")
	}
	m, dash := newProtected(t)
	createAgentToken(t, m, dash, "keep")
	path := filepath.Join(m.root, auth.AgentFileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o600) })

	m2, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatalf("New with an unreadable agent-tokens.json: %v", err)
	}
	rec := agentCall(t, m2, dash, http.MethodPost, "/api/agent-tokens", `{"name":"second"}`)
	wantStatus(t, rec, http.StatusServiceUnavailable)
	if !strings.Contains(rec.Body.String(), "the agent token file could not be read; fix or remove it first") {
		t.Errorf("create answer = %s", rec.Body.String())
	}
	wantStatus(t, agentCall(t, m2, dash, http.MethodPost, "/api/agent-tokens/revoke", `{"name":"keep"}`), http.StatusServiceUnavailable)
	rec = agentCall(t, m2, dash, http.MethodGet, "/api/agent-tokens", "")
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"tokens":[]`) {
		t.Errorf("list on an unreadable file = %s", rec.Body.String())
	}

	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the unreadable agent-tokens.json was overwritten")
	}
}

// TestAgentTokenQuarantinedFileIsUsable: after a damaged file is moved aside,
// the store is usable again, so create answers 200.
func TestAgentTokenQuarantinedFileIsUsable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, auth.AgentFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, auth.AgentFileName+".damaged")); err != nil {
		t.Fatalf("damaged file was not moved aside: %v", err)
	}
	m.agentMu.Lock()
	loadErr := m.agentLoadErr
	m.agentMu.Unlock()
	if loadErr != nil {
		t.Fatalf("a quarantined file left agentLoadErr set: %v", loadErr)
	}
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/token", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct{ Token string }
	decode(t, rec, &out)
	wantStatus(t, agentCall(t, m, out.Token, http.MethodPost, "/api/agent-tokens", `{"name":"after"}`), http.StatusOK)
}
