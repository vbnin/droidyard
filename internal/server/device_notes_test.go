package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func postNotes(t *testing.T, m *Manager, body string) *httptest.ResponseRecorder {
	t.Helper()
	return call(t, m, http.MethodPost, "/api/device/notes", body, nil)
}

// listedDevice returns one device as GET /api/devices shows it.
func listedDevice(t *testing.T, m *Manager, id string) Device {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Devices []Device `json:"devices"`
	}
	decode(t, rec, &out)
	for _, d := range out.Devices {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("device %s is not in GET /api/devices: %s", id, rec.Body.String())
	return Device{}
}

func wantNotesTags(t *testing.T, d Device, notes string, tags []string) {
	t.Helper()
	if d.Notes != notes {
		t.Errorf("notes: got %q, want %q", d.Notes, notes)
	}
	if !reflect.DeepEqual(d.Tags, tags) {
		t.Errorf("tags: got %q, want %q", d.Tags, tags)
	}
}

func TestDeviceNotesSetAndListed(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "notes-one")
	body := fmt.Sprintf(`{"id":%q,"tags":%s,"notes":%q}`,
		d.ID, jsonStrings([]string{"lab", "Android 16"}), "first line\nsecond line")

	rec := postNotes(t, m, body)
	wantStatus(t, rec, http.StatusOK)
	var answer Device
	decode(t, rec, &answer)
	wantNotesTags(t, answer, "first line\nsecond line", []string{"lab", "Android 16"})

	wantNotesTags(t, listedDevice(t, m, d.ID), "first line\nsecond line", []string{"lab", "Android 16"})
}

func TestDeviceNotesNilFieldLeavesOther(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "notes-nil")
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"tags":["alpha"],"notes":"keep me"}`, d.ID)), http.StatusOK)

	// No "tags" key: the tags stay.
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"notes":"changed"}`, d.ID)), http.StatusOK)
	wantNotesTags(t, listedDevice(t, m, d.ID), "changed", []string{"alpha"})

	// No "notes" key: the notes stay. An empty tag list clears the tags.
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"tags":["beta"]}`, d.ID)), http.StatusOK)
	wantNotesTags(t, listedDevice(t, m, d.ID), "changed", []string{"beta"})
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"tags":[]}`, d.ID)), http.StatusOK)
	wantNotesTags(t, listedDevice(t, m, d.ID), "changed", nil)
}

func TestDeviceNotesLimits(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "notes-limits")

	// Refused input must change nothing, so these run before any accepted one.
	rejected := []struct{ name, body string }{
		{"tag of 25 characters", fmt.Sprintf(`{"id":%q,"tags":[%q]}`, d.ID, strings.Repeat("a", 25))},
		{"tag of 25 letters with accents", fmt.Sprintf(`{"id":%q,"tags":[%q]}`, d.ID, strings.Repeat("é", 25))},
		{"11 tags", fmt.Sprintf(`{"id":%q,"tags":%s}`, d.ID, jsonStrings(numberedTags(11)))},
		{"tag with a control character", fmt.Sprintf(`{"id":%q,"tags":["a\u0001b"]}`, d.ID)},
		{"tag with a format character (U+202E)", fmt.Sprintf(`{"id":%q,"tags":["a\u202eb"]}`, d.ID)},
		{"notes of 2001 characters", fmt.Sprintf(`{"id":%q,"notes":%q}`, d.ID, strings.Repeat("n", 2001))},
		{"notes with a NUL character", fmt.Sprintf(`{"id":%q,"notes":"a\u0000b"}`, d.ID)},
		{"missing id", `{"notes":"no id"}`},
	}
	for _, c := range rejected {
		rec := postNotes(t, m, c.body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (body %q)", c.name, rec.Code, rec.Body.String())
		}
	}
	wantNotesTags(t, listedDevice(t, m, d.ID), "", nil)

	// The largest accepted values: 24-character tags, 10 tags, 2000 characters.
	longTags := []string{strings.Repeat("é", 24), strings.Repeat("a", 24)}
	tags := append(longTags, numberedTags(8)...)
	notes := strings.Repeat("n", 2000)
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"tags":%s,"notes":%q}`,
		d.ID, jsonStrings(tags), notes)), http.StatusOK)
	got := listedDevice(t, m, d.ID)
	wantNotesTags(t, got, notes, tags)
}

// Notes of 2000 CJK characters are 6000 bytes, past the 4 KiB small-body limit.
// The character limit decides, not the byte size.
func TestDeviceNotesCJKLimitIsCharacters(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "notes-cjk")

	ok := strings.Repeat("漢", 2000)
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"notes":%q}`, d.ID, ok)), http.StatusOK)
	wantNotesTags(t, listedDevice(t, m, d.ID), ok, nil)

	rec := postNotes(t, m, fmt.Sprintf(`{"id":%q,"notes":%q}`, d.ID, strings.Repeat("漢", 2001)))
	wantStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "Notes can be at most 2000 characters.") {
		t.Errorf("2001 characters: want the notes limit message, got %s", rec.Body.String())
	}
	wantNotesTags(t, listedDevice(t, m, d.ID), ok, nil)
}

