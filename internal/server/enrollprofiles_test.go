package server

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"droidyard/internal/enrollprofiles"
)

// fakeEnrollToken is a made-up token. Tests check that it never leaves the server.
const fakeEnrollToken = "TESTTOKEN12345678"

// enrollCall sends a request through the dashboard guard with the dashboard token.
func enrollCall(t *testing.T, m *Manager, dash, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return callFrom(t, m, remoteHost, method, path, body, bearer(dash))
}

// createEnrollProfile creates a profile through the route and returns its id.
func createEnrollProfile(t *testing.T, m *Manager, dash, name, token string) string {
	t.Helper()
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", fmt.Sprintf(`{"name":%q,"token":%q}`, name, token))
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	decode(t, rec, &out)
	if !strings.HasPrefix(out.ID, "p-") || out.Name != name {
		t.Fatalf("create answer %+v", out)
	}
	return out.ID
}

// listedEnrollProfiles returns GET /api/enroll-profiles as a raw body and as names.
func listedEnrollProfiles(t *testing.T, m *Manager, dash string) (string, []string) {
	t.Helper()
	rec := enrollCall(t, m, dash, http.MethodGet, "/api/enroll-profiles", "")
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Profiles []struct {
			Name string `json:"name"`
		} `json:"profiles"`
	}
	decode(t, rec, &out)
	names := []string{}
	for _, p := range out.Profiles {
		names = append(names, p.Name)
	}
	return rec.Body.String(), names
}

func TestEnrollProfileCreateAndListShowToken(t *testing.T) {
	var logs bytes.Buffer
	prevLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prevLog)

	m, dash := newProtected(t)
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Corp","token":"`+fakeEnrollToken+`"}`)
	wantStatus(t, rec, http.StatusOK)
	var created struct {
		Token string `json:"token"`
	}
	decode(t, rec, &created)
	if created.Token != fakeEnrollToken {
		t.Errorf("create answer token = %q, want the stored token", created.Token)
	}

	body, names := listedEnrollProfiles(t, m, dash)
	if !strings.Contains(body, `"token":"`+fakeEnrollToken+`"`) {
		t.Errorf("list does not show the token: %s", body)
	}
	if len(names) != 1 || names[0] != "Corp" {
		t.Errorf("list names = %v, want [Corp]", names)
	}
	var listed struct {
		Profiles []map[string]any `json:"profiles"`
	}
	decode(t, enrollCall(t, m, dash, http.MethodGet, "/api/enroll-profiles", ""), &listed)
	if len(listed.Profiles[0]) != 4 {
		t.Errorf("list entry has keys %v, want exactly id, name, token, createdAt", listed.Profiles[0])
	}

	// The token is kept on the server, in the file and in the stored profile.
	data, err := os.ReadFile(filepath.Join(m.root, enrollprofiles.FileName))
	if err != nil {
		t.Fatalf("read %s: %v", enrollprofiles.FileName, err)
	}
	if !strings.Contains(string(data), fakeEnrollToken) {
		t.Errorf("%s does not hold the token", enrollprofiles.FileName)
	}
	if p, ok := m.enrollProfile("corp"); !ok || p.Token != fakeEnrollToken {
		t.Errorf("enrollProfile(corp) = %+v, %v", p, ok)
	}
	if strings.Contains(logs.String(), fakeEnrollToken) {
		t.Errorf("the log holds the token: %s", logs.String())
	}
}

func TestEnrollProfileCreateFromLink(t *testing.T) {
	m, dash := newProtected(t)
	link := "https://enterprise.google.com/android/enroll?et=" + fakeEnrollToken + "&extra=1"
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Linked","token":"`+link+`"}`)
	wantStatus(t, rec, http.StatusOK)
	var created struct {
		Token string `json:"token"`
	}
	decode(t, rec, &created)
	if created.Token != fakeEnrollToken {
		t.Errorf("create from a link answered token %q, want the bare token", created.Token)
	}
	if p, ok := m.enrollProfile("Linked"); !ok || p.Token != fakeEnrollToken {
		t.Errorf("link did not store the token: %+v, %v", p, ok)
	}
}

