package main

import (
	"strings"
	"testing"
)

// notesList is the device list a notes test answers with: one stopped device
// with the given fields. Fields left out of extra are left out of the JSON too,
// as the server does for empty tags and notes.
func notesList(extra map[string]any) opsRoute {
	dev := map[string]any{"id": testID, "name": "pixel", "state": "stopped"}
	for k, v := range extra {
		dev[k] = v
	}
	return answer(map[string]any{"devices": []map[string]any{dev}})
}

// notesReply is the device the server answers a notes POST with.
func notesReply(tags []string, notes string) opsRoute {
	return answer(map[string]any{"id": testID, "name": "pixel", "state": "stopped", "tags": tags, "notes": notes})
}

func TestNotesPrintsTheSavedTagsAndNotes(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/devices": notesList(map[string]any{"tags": []string{"lab", "QA"}, "notes": "bench 2\nflaky USB"}),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "notes", "pixel")
	expectCode(t, code, 0, errOut)
	if out != "Tags: lab, QA\nNotes: bench 2\nflaky USB\n" {
		t.Errorf("stdout = %q", out)
	}
	if n := s.total(); n != 1 {
		t.Errorf("print mode sent %d requests, want only the device list", n)
	}
}

func TestNotesPrintsDashesWhenEmpty(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"GET /api/devices": notesList(nil),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "notes", "pixel")
	expectCode(t, code, 0, errOut)
	if out != "Tags: -\nNotes: -\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestNotesSetSendsTagsAndNotes(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/notes": notesReply([]string{"lab", "QA"}, "hello"),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "notes", "pixel", "--tags", " lab, QA ,", "--set", "hello")
	expectCode(t, code, 0, errOut)
	body := jsonBodyOf(t, s, "POST /api/device/notes")
	tags, ok := body["tags"].([]any)
	if body["id"] != testID || !ok || len(tags) != 2 || tags[0] != "lab" || tags[1] != "QA" || body["notes"] != "hello" {
		t.Errorf("body sent = %v", body)
	}
	if out != "Tags: lab, QA\nNotes: hello\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestNotesOnlyTagsSendsNoNotesField(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/notes": notesReply([]string{"lab"}, "kept"),
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "notes", "pixel", "--tags=lab")
	expectCode(t, code, 0, errOut)
	body := jsonBodyOf(t, s, "POST /api/device/notes")
	if _, has := body["notes"]; has {
		t.Errorf("notes field sent when only tags were given: %v", body)
	}
	if _, has := body["tags"]; !has {
		t.Errorf("tags field missing: %v", body)
	}
}

func TestNotesOnlySetSendsNoTagsField(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/notes": notesReply(nil, "text"),
	}))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "notes", "pixel", "--set", "text")
	expectCode(t, code, 0, errOut)
	body := jsonBodyOf(t, s, "POST /api/device/notes")
	if _, has := body["tags"]; has || body["notes"] != "text" {
		t.Errorf("body sent = %v", body)
	}
}

func TestNotesClearFlagsSendEmptyValues(t *testing.T) {
	s := newOpsServer(t, opsRoutes(map[string]opsRoute{
		"POST /api/device/notes": notesReply(nil, ""),
	}))
	code, out, errOut := runCLI(t, "", "--addr", s.URL, "notes", "pixel", "--clear-tags", "--clear-notes")
	expectCode(t, code, 0, errOut)
	body := jsonBodyOf(t, s, "POST /api/device/notes")
	tags, ok := body["tags"].([]any)
	if !ok || len(tags) != 0 {
		t.Errorf("tags sent as %v, want an empty list", body["tags"])
	}
	if notes, has := body["notes"]; !has || notes != "" {
		t.Errorf("notes sent as %v (present %v), want an empty string", notes, has)
	}
	if out != "Tags: -\nNotes: -\n" {
		t.Errorf("stdout = %q", out)
	}
}

func TestNotesUnknownDeviceSendsNoChange(t *testing.T) {
	s := newOpsServer(t, opsRoutes(nil))
	code, _, errOut := runCLI(t, "", "--addr", s.URL, "notes", "ghost", "--set", "x")
	expectCode(t, code, 1, errOut)
	if !strings.Contains(errOut, `no device named or with id "ghost"`) {
		t.Errorf("stderr = %q", errOut)
	}
	if n := len(s.sent("POST /api/device/notes")); n != 0 {
		t.Errorf("an unknown device got %d notes requests", n)
	}
}

func TestNotesRefusesBadUsageBeforeAnyRequest(t *testing.T) {
	s := newOpsServer(t, opsRoutes(nil))
	before := s.total()
	for _, args := range [][]string{
		{"notes"},
		{"notes", "pixel", "extra"},
		{"notes", "pixel", "--tags", "a", "--clear-tags"},
		{"notes", "pixel", "--set", "a", "--clear-notes"},
	} {
		code, _, errOut := runCLI(t, "", append([]string{"--addr", s.URL}, args...)...)
		expectCode(t, code, 2, errOut)
	}
	if s.total() != before {
		t.Errorf("refused notes commands sent requests")
	}
}
