// Package auth holds the dashboard access-token primitives shared by the
// server and the CLI. Only a SHA-256 hash of the token is ever stored, in
// auth.json inside the data folder, so a lost token can be replaced but never
// read back.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	// FileName holds the token hash, in the data folder.
	FileName = "auth.json"
	// ControlFileName holds the secret that lets the local CLI use a
	// token-protected server without knowing the dashboard token.
	ControlFileName = "control.key"
	// Locked is the hash used when the token state cannot be trusted (a
	// damaged auth.json, or a network listen with no token). It matches
	// nothing, so the dashboard stays closed instead of opening up.
	Locked = "!"

	tokenPrefix = "dy_"
	randomBytes = 32
	// controlKeyLen is the length of a base64url encoded 32 byte key.
	controlKeyLen = 43
)

// NewToken returns a fresh dashboard access token: "dy_" and 32 random bytes,
// base64url encoded.
func NewToken() (string, error) {
	return randomString(tokenPrefix)
}

// NewSessionID returns a random browser session identifier.
func NewSessionID() (string, error) {
	return randomString("")
}

func randomString(prefix string) (string, error) {
	b := make([]byte, randomBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// Hash returns the hex SHA-256 of a token.
func Hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Match reports whether token hashes to the stored hash. The two hashes are
// compared in constant time.
func Match(hash, token string) bool {
	if hash == "" || hash == Locked || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hash), []byte(Hash(token))) == 1
}

// Load reads the stored hash. A missing file is not an error: it means no
// token is set and the returned hash is empty. A file that cannot be read or
// parsed is an error, and callers should treat that as Locked.
func Load(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var f struct {
		TokenHash string `json:"tokenHash"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return "", err
	}
	if _, err := hex.DecodeString(f.TokenHash); err != nil || len(f.TokenHash) != sha256.Size*2 {
		return "", errors.New("auth.json has no valid token hash")
	}
	return f.TokenHash, nil
}

// Save atomically writes the hash with owner-only permissions.
func Save(dir, hash string) error {
	data, err := json.MarshalIndent(map[string]string{"tokenHash": hash}, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(filepath.Join(dir, FileName), append(data, '\n'))
}

// Remove deletes the token. A missing file is not an error.
func Remove(dir string) error {
	err := os.Remove(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// EnsureControlKey returns the control key stored in dir. It creates a new
// key (mode 0600) when the file is missing, has a bad shape, or is readable
// by anyone but its owner.
func EnsureControlKey(dir string) (string, error) {
	path := filepath.Join(dir, ControlFileName)
	if key := ReadControlKey(dir); key != "" {
		return key, nil
	}
	key, err := randomString("")
	if err != nil {
		return "", err
	}
	return key, WriteFileAtomic(path, []byte(key))
}

// WriteControlKey rewrites the control file with key. The server uses it when
// the file went missing while it runs.
func WriteControlKey(dir, key string) error {
	return WriteFileAtomic(filepath.Join(dir, ControlFileName), []byte(key))
}

// ErrControlKeyPerms means control.key exists but is not a regular file owned
// by this user with mode 0600, so it is not trusted.
var ErrControlKeyPerms = errors.New("control.key must be a regular file owned by you with mode 0600")

// ReadControlKey returns the stored control key, or "" when the file is
// missing, has bad permissions, or does not hold a well-formed key.
func ReadControlKey(dir string) string {
	key, _ := ReadControlKeyChecked(dir)
	return key
}

// ReadControlKeyChecked is ReadControlKey that says why there is no key. The
// error is nil with an empty key when the file is missing or malformed, and
// ErrControlKeyPerms when it is not a regular file owned by the current user
// with no group or other permissions.
func ReadControlKeyChecked(dir string) (string, error) {
	path := filepath.Join(dir, ControlFileName)
	fi, err := os.Lstat(path)
	if err != nil {
		return "", nil
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || !ok || int(st.Uid) != os.Getuid() {
		return "", ErrControlKeyPerms
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", nil
	}
	key := strings.TrimSpace(string(data))
	if len(key) != controlKeyLen {
		return "", nil
	}
	if _, err := base64.RawURLEncoding.DecodeString(key); err != nil {
		return "", nil
	}
	return key, nil
}

// ChallengeProof is what a server shows to prove it holds the control key:
// the hex HMAC-SHA256 of "droidyard-challenge" plus the client's nonce.
func ChallengeProof(key, nonce string) string {
	return mac(key, "droidyard-challenge"+nonce)
}

// CertProof ties the proof to the TLS certificate the server serves, so a
// relay with its own certificate cannot pass for the server. certSHA256 is the
// hex SHA-256 of the served certificate, or "" over plain HTTP.
func CertProof(key, nonce, certSHA256 string) string {
	return mac(key, "droidyard-cert"+nonce+"|"+certSHA256)
}

// ProofEqual compares two hex proofs in constant time.
func ProofEqual(a, b string) bool {
	x, err1 := hex.DecodeString(a)
	y, err2 := hex.DecodeString(b)
	return err1 == nil && err2 == nil && len(x) > 0 && hmac.Equal(x, y)
}

func mac(key, msg string) string {
	h := hmac.New(sha256.New, []byte(key))
	h.Write([]byte(msg))
	return hex.EncodeToString(h.Sum(nil))
}

// WriteFileAtomic replaces path with data. The bytes go to a temp file in the
// same directory (mode 0600), which is synced and renamed over path, so a
// crash leaves the old file or the new one and never a partial one.
func WriteFileAtomic(path string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