func TestEnrollProfileUpdateKeepsOrReplacesToken(t *testing.T) {
	m, dash := newProtected(t)
	id := createEnrollProfile(t, m, dash, "Old", fakeEnrollToken)

	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/update", `{"id":"`+id+`","name":"New","token":""}`)
	wantStatus(t, rec, http.StatusOK)
	var kept struct {
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	decode(t, rec, &kept)
	if kept.Name != "New" || kept.Token != fakeEnrollToken {
		t.Errorf("update answer = %+v, want name New and the kept token", kept)
	}
	if p, ok := m.enrollProfile(id); !ok || p.Name != "New" || p.Token != fakeEnrollToken {
		t.Errorf("empty token update: %+v, %v; want name New and the old token", p, ok)
	}

	const newToken = "OTHERTOKEN987654"
	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/update", `{"id":"`+id+`","name":"New","token":"`+newToken+`"}`)
	wantStatus(t, rec, http.StatusOK)
	var replaced struct {
		Token string `json:"token"`
	}
	decode(t, rec, &replaced)
	if replaced.Token != newToken {
		t.Errorf("update answer token = %q, want the new token", replaced.Token)
	}
	if p, ok := m.enrollProfile(id); !ok || p.Token != newToken {
		t.Errorf("token update: %+v, %v; want the new token", p, ok)
	}

	wantStatus(t, enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/update", `{"id":"p-00000000","name":"X","token":""}`), http.StatusNotFound)
}

func TestEnrollProfileDeleteAndUnknownIs404(t *testing.T) {
	m, dash := newProtected(t)
	id := createEnrollProfile(t, m, dash, "Gone", fakeEnrollToken)
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/delete", `{"id":"`+id+`"}`)
	wantStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"deleted":true}` {
		t.Errorf("delete answer = %s", got)
	}
	body, names := listedEnrollProfiles(t, m, dash)
	if len(names) != 0 || !strings.Contains(body, `"profiles":[]`) {
		t.Errorf("after delete list = %s, want an empty array", body)
	}
	wantStatus(t, enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/delete", `{"id":"`+id+`"}`), http.StatusNotFound)
}

func TestEnrollProfileDuplicateNameIs409(t *testing.T) {
	m, dash := newProtected(t)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"corp","token":"ANOTHERTOKEN1234"}`)
	wantStatus(t, rec, http.StatusConflict)

	other := createEnrollProfile(t, m, dash, "Other", "ANOTHERTOKEN1234")
	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/update", `{"id":"`+other+`","name":"CORP","token":""}`)
	wantStatus(t, rec, http.StatusConflict)
}

func TestEnrollProfileBadInputIs400WithoutEcho(t *testing.T) {
	m, dash := newProtected(t)
	// A link on another host carries a real-looking token. The answer must not repeat it.
	evil := "https://evil.example.com/android/enroll?et=" + fakeEnrollToken
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Evil","token":"`+evil+`"}`)
	wantStatus(t, rec, http.StatusBadRequest)
	if strings.Contains(rec.Body.String(), fakeEnrollToken) || strings.Contains(rec.Body.String(), "evil.example.com") {
		t.Errorf("bad link answer echoes the input: %s", rec.Body.String())
	}

	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Short","token":"ab!"}`)
	wantStatus(t, rec, http.StatusBadRequest)
	if strings.Contains(rec.Body.String(), "ab!") {
		t.Errorf("bad token answer echoes the input: %s", rec.Body.String())
	}

	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Broken","token":`)
	wantStatus(t, rec, http.StatusBadRequest)

	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"   ","token":"`+fakeEnrollToken+`"}`)
	wantStatus(t, rec, http.StatusBadRequest)

	if _, names := listedEnrollProfiles(t, m, dash); len(names) != 0 {
		t.Errorf("rejected creates left profiles %v", names)
	}
}

func TestEnrollProfileLimitIs50(t *testing.T) {
	m, dash := newProtected(t)
	for i := 0; i < enrollprofiles.MaxProfiles; i++ {
		createEnrollProfile(t, m, dash, fmt.Sprintf("Server %02d", i), fakeEnrollToken)
	}
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"One too many","token":"`+fakeEnrollToken+`"}`)
	wantStatus(t, rec, http.StatusConflict)
}

