// Package enrollprofiles keeps the BYOD enrollment tokens that DroidYard uses
// to enroll Google Play devices. Each profile has a Server Name shown in the
// UI and a token. The tokens live in enroll-profiles.json in the data folder
// and are never shown again after they are saved.
package enrollprofiles

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"droidyard/internal/auth"
)

const (
	// FileName is the profile file in the data folder.
	FileName = "enroll-profiles.json"
	// MaxProfiles is the most profiles one server keeps.
	MaxProfiles = 50
	// LinkPrefix starts the enrollment link. We always build the link
	// ourselves from a token; a pasted link only supplies the token.
	LinkPrefix = "https://enterprise.google.com/android/enroll?et="

	maxNameRunes = 64
	minTokenLen  = 8
	maxTokenLen  = 128
)

// profileIDPattern matches the shape of a profile id, in any letter case.
var profileIDPattern = regexp.MustCompile(`(?i)^p-[0-9a-f]{8}$`)

// Profile is one saved enrollment token under a Server Name.
type Profile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"createdAt"`
}

// ExtractToken takes a bare token or a pasted enrollment link and returns the
// token. Surrounding spaces and one pair of surrounding quotes are removed. A
// link must use https on enterprise.google.com with the path /android/enroll.
// Error text names the problem and never repeats the input, because the input
// may be a token.
func ExtractToken(input string) (string, error) {
	s := strings.TrimSpace(input)
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
			s = strings.TrimSpace(s[1 : len(s)-1])
		}
	}
	if s == "" {
		return "", errors.New("the token is empty")
	}
	if strings.ContainsAny(s, "/?&=:#") {
		u, err := url.Parse(s)
		if err != nil {
			return "", errors.New("the enrollment link is not a valid URL")
		}
		if u.Scheme != "https" || !strings.EqualFold(u.Host, "enterprise.google.com") || u.Path != "/android/enroll" {
			return "", errors.New("the link must be a Google enrollment link (https://enterprise.google.com/android/enroll)")
		}
		s = strings.TrimSpace(u.Query().Get("et"))
		if s == "" {
			return "", errors.New("the enrollment link has no token (et=)")
		}
	}
	if err := checkToken(s); err != nil {
		return "", err
	}
	return s, nil
}

// checkToken accepts 8 to 128 characters of A-Z, a-z, 0-9, '-' and '_'.
func checkToken(token string) error {
	if len(token) < minTokenLen || len(token) > maxTokenLen {
		return fmt.Errorf("the token must be %d to %d characters long", minTokenLen, maxTokenLen)
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return errors.New("the token may only contain letters, digits, '-' and '_'")
		}
	}
	return nil
}

// ValidName trims a Server Name and checks it: 1 to 64 characters, no control
// or invisible format characters, and not shaped like a profile id. It returns
// the trimmed name. Find tries ids before names, so a name that looks like an
// id would never be found by name.
func ValidName(name string) (string, error) {
	s := strings.TrimSpace(name)
	n := utf8.RuneCountInString(s)
	if n < 1 || n > maxNameRunes {
		return "", fmt.Errorf("the server name must be 1 to %d characters", maxNameRunes)
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", errors.New("the server name cannot contain control or invisible characters")
		}
	}
	if profileIDPattern.MatchString(s) {
		return "", errors.New("the server name cannot look like a profile id (p- and 8 hex digits)")
	}
	return s, nil
}

// Valid checks a saved profile before the server uses it. The name must pass
// ValidName unchanged, and the token must have the allowed charset and length.
// Error text never repeats the token.
func Valid(p Profile) error {
	clean, err := ValidName(p.Name)
	if err != nil {
		return err
	}
	if clean != p.Name {
		return errors.New("the server name must not start or end with spaces")
	}
	return checkToken(p.Token)
}

// Link returns the enrollment link for a token.
func Link(token string) string {
	return LinkPrefix + url.QueryEscape(token)
}

// Load reads the profiles in dir. A missing file gives an empty list. A file
// that cannot be parsed returns an error that wraps the JSON error, so the
// caller can tell a damaged file from one that cannot be read.
func Load(dir string) ([]Profile, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return []Profile{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Profile
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	if list == nil {
		list = []Profile{}
	}
	return list, nil
}

// Save writes the whole list to dir with mode 0600, replacing the old file
// atomically.
func Save(dir string, list []Profile) error {
	if list == nil {
		list = []Profile{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return auth.WriteFileAtomic(filepath.Join(dir, FileName), data)
}

// NewID returns a profile id: "p-" and 8 random hex characters.
func NewID() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "p-" + hex.EncodeToString(b), nil
}

// Add returns a new list with one more profile. The input list is not
// changed. The name must be unique, ignoring case, and the list must have
// room.
func Add(list []Profile, name, tokenInput string) ([]Profile, Profile, error) {
	if len(list) >= MaxProfiles {
		return nil, Profile{}, fmt.Errorf("at most %d enrollment profiles; delete one first", MaxProfiles)
	}
	cleanName, err := ValidName(name)
	if err != nil {
		return nil, Profile{}, err
	}
	token, err := ExtractToken(tokenInput)
	if err != nil {
		return nil, Profile{}, err
	}
	if nameTaken(list, cleanName, "") {
		return nil, Profile{}, errors.New("another profile already uses this server name")
	}
	id, err := NewID()
	if err != nil {
		return nil, Profile{}, err
	}
	p := Profile{ID: id, Name: cleanName, Token: token, CreatedAt: time.Now().UTC()}
	out := make([]Profile, 0, len(list)+1)
	out = append(out, list...)
	out = append(out, p)
	return out, p, nil
}

// Update renames a profile and, when tokenInput is not empty, replaces its
// token. An empty tokenInput keeps the saved token. The input list is not
// changed.
func Update(list []Profile, id, name, tokenInput string) ([]Profile, error) {
	i := indexOf(list, id)
	if i < 0 {
		return nil, errors.New("no enrollment profile with that id")
	}
	cleanName, err := ValidName(name)
	if err != nil {
		return nil, err
	}
	if nameTaken(list, cleanName, id) {
		return nil, errors.New("another profile already uses this server name")
	}
	p := list[i]
	p.Name = cleanName
	if strings.TrimSpace(tokenInput) != "" {
		token, err := ExtractToken(tokenInput)
		if err != nil {
			return nil, err
		}
		p.Token = token
	}
	out := make([]Profile, len(list))
	copy(out, list)
	out[i] = p
	return out, nil
}

// Remove returns a new list without the profile with that id. The input list
// is not changed.
func Remove(list []Profile, id string) ([]Profile, error) {
	i := indexOf(list, id)
	if i < 0 {
		return nil, errors.New("no enrollment profile with that id")
	}
	out := make([]Profile, 0, len(list)-1)
	out = append(out, list[:i]...)
	out = append(out, list[i+1:]...)
	return out, nil
}

// Find returns the profile with that id, or else the one with that Server
// Name (ignoring case). The key is trimmed first.
func Find(list []Profile, idOrName string) (Profile, bool) {
	key := strings.TrimSpace(idOrName)
	if key == "" {
		return Profile{}, false
	}
	for _, p := range list {
		if p.ID == key {
			return p, true
		}
	}
	for _, p := range list {
		if strings.EqualFold(p.Name, key) {
			return p, true
		}
	}
	return Profile{}, false
}

func indexOf(list []Profile, id string) int {
	for i, p := range list {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// nameTaken reports whether another profile (not the one with skipID) uses
// the name, ignoring case.
func nameTaken(list []Profile, name, skipID string) bool {
	for _, p := range list {
		if p.ID != skipID && strings.EqualFold(p.Name, name) {
			return true
		}
	}
	return false
}
