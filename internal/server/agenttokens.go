package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"droidyard/internal/auth"
)

// quarantineDamagedAgentTokens moves a damaged agent-tokens.json aside to
// agent-tokens.json.damaged in root, replacing an older .damaged file. The
// server then starts with no agent tokens and the bad file stays for a look.
// loadErr is what auth.LoadAgentTokens returned. Only a parse error moves the
// file: one that cannot be read stays where it is. It logs the new path and
// returns it, or "" when nothing moved.
func quarantineDamagedAgentTokens(root string, loadErr error) (string, error) {
	if loadErr == nil {
		return "", nil
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if !errors.As(loadErr, &syntaxErr) && !errors.As(loadErr, &typeErr) {
		return "", nil
	}
	from := filepath.Join(root, auth.AgentFileName)
	to := from + ".damaged"
	if err := os.Rename(from, to); err != nil {
		return "", err
	}
	log.Printf("WARNING: agent tokens file is damaged and was moved to %s; the server starts with no agent tokens: %v", to, loadErr)
	return to, nil
}

// agentFileUnreadable is the 503 text while agent-tokens.json could not be read
// at startup. Creating and revoking tokens wait until someone fixes or removes it.
const agentFileUnreadable = "the agent token file could not be read; fix or remove it first"

// Agent tokens are the credentials an AI agent uses on /api/agent/*. The
// dashboard guard protects the routes that create, list and revoke them. Only
// the SHA-256 hash of a token is stored (agent-tokens.json); the plain token is
// in the answer to the create request and nowhere else.

// agentTokenView is one entry of GET /api/agent-tokens. It never carries the
// hash or the token.
type agentTokenView struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	// LastUsed is an RFC 3339 time, or "" when the token has not been used since
	// this server started (it is kept in memory only).
	LastUsed string `json:"lastUsed"`
}

// agentTokensSnapshot returns a copy of the stored agent tokens.
func (m *Manager) agentTokensSnapshot() []auth.AgentToken {
	m.agentMu.Lock()
	defer m.agentMu.Unlock()
	return append([]auth.AgentToken{}, m.agentToks...)
}

// findAgentToken returns the stored token that matches presented, and records
// its use. The lookup and the record happen under agentMu, so a token revoked
// meanwhile is never marked as used.
func (m *Manager) findAgentToken(presented string) (auth.AgentToken, bool) {
	m.agentMu.Lock()
	defer m.agentMu.Unlock()
	t, ok := auth.FindAgentToken(m.agentToks, presented)
	if ok {
		m.agentLastUsed[t.Name] = time.Now()
	}
	return t, ok
}

// handleAgentTokensList serves GET /api/agent-tokens.
func (m *Manager) handleAgentTokensList(w http.ResponseWriter, r *http.Request) {
	m.agentMu.Lock()
	out := make([]agentTokenView, 0, len(m.agentToks))
	for _, t := range m.agentToks {
		v := agentTokenView{Name: t.Name, CreatedAt: t.CreatedAt}
		if used, ok := m.agentLastUsed[t.Name]; ok {
			v.LastUsed = used.UTC().Format(time.RFC3339)
		}
		out = append(out, v)
	}
	m.agentMu.Unlock()
	writeJSON(w, http.StatusOK, map[string][]agentTokenView{"tokens": out})
}

// handleAgentTokenCreate serves POST /api/agent-tokens {"name"}. The answer
// holds the plain token once. A save that fails leaves the old list in place.
func (m *Manager) handleAgentTokenCreate(w http.ResponseWriter, r *http.Request) {
	limitRead(w)
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := auth.ValidAgentName(in.Name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	m.agentMu.Lock()
	defer m.agentMu.Unlock()
	if m.agentLoadErr != nil {
		writeError(w, http.StatusServiceUnavailable, agentFileUnreadable)
		return
	}
	for _, t := range m.agentToks {
		if strings.EqualFold(t.Name, in.Name) {
			writeError(w, http.StatusConflict, fmt.Sprintf("an agent token named %q already exists", in.Name))
			return
		}
	}
	if len(m.agentToks) >= auth.MaxAgentTokens {
		writeError(w, http.StatusConflict, fmt.Sprintf("at most %d agent tokens are allowed: revoke one first", auth.MaxAgentTokens))
		return
	}
	token, err := auth.NewAgentToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not make the token: "+err.Error())
		return
	}
	entry := auth.AgentToken{Name: in.Name, Hash: auth.Hash(token), CreatedAt: time.Now().UTC()}
	next := append(append([]auth.AgentToken{}, m.agentToks...), entry)
	if err := auth.SaveAgentTokens(m.root, next); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the agent tokens: "+err.Error())
		return
	}
	m.agentToks = next
	log.Printf("agent token %q created", in.Name)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"name":      entry.Name,
		"token":     token,
		"createdAt": entry.CreatedAt,
	})
}

// handleAgentTokenRevoke serves POST /api/agent-tokens/revoke {"name"}. The
// devices the agent leased are not touched here: their leases expire on their
// own.
func (m *Manager) handleAgentTokenRevoke(w http.ResponseWriter, r *http.Request) {
	limitRead(w)
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeSmallJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	m.agentMu.Lock()
	defer m.agentMu.Unlock()
	if m.agentLoadErr != nil {
		writeError(w, http.StatusServiceUnavailable, agentFileUnreadable)
		return
	}
	idx := -1
	for i, t := range m.agentToks {
		if t.Name == in.Name {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no agent token named %q", in.Name))
		return
	}
	next := make([]auth.AgentToken, 0, len(m.agentToks)-1)
	next = append(next, m.agentToks[:idx]...)
	next = append(next, m.agentToks[idx+1:]...)
	if err := auth.SaveAgentTokens(m.root, next); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the agent tokens: "+err.Error())
		return
	}
	m.agentToks = next
	delete(m.agentLastUsed, in.Name)
	log.Printf("agent token %q revoked", in.Name)
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}