func TestEnrollProfileFileModeIs0600(t *testing.T) {
	m, dash := newProtected(t)
	createEnrollProfile(t, m, dash, "Mode", fakeEnrollToken)
	info, err := os.Stat(filepath.Join(m.root, enrollprofiles.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file mode = %o, want 600", perm)
	}
}

func TestEnrollProfileDamagedFileIsMovedAsideAndStartsEmpty(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, enrollprofiles.FileName)
	// The damaged text holds what looks like a token: it must not reach the log.
	if err := os.WriteFile(path, []byte(`[{"token":"`+fakeEnrollToken+`" broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	prevLog := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(prevLog)

	m, err := New(Options{Root: root})
	if err != nil {
		t.Fatalf("New with a damaged enroll-profiles.json: %v", err)
	}
	if _, err := os.Stat(path + ".damaged"); err != nil {
		t.Errorf("damaged file was not moved aside: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("damaged file is still in place: %v", err)
	}
	if strings.Contains(logs.String(), fakeEnrollToken) {
		t.Errorf("the log holds the token from the damaged file: %s", logs.String())
	}
	if got := m.profiles; len(got) != 0 {
		t.Errorf("damaged file loaded %d profiles, want 0", len(got))
	}
	// The store is usable again: a create answers 200 with a dashboard token.
	rec := callFrom(t, m, remoteHost, http.MethodPost, "/api/auth/token", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct{ Token string }
	decode(t, rec, &out)
	createEnrollProfile(t, m, out.Token, "After", fakeEnrollToken)
}

func TestEnrollProfileRestartReloadsList(t *testing.T) {
	m, dash := newProtected(t)
	createEnrollProfile(t, m, dash, "Persisted", fakeEnrollToken)

	m2, err := New(Options{Root: m.root})
	if err != nil {
		t.Fatalf("New on the same root: %v", err)
	}
	p, ok := m2.enrollProfile("persisted")
	if !ok || p.Token != fakeEnrollToken {
		t.Fatalf("second manager: enrollProfile = %+v, %v", p, ok)
	}
	if _, names := listedEnrollProfiles(t, m2, dash); len(names) != 1 || names[0] != "Persisted" {
		t.Errorf("second manager lists %v, want [Persisted]", names)
	}
}

func TestEnrollProfileSaveFailureKeepsOldList(t *testing.T) {
	m, dash := newProtected(t)
	id := createEnrollProfile(t, m, dash, "Keep", fakeEnrollToken)

	// A directory where the file should be makes the atomic rename fail.
	path := filepath.Join(m.root, enrollprofiles.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)

	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Second","token":"ANOTHERTOKEN1234"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("create with a failing save: got %d, want 500", rec.Code)
	}
	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/update", `{"id":"`+id+`","name":"Renamed","token":""}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("update with a failing save: got %d, want 500", rec.Code)
	}
	rec = enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/delete", `{"id":"`+id+`"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("delete with a failing save: got %d, want 500", rec.Code)
	}
	if _, names := listedEnrollProfiles(t, m, dash); len(names) != 1 || names[0] != "Keep" {
		t.Errorf("after failed saves list = %v, want [Keep]", names)
	}
	if p, ok := m.enrollProfile(id); !ok || p.Token != fakeEnrollToken || p.Name != "Keep" {
		t.Errorf("after failed saves profile = %+v, %v; want the old one", p, ok)
	}
}

func TestEnrollProfileLookupReturnsCopy(t *testing.T) {
	m, dash := newProtected(t)
	id := createEnrollProfile(t, m, dash, "Copy", fakeEnrollToken)
	p, ok := m.enrollProfile(id)
	if !ok {
		t.Fatal("enrollProfile by id: not found")
	}
	wantStatus(t, enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles/delete", `{"id":"`+id+`"}`), http.StatusOK)
	// A run that already holds the profile keeps its token after the delete.
	if p.Token != fakeEnrollToken {
		t.Errorf("copy lost its token after delete")
	}
	if _, ok := m.enrollProfile("Copy"); ok {
		t.Error("deleted profile still found by name")
	}
	if _, ok := m.enrollProfile("  "); ok {
		t.Error("blank key found a profile")
	}
}

// TestEnrollProfileErrorsAndLogNeverHoldToken: the refusals (400, 404, 409) and
// a failed save (500) answer without the token, and no log line carries it.
// Only the answers that show a profile (create, update, list) carry the token.
func TestEnrollProfileErrorsAndLogNeverHoldToken(t *testing.T) {
	const otherToken = "ANOTHERTOKEN1234"
	m, dash := newProtected(t)
	logs := captureEnrollLog(t)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	other := createEnrollProfile(t, m, dash, "Other", otherToken)

	refusals := []struct {
		name, path, body string
		status           int
	}{
		{"bad link", "/api/enroll-profiles", `{"name":"Evil","token":"https://evil.example.com/android/enroll?et=` + fakeEnrollToken + `"}`, http.StatusBadRequest},
		{"bad JSON", "/api/enroll-profiles", `{"name":"Corp","token":"` + fakeEnrollToken + `"`, http.StatusBadRequest},
		{"duplicate name", "/api/enroll-profiles", `{"name":"corp","token":"` + fakeEnrollToken + `"}`, http.StatusConflict},
		{"update to a taken name", "/api/enroll-profiles/update", `{"id":"` + other + `","name":"CORP","token":""}`, http.StatusConflict},
		{"update unknown id", "/api/enroll-profiles/update", `{"id":"p-00000000","name":"X","token":"` + fakeEnrollToken + `"}`, http.StatusNotFound},
		{"delete unknown id", "/api/enroll-profiles/delete", `{"id":"p-00000000"}`, http.StatusNotFound},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			rec := enrollCall(t, m, dash, http.MethodPost, c.path, c.body)
			wantStatus(t, rec, c.status)
			if strings.Contains(rec.Body.String(), fakeEnrollToken) {
				t.Errorf("%d answer holds the token: %s", c.status, rec.Body.String())
			}
		})
	}

	// A failed save answers 500. The save error text must not carry the token.
	path := filepath.Join(m.root, enrollprofiles.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	rec := enrollCall(t, m, dash, http.MethodPost, "/api/enroll-profiles", `{"name":"Second","token":"`+otherToken+`"}`)
	wantStatus(t, rec, http.StatusInternalServerError)
	if strings.Contains(rec.Body.String(), fakeEnrollToken) || strings.Contains(rec.Body.String(), otherToken) {
		t.Errorf("500 answer holds a token: %s", rec.Body.String())
	}

	if out := logs.String(); strings.Contains(out, fakeEnrollToken) || strings.Contains(out, otherToken) {
		t.Errorf("the log holds a token:\n%s", out)
	}
}

