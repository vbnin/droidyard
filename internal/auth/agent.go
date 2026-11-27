package auth

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// AgentFileName holds the agent token hashes, in the data folder.
	AgentFileName = "agent-tokens.json"
	// MaxAgentTokens is the most agent tokens one server keeps.
	MaxAgentTokens = 20

	agentPrefix  = "da_"
	maxAgentName = 32
)

// AgentToken is one agent credential. Only the SHA-256 hash of the token is
// stored; the plain token is shown once, when it is created.
type AgentToken struct {
	Name      string    `json:"name"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"createdAt"`
}

// agentFile is the on-disk shape of agent-tokens.json.
type agentFile struct {
	Tokens []AgentToken `json:"tokens"`
}

// NewAgentToken returns a fresh agent token: "da_" and 32 random bytes,
// base64url encoded.
func NewAgentToken() (string, error) {
	return randomString(agentPrefix)
}

// ValidAgentName reports whether name is 1 to 32 characters of A-Z, a-z, 0-9,
// "_" or "-".
func ValidAgentName(name string) error {
	if name == "" {
		return errors.New("the token name cannot be empty")
	}
	if len(name) > maxAgentName {
		return fmt.Errorf("the token name must be %d characters or fewer", maxAgentName)
	}
	for _, r := range name {
		ok := (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !ok {
			return errors.New("the token name can use only letters, digits, _ and -")
		}
	}
	return nil
}

// LoadAgentTokens reads the agent tokens stored in dir. A missing file means
// no tokens and no error. A file that cannot be read or parsed returns an
// error together with an empty list, so callers can refuse every agent.
// Entries with an empty hash are dropped.
func LoadAgentTokens(dir string) ([]AgentToken, error) {
	data, err := os.ReadFile(filepath.Join(dir, AgentFileName))
	if errors.Is(err, os.ErrNotExist) {
		return []AgentToken{}, nil
	}
	if err != nil {
		return []AgentToken{}, err
	}
	var f agentFile
	if err := json.Unmarshal(data, &f); err != nil {
		return []AgentToken{}, fmt.Errorf("%s is damaged: %w", AgentFileName, err)
	}
	toks := make([]AgentToken, 0, len(f.Tokens))
	for _, t := range f.Tokens {
		if t.Hash != "" {
			toks = append(toks, t)
		}
	}
	return toks, nil
}

// SaveAgentTokens atomically writes the agent tokens to dir with owner-only
// permissions. It refuses more than MaxAgentTokens entries, invalid names,
// entries with an empty hash, and duplicate names (compared without case).
func SaveAgentTokens(dir string, toks []AgentToken) error {
	if len(toks) > MaxAgentTokens {
		return fmt.Errorf("at most %d agent tokens are allowed", MaxAgentTokens)
	}
	seen := make(map[string]bool, len(toks))
	for _, t := range toks {
		if err := ValidAgentName(t.Name); err != nil {
			return err
		}
		if t.Hash == "" {
			return fmt.Errorf("agent token %q has no hash", t.Name)
		}
		key := strings.ToLower(t.Name)
		if seen[key] {
			return fmt.Errorf("an agent token named %q already exists", t.Name)
		}
		seen[key] = true
	}
	list := make([]AgentToken, len(toks))
	copy(list, toks)
	data, err := json.MarshalIndent(agentFile{Tokens: list}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(dir, AgentFileName), append(data, '\n'))
}

// FindAgentToken returns the entry whose hash matches the presented token. It
// always compares against every entry, so the time taken does not depend on
// the position of the match. A token without the "da_" prefix (for example a
// dashboard "dy_" token) or an empty token never matches.
func FindAgentToken(toks []AgentToken, presented string) (AgentToken, bool) {
	if presented == "" || !strings.HasPrefix(presented, agentPrefix) {
		return AgentToken{}, false
	}
	h := []byte(Hash(presented))
	var found AgentToken
	ok := false
	for _, t := range toks {
		if subtle.ConstantTimeCompare([]byte(t.Hash), h) == 1 && !ok {
			found = t
			ok = true
		}
	}
	return found, ok
}
