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

	"droidyard/internal/enrollprofiles"
)

// Enrollment profiles are the BYOD tokens that enroll Google Play devices. The
// dashboard guard protects the routes that list, add, edit and delete them.
// The tokens are stored in enroll-profiles.json. The dashboard shows them, so
// the list, create and update answers carry the token. Agent tokens cannot reach
// these routes. The log, the error text and the task text never carry a token:
// they use the Server Name and the id only.

// enrollFileUnreadable is the 503 text while enroll-profiles.json could not be
// read at startup. Adding, editing and deleting profiles wait until someone
// fixes or removes it.
const enrollFileUnreadable = "the enrollment profile file could not be read; fix or remove it first"

// enrollLoadProblem describes a load error for the log without quoting the
// file. A JSON error can quote a byte of the file, and the file holds tokens.
func enrollLoadProblem(err error) string {
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return "the file is not valid JSON"
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return "the file does not have the expected shape"
	}
	return err.Error()
}

// quarantineDamagedEnrollProfiles moves a damaged enroll-profiles.json aside to
// enroll-profiles.json.damaged in root, replacing an older .damaged file. The
// server then starts with no profiles and the bad file stays for a look. loadErr
// is what enrollprofiles.Load returned. Only a parse error moves the file: one
// that cannot be read stays where it is. It returns the new path, or "" when
// nothing moved.
func quarantineDamagedEnrollProfiles(root string, loadErr error) (string, error) {
	if loadErr == nil {
		return "", nil
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if !errors.As(loadErr, &syntaxErr) && !errors.As(loadErr, &typeErr) {
		return "", nil
	}
	from := filepath.Join(root, enrollprofiles.FileName)
	to := from + ".damaged"
	if err := os.Rename(from, to); err != nil {
		return "", err
	}
	log.Printf("WARNING: enrollment profile file is damaged and was moved to %s; the server starts with no enrollment profiles: %s", to, enrollLoadProblem(loadErr))
	return to, nil
}

// loadEnrollProfiles reads enroll-profiles.json at startup. A damaged file is
// moved aside and the server starts empty. A file that cannot be read blocks
// saves until it is fixed.
func (m *Manager) loadEnrollProfiles(root string) {
	list, err := enrollprofiles.Load(root)
	if err == nil {
		m.profiles = list
		return
	}
	log.Printf("WARNING: enrollment profiles not loaded: %s", enrollLoadProblem(err))
	moved, qErr := quarantineDamagedEnrollProfiles(root, err)
	if qErr != nil {
		log.Printf("WARNING: enrollment profiles not moved aside: %v", qErr)
	}
	// A file moved to .damaged leaves a usable store. Anything else, such as a
	// read error or a failed move, keeps the file in place and blocks saves.
	if moved == "" {
		m.profLoadErr = err
	}
	m.profiles = []enrollprofiles.Profile{}
}

// enrollProfileView is one profile as the dashboard sees it: GET
// /api/enroll-profiles, and the answers to create and update. The token is
// there because the dashboard shows it for tracking.
type enrollProfileView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"createdAt"`
}

func viewOfEnrollProfile(p enrollprofiles.Profile) enrollProfileView {
	return enrollProfileView{ID: p.ID, Name: p.Name, Token: p.Token, CreatedAt: p.CreatedAt}
}

// enrollProfile returns the profile with that id or Server Name. The caller gets
// a copy, so a run that started with it keeps its token after a later delete.
func (m *Manager) enrollProfile(idOrName string) (enrollprofiles.Profile, bool) {
	m.profMu.Lock()
	defer m.profMu.Unlock()
	return enrollprofiles.Find(m.profiles, idOrName)
}

// enrollNameTaken reports whether another profile (not the one with skipID)
// uses the name, ignoring case.
func enrollNameTaken(list []enrollprofiles.Profile, name, skipID string) bool {
	for _, p := range list {
		if p.ID != skipID && strings.EqualFold(p.Name, name) {
			return true
		}
	}
	return false
}

// indexOfEnrollProfile returns the position of the profile with that id, or -1.
func indexOfEnrollProfile(list []enrollprofiles.Profile, id string) int {
	for i, p := range list {
		if p.ID == id {
			return i
		}
	}
	return -1
}

// decodeEnrollBody reads a small JSON body into v. It answers 400 itself and
// returns false when the body is not valid JSON. It does not echo the decoder's
// message, for the reason in enrollLoadProblem: the body may hold a token.
func decodeEnrollBody(w http.ResponseWriter, r *http.Request, v any) bool {
	limitRead(w)
	if err := decodeSmallJSON(w, r, v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return false
	}
	return true
}

// handleEnrollProfilesList serves GET /api/enroll-profiles.
func (m *Manager) handleEnrollProfilesList(w http.ResponseWriter, r *http.Request) {
	m.profMu.Lock()
	out := make([]enrollProfileView, 0, len(m.profiles))
	for _, p := range m.profiles {
		out = append(out, viewOfEnrollProfile(p))
	}
	m.profMu.Unlock()
	writeJSON(w, http.StatusOK, map[string][]enrollProfileView{"profiles": out})
}

// handleEnrollProfileCreate serves POST /api/enroll-profiles {"name","token"}.
// The token may be a bare token or an enrollment link. A save that fails leaves
// the old list in place.
func (m *Manager) handleEnrollProfileCreate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	if !decodeEnrollBody(w, r, &in) {
		return
	}
	m.profMu.Lock()
	defer m.profMu.Unlock()
	if m.profLoadErr != nil {
		writeError(w, http.StatusServiceUnavailable, enrollFileUnreadable)
		return
	}
	name, err := enrollprofiles.ValidName(in.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if enrollNameTaken(m.profiles, name, "") {
		writeError(w, http.StatusConflict, "another enrollment profile already uses the server name "+name)
		return
	}
	if len(m.profiles) >= enrollprofiles.MaxProfiles {
		writeError(w, http.StatusConflict, fmt.Sprintf("at most %d enrollment profiles are allowed: delete one first", enrollprofiles.MaxProfiles))
		return
	}
	next, p, err := enrollprofiles.Add(m.profiles, name, in.Token)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := enrollprofiles.Save(m.root, next); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the enrollment profiles: "+err.Error())
		return
	}
	m.profiles = next
	log.Printf("enrollment profile %q created", p.Name)
	writeJSON(w, http.StatusOK, viewOfEnrollProfile(p))
}

// handleEnrollProfileUpdate serves POST /api/enroll-profiles/update {"id","name",
// "token"}. An empty token keeps the saved one.
func (m *Manager) handleEnrollProfileUpdate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	if !decodeEnrollBody(w, r, &in) {
		return
	}
	m.profMu.Lock()
	defer m.profMu.Unlock()
	if m.profLoadErr != nil {
		writeError(w, http.StatusServiceUnavailable, enrollFileUnreadable)
		return
	}
	if indexOfEnrollProfile(m.profiles, in.ID) < 0 {
		writeError(w, http.StatusNotFound, "no enrollment profile with that id")
		return
	}
	name, err := enrollprofiles.ValidName(in.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if enrollNameTaken(m.profiles, name, in.ID) {
		writeError(w, http.StatusConflict, "another enrollment profile already uses the server name "+name)
		return
	}
	next, err := enrollprofiles.Update(m.profiles, in.ID, name, in.Token)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := enrollprofiles.Save(m.root, next); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the enrollment profiles: "+err.Error())
		return
	}
	m.profiles = next
	updated := next[indexOfEnrollProfile(next, in.ID)]
	log.Printf("enrollment profile %q updated", updated.Name)
	writeJSON(w, http.StatusOK, viewOfEnrollProfile(updated))
}

// handleEnrollProfileDelete serves POST /api/enroll-profiles/delete {"id"}. A
// device enrollment that already runs with the profile keeps its own copy of
// the token.
func (m *Manager) handleEnrollProfileDelete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decodeEnrollBody(w, r, &in) {
		return
	}
	m.profMu.Lock()
	defer m.profMu.Unlock()
	if m.profLoadErr != nil {
		writeError(w, http.StatusServiceUnavailable, enrollFileUnreadable)
		return
	}
	next, err := enrollprofiles.Remove(m.profiles, in.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := enrollprofiles.Save(m.root, next); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the enrollment profiles: "+err.Error())
		return
	}
	m.profiles = next
	log.Printf("enrollment profile %s deleted", in.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}