// A body far beyond any notes limit is refused while it is read.
func TestDeviceNotesBodyTooLarge(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "notes-huge")

	rec := postNotes(t, m, fmt.Sprintf(`{"id":%q,"notes":%q}`, d.ID, strings.Repeat("n", 40<<10)))
	wantStatus(t, rec, http.StatusBadRequest)
	if !strings.Contains(rec.Body.String(), "invalid JSON") {
		t.Errorf("40 KiB body: want an invalid JSON error, got %s", rec.Body.String())
	}
}

func TestDeviceNotesTagsDedupeCaseInsensitive(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "notes-dedupe")
	body := fmt.Sprintf(`{"id":%q,"tags":%s}`, d.ID,
		jsonStrings([]string{"QA", "qa", " Qa ", "", "   ", "lab", "LAB"}))
	wantStatus(t, postNotes(t, m, body), http.StatusOK)
	wantNotesTags(t, listedDevice(t, m, d.ID), "", []string{"QA", "lab"})
}

func TestDeviceNotesUnknownID(t *testing.T) {
	m, _ := newTestServer(t)
	wantStatus(t, postNotes(t, m, `{"id":"d-nope00","notes":"x"}`), http.StatusNotFound)
}

func TestDeviceNotesPersistRoundTrip(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	const id = "d-7f8e9d"
	m.devices = append(m.devices, Device{
		ID:        id,
		Name:      "pixel-keep",
		Image:     testImage,
		Profile:   "pixel_6",
		RAMMB:     2048,
		DiskGB:    6,
		Port:      5570,
		State:     DeviceStopped,
		CreatedAt: time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC),
	})
	saveForTest(t, m)
	wantStatus(t, postNotes(t, m, fmt.Sprintf(`{"id":%q,"notes":"kept\nacross restarts","tags":["lab","qa"]}`, id)), http.StatusOK)

	again, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got, ok := deviceByID(again, id)
	if !ok {
		t.Fatalf("device %s is gone after reload", id)
	}
	wantNotesTags(t, got, "kept\nacross restarts", []string{"lab", "qa"})
}

func TestDeviceNotesOldStateLoadsEmpty(t *testing.T) {
	root := t.TempDir()
	// A state file from before notes and tags existed.
	old := `{"config":{"maxRunning":4},"devices":[{"id":"d-0a1b2c","name":"pixel-old","image":"system-images;android-35;google_apis;arm64-v8a","profile":"pixel_6","ramMB":2048,"diskGB":6,"port":5570,"state":"stopped","error":"","createdAt":"2026-11-22T18:00:00Z"}]}`
	writeTestFile(t, filepath.Join(root, stateFileName), old)

	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, ok := deviceByID(m, "d-0a1b2c")
	if !ok {
		t.Fatal("old device did not load")
	}
	wantNotesTags(t, got, "", nil)

	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"notes"`) || strings.Contains(rec.Body.String(), `"tags"`) {
		t.Errorf("empty notes and tags should be left out of the JSON: %s", rec.Body.String())
	}
}

// numberedTags returns n distinct short tags.
func numberedTags(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("tag-%d", i)
	}
	return out
}