// TestEnrollProfileTaskFieldNeverHoldsToken: an enrollment started from a
// profile queues a task whose answer, list and error never carry the token. The
// log does not either. The profile itself is listed with the token, as before.
func TestEnrollProfileTaskFieldNeverHoldsToken(t *testing.T) {
	for _, c := range []struct {
		name, logResult, wantState string
	}{
		{"success", enrollSuccessLog, taskDone},
		{"failure", enrollFailureLog, taskError},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := newEnrollDeviceFake(c.logResult, false)
			m, dash := enrollDeviceManager(t, fake)
			logs := captureEnrollLog(t)
			createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)

			rec := postDeviceEnroll(t, m, dash, `{"id":"d-play01","profile":"Corp"}`)
			wantStatus(t, rec, http.StatusAccepted)
			if strings.Contains(rec.Body.String(), fakeEnrollToken) {
				t.Errorf("accepted answer holds the token: %s", rec.Body.String())
			}
			tk := decodeTask(t, rec)
			done := waitForTask(t, m, tk.ID, c.wantState)
			if strings.Contains(done.Error, fakeEnrollToken) || strings.Contains(done.Label, fakeEnrollToken) {
				t.Errorf("task holds the token: label %q, error %q", done.Label, done.Error)
			}
			if body := tasksBody(t, m, dash); strings.Contains(body, fakeEnrollToken) {
				t.Errorf("task list holds the token: %s", body)
			}
			if out := logs.String(); strings.Contains(out, fakeEnrollToken) {
				t.Errorf("the log holds the token:\n%s", out)
			}
		})
	}
}

// TestEnrollProfileRoutesRefuseAgentTokens: an agent token cannot list, create,
// update or delete profiles, and the refusal does not echo a token.
func TestEnrollProfileRoutesRefuseAgentTokens(t *testing.T) {
	m, dash := newProtected(t)
	createEnrollProfile(t, m, dash, "Corp", fakeEnrollToken)
	agent := createAgentToken(t, m, dash, "ci")

	routes := []struct {
		method, path, body string
	}{
		{http.MethodGet, "/api/enroll-profiles", ""},
		{http.MethodPost, "/api/enroll-profiles", `{"name":"Agent","token":"ANOTHERTOKEN1234"}`},
		{http.MethodPost, "/api/enroll-profiles/update", `{"id":"p-00000000","name":"X","token":""}`},
		{http.MethodPost, "/api/enroll-profiles/delete", `{"id":"p-00000000"}`},
	}
	for _, r := range routes {
		rec := callFrom(t, m, remoteHost, r.method, r.path, r.body, bearer(agent))
		wantStatus(t, rec, http.StatusUnauthorized)
		if strings.Contains(rec.Body.String(), fakeEnrollToken) {
			t.Errorf("%s %s refused an agent token with the profile token in the answer: %s", r.method, r.path, rec.Body.String())
		}
	}
	if _, names := listedEnrollProfiles(t, m, dash); len(names) != 1 || names[0] != "Corp" {
		t.Errorf("agent requests changed the profiles: %v", names)
	}
}
