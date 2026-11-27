package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode"
)

// Limits for the notes and tags of a device. The UI checks the same limits.
const (
	maxNotesRunes    = 2000
	maxTagRunes      = 24
	maxTagsPerDevice = 10
)

// notesBodyLimit caps the body of POST /api/device/notes. 2000 CJK characters
// take 6000 bytes and escaped text takes more, so the 4 KiB limit of small JSON
// bodies is too small. The character limits are checked after decoding.
const notesBodyLimit = 32 << 10

// notesRequest is the body of POST /api/device/notes. A nil field is left
// unchanged, so a client can send only the tags or only the notes.
type notesRequest struct {
	ID    string    `json:"id"`
	Notes *string   `json:"notes"`
	Tags  *[]string `json:"tags"`
}

// handleDeviceNotes serves POST /api/device/notes {"id","notes","tags"}. It
// answers 200 with the device. Bad text gets 400 with the reason, and an unknown
// id gets 404. Any device state is accepted.
func (m *Manager) handleDeviceNotes(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, notesBodyLimit)
	var in notesRequest
	// An empty body is accepted, as decodeSmallJSON does, and then fails the id check.
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if in.ID == "" {
		writeError(w, http.StatusBadRequest, "id is required")
		return
	}
	var notes *string
	if in.Notes != nil {
		n, err := normalizeNotes(*in.Notes)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		notes = &n
	}
	var tags *[]string
	if in.Tags != nil {
		t, err := normalizeTags(*in.Tags)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		tags = &t
	}
	d, err := m.update(in.ID, func(d *Device) {
		if notes != nil {
			d.Notes = *notes
		}
		if tags != nil {
			d.Tags = *tags
		}
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// normalizeTags trims each tag, drops empty ones and repeated ones (compared
// without regard to case, keeping the first spelling), and checks the rest. A
// tag has at most 24 characters and no control or format characters (such as
// U+202E, which reverses the display). A device has at most 10 tags. An empty
// result is nil, so the tags are left out of state.json.
func normalizeTags(in []string) ([]string, error) {
	var out []string
	seen := make(map[string]bool, len(in))
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if strings.IndexFunc(t, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
		}) >= 0 {
			return nil, errors.New("A tag cannot contain control characters.")
		}
		if len([]rune(t)) > maxTagRunes {
			return nil, errors.New("A tag can be at most 24 characters.")
		}
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	if len(out) > maxTagsPerDevice {
		return nil, errors.New("A device can have at most 10 tags.")
	}
	return out, nil
}

// normalizeNotes checks the notes of a device: at most 2000 characters and no
// NUL character. Newlines are kept and the text is not trimmed.
func normalizeNotes(s string) (string, error) {
	if strings.ContainsRune(s, 0) {
		return "", errors.New("Notes cannot contain a NUL character.")
	}
	if len([]rune(s)) > maxNotesRunes {
		return "", errors.New("Notes can be at most 2000 characters.")
	}
	return s, nil
}
