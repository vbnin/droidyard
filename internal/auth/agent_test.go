package auth

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newAgentEntry makes a stored entry for a fresh token and returns the plain
// token too, so tests can present it.
func newAgentEntry(t *testing.T, name string) (AgentToken, string) {
	t.Helper()
	plain, err := NewAgentToken()
	if err != nil {
		t.Fatal(err)
	}
	return AgentToken{Name: name, Hash: Hash(plain), CreatedAt: time.Now().UTC().Truncate(time.Second)}, plain
}

func TestAgentTokenFormat(t *testing.T) {
	a, err := NewAgentToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewAgentToken()
	if !strings.HasPrefix(a, "da_") || len(a) != 3+43 {
		t.Errorf("agent token %q: want da_ and 43 base64url characters", a)
	}
	if a == b {
		t.Error("two agent tokens are equal")
	}
}

func TestAgentTokensRoundTrip(t *testing.T) {
	dir := t.TempDir()
	first, _ := newAgentEntry(t, "Claude")
	second, _ := newAgentEntry(t, "ci_bot-2")
	want := []AgentToken{first, second}
	if err := SaveAgentTokens(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadAgentTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("loaded %d tokens, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].Hash != want[i].Hash || !got[i].CreatedAt.Equal(want[i].CreatedAt) {
			t.Errorf("entry %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAgentTokensFileMode(t *testing.T) {
	dir := t.TempDir()
	tok, _ := newAgentEntry(t, "Claude")
	if err := SaveAgentTokens(dir, []AgentToken{tok}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, AgentFileName))
	if err != nil {
		t.Fatal(err)
	}
	if mode := fi.Mode().Perm(); mode != 0o600 {
		t.Errorf("mode %o, want 600", mode)
	}
}

func TestAgentTokensMissingFile(t *testing.T) {
	got, err := LoadAgentTokens(t.TempDir())
	if err != nil {
		t.Fatalf("missing file: unexpected error %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Errorf("missing file: got %v, want an empty list", got)
	}
}

func TestAgentTokensDamagedFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, AgentFileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadAgentTokens(dir)
	if err == nil {
		t.Fatal("damaged file: want an error")
	}
	if got == nil || len(got) != 0 {
		t.Errorf("damaged file: got %v, want an empty list", got)
	}
}

func TestAgentTokensEmptyHashDropped(t *testing.T) {
	dir := t.TempDir()
	raw := `{"tokens":[{"name":"empty","hash":"","createdAt":"2026-11-25T10:00:00Z"},` +
		`{"name":"kept","hash":"` + Hash("da_example") + `","createdAt":"2026-11-25T10:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, AgentFileName), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadAgentTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "kept" {
		t.Errorf("got %+v, want only the entry with a hash", got)
	}
}

func TestAgentTokensDuplicateNamesRefused(t *testing.T) {
	dir := t.TempDir()
	a, _ := newAgentEntry(t, "Claude")
	b, _ := newAgentEntry(t, "claude")
	if err := SaveAgentTokens(dir, []AgentToken{a, b}); err == nil {
		t.Error("Claude and claude: want a duplicate error")
	}
	if _, err := os.Stat(filepath.Join(dir, AgentFileName)); !os.IsNotExist(err) {
		t.Errorf("refused save wrote a file: %v", err)
	}
}

func TestAgentTokensLimit(t *testing.T) {
	dir := t.TempDir()
	var full []AgentToken
	for i := 0; i < MaxAgentTokens; i++ {
		e, _ := newAgentEntry(t, "agent"+string(rune('a'+i)))
		full = append(full, e)
	}
	if err := SaveAgentTokens(dir, full); err != nil {
		t.Fatalf("%d tokens: %v", MaxAgentTokens, err)
	}
	extra, _ := newAgentEntry(t, "extra")
	if err := SaveAgentTokens(dir, append(full, extra)); err == nil {
		t.Errorf("%d tokens: want an error", MaxAgentTokens+1)
	}
}

func TestFindAgentToken(t *testing.T) {
	a, plainA := newAgentEntry(t, "alpha")
	b, plainB := newAgentEntry(t, "beta")
	toks := []AgentToken{a, b}

	if got, ok := FindAgentToken(toks, plainB); !ok || got.Name != "beta" {
		t.Errorf("second token: got %+v, %v; want beta", got, ok)
	}
	if got, ok := FindAgentToken(toks, plainA); !ok || got.Name != "alpha" {
		t.Errorf("first token: got %+v, %v; want alpha", got, ok)
	}
	if _, ok := FindAgentToken(toks, "da_wrong"); ok {
		t.Error("wrong token matched")
	}
	if _, ok := FindAgentToken(toks, ""); ok {
		t.Error("empty token matched")
	}
	dash, _ := NewToken()
	if _, ok := FindAgentToken([]AgentToken{{Name: "dash", Hash: Hash(dash)}}, dash); ok {
		t.Error("dashboard dy_ token matched an agent entry")
	}
	if _, ok := FindAgentToken(nil, plainA); ok {
		t.Error("token matched an empty list")
	}
}

func TestValidAgentName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{"Claude", true},
		{"dev_1-x", true},
		{"a", true},
		{strings.Repeat("a", 32), true},
		{strings.Repeat("a", 33), false},
		{"", false},
		{"a b", false},
		{"a.b", false},
		{"../x", false},
		{"café", false},
		{"dev!", false},
	}
	for _, c := range cases {
		err := ValidAgentName(c.name)
		if (err == nil) != c.ok {
			t.Errorf("ValidAgentName(%q) = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestAgentTokensFileNeverHoldsPlainToken(t *testing.T) {
	dir := t.TempDir()
	tok, plain := newAgentEntry(t, "Claude")
	if err := SaveAgentTokens(dir, []AgentToken{tok}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, AgentFileName))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(plain)) || bytes.Contains(data, []byte(plain[len("da_"):])) {
		t.Errorf("%s holds the plain token", AgentFileName)
	}
	if !bytes.Contains(data, []byte(Hash(plain))) {
		t.Error("stored file does not hold the token hash")
	}
}

func TestNewAgentTokensUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		tok, err := NewAgentToken()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(tok, "da_") {
			t.Fatalf("token %q lacks da_", tok)
		}
		if seen[tok] {
			t.Fatalf("token %q repeated", tok)
		}
		seen[tok] = true
	}
}
