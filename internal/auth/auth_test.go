package auth

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenFormat(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewToken()
	if !strings.HasPrefix(a, "dy_") || len(a) != 3+43 {
		t.Errorf("token %q: want dy_ and 43 base64url characters", a)
	}
	if a == b {
		t.Error("two tokens are equal")
	}
	if id, _ := NewSessionID(); len(id) != 43 {
		t.Errorf("session id %q: want 43 characters", id)
	}
}

func TestHashAndMatch(t *testing.T) {
	tok, _ := NewToken()
	h := Hash(tok)
	if len(h) != 64 || h == tok {
		t.Fatalf("hash %q", h)
	}
	if Hash(tok) != h {
		t.Error("hash is not stable")
	}
	cases := []struct {
		name        string
		hash, token string
		want        bool
	}{
		{"right token", h, tok, true},
		{"wrong token", h, tok + "x", false},
		{"empty token", h, "", false},
		{"no hash", "", tok, false},
		{"locked", Locked, tok, false},
		{"locked and the locked marker as token", Locked, Locked, false},
		{"hash given as token", h, h, false},
	}
	for _, c := range cases {
		if got := Match(c.hash, c.token); got != c.want {
			t.Errorf("%s: Match = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSaveLoadRemove(t *testing.T) {
	dir := t.TempDir()
	if h, err := Load(dir); h != "" || err != nil {
		t.Fatalf("empty dir: %q, %v", h, err)
	}
	h := Hash("secret")
	if err := Save(dir, h); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("auth.json mode: %v, %v", fi, err)
	}
	if got, err := Load(dir); got != h || err != nil {
		t.Fatalf("Load = %q, %v", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir); err != nil {
		t.Errorf("removing twice: %v", err)
	}
	if got, _ := Load(dir); got != "" {
		t.Errorf("after Remove: %q", got)
	}
}

func TestLoadRejectsDamagedFiles(t *testing.T) {
	for name, body := range map[string]string{
		"not json":     "nope",
		"no hash":      `{}`,
		"short hash":   `{"tokenHash":"abc"}`,
		"not hex":      `{"tokenHash":"` + strings.Repeat("z", 64) + `"}`,
		"locked sigil": `{"tokenHash":"!"}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if h, err := Load(dir); err == nil {
			t.Errorf("%s: Load = %q, nil; want an error", name, h)
		}
	}
}

func TestControlKey(t *testing.T) {
	dir := t.TempDir()
	key, err := EnsureControlKey(dir)
	if err != nil || len(key) != 43 {
		t.Fatalf("EnsureControlKey = %q, %v", key, err)
	}
	path := filepath.Join(dir, ControlFileName)
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	if again, _ := EnsureControlKey(dir); again != key {
		t.Error("a good key was replaced")
	}
	if ReadControlKey(dir) != key {
		t.Error("ReadControlKey differs")
	}

	// A key readable by others is replaced.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if loose, _ := EnsureControlKey(dir); loose == key {
		t.Error("a group-readable key was kept")
	}
	// A key of the wrong shape is replaced, and reads as missing.
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ReadControlKey(dir) != "" {
		t.Error("a malformed key was accepted")
	}
	if fixed, _ := EnsureControlKey(dir); len(fixed) != 43 {
		t.Errorf("key %q", fixed)
	}
	// A missing file reads as "".
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if ReadControlKey(dir) != "" {
		t.Error("a missing key read as set")
	}
}

func TestReadControlKeyNeedsAnOwnedRegular0600File(t *testing.T) {
	dir := t.TempDir()
	key, err := EnsureControlKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ReadControlKeyChecked(dir); err != nil || got != key {
		t.Fatalf("good file: %q, %v", got, err)
	}
	path := filepath.Join(dir, ControlFileName)

	// Readable by others: refused, and EnsureControlKey replaces it.
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadControlKeyChecked(dir); got != "" || !errors.Is(err, ErrControlKeyPerms) {
		t.Errorf("mode 0644: %q, %v", got, err)
	}
	if ReadControlKey(dir) != "" {
		t.Error("ReadControlKey returned a key from a file others can read")
	}
	replaced, err := EnsureControlKey(dir)
	if err != nil || replaced == key {
		t.Errorf("EnsureControlKey kept a key that was readable by others (%v)", err)
	}

	// A symlink to a good file is not a regular file.
	real := filepath.Join(dir, "real")
	if err := os.WriteFile(real, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadControlKeyChecked(dir); got != "" || !errors.Is(err, ErrControlKeyPerms) {
		t.Errorf("symlink: %q, %v", got, err)
	}

	// Missing is not a permissions problem.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadControlKeyChecked(dir); got != "" || err != nil {
		t.Errorf("missing: %q, %v", got, err)
	}
}

func TestProofs(t *testing.T) {
	a := ChallengeProof("k", "00ff")
	if a == ChallengeProof("k", "00fe") || a == ChallengeProof("j", "00ff") || len(a) != 64 {
		t.Errorf("proof %q does not depend on key and nonce", a)
	}
	if !ProofEqual(a, ChallengeProof("k", "00ff")) || ProofEqual(a, "") || ProofEqual(a, "zz") || ProofEqual("", "") {
		t.Error("ProofEqual")
	}
	if CertProof("k", "00ff", "aa") == CertProof("k", "00ff", "ab") || CertProof("k", "00ff", "") == a {
		t.Error("CertProof does not bind the certificate")
	}
}
