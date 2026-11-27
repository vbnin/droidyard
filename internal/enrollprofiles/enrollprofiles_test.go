package enrollprofiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeToken is a made-up token for tests. Never use a real one here.
const fakeToken = "TESTTOKEN12345678"

func TestExtractTokenAcceptsBareAndTrimmed(t *testing.T) {
	cases := map[string]string{
		"bare":            fakeToken,
		"spaces":          "   " + fakeToken + "  \n",
		"double quotes":   `"` + fakeToken + `"`,
		"single quotes":   `'` + fakeToken + `'`,
		"lowercase":       "testtoken12345678",
		"dash and under":  "abc-def_1234",
		"quotes + spaces": `  "  ` + fakeToken + `  "  `,
	}
	for name, in := range cases {
		got, err := ExtractToken(in)
		if err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
			continue
		}
		want := strings.Trim(in, " \n\"'")
		if got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestExtractTokenFromLink(t *testing.T) {
	link := "https://enterprise.google.com/android/enroll?et=" + fakeToken
	got, err := ExtractToken(link)
	if err != nil || got != fakeToken {
		t.Fatalf("link: got %q, %v; want %q", got, err, fakeToken)
	}
	// Extra query parameters are fine; only et is used.
	extra := "https://enterprise.google.com/android/enroll?foo=1&et=" + fakeToken + "&bar=2"
	got, err = ExtractToken(extra)
	if err != nil || got != fakeToken {
		t.Fatalf("link with extra params: got %q, %v; want %q", got, err, fakeToken)
	}
	// Quoted link with spaces.
	quoted := `"  ` + link + `  "`
	got, err = ExtractToken(quoted)
	if err != nil || got != fakeToken {
		t.Fatalf("quoted link: got %q, %v; want %q", got, err, fakeToken)
	}
}

func TestExtractTokenRejectsOtherHosts(t *testing.T) {
	bad := []string{
		"https://evil.example.com/android/enroll?et=" + fakeToken,
		"https://enterprise.google.com.evil.example/android/enroll?et=" + fakeToken,
		"https://enterprise.google.com/android/other?et=" + fakeToken,
		"http://enterprise.google.com/android/enroll?et=" + fakeToken,
		"https://enterprise.google.com/android/enroll",
		"https://enterprise.google.com/android/enroll?et=",
		"enterprise.google.com/android/enroll?et=" + fakeToken,
	}
	for _, in := range bad {
		if _, err := ExtractToken(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
}

func TestExtractTokenRejectsBadTokens(t *testing.T) {
	bad := []string{
		"",
		"   ",
		`""`,
		"short1",                 // 6 characters
		strings.Repeat("a", 129), // too long
		"has space inside 12345", // space
		"bad!char12345678",       // punctuation
		"dot.dot.dot.12345",      // dot
	}
	for _, in := range bad {
		if _, err := ExtractToken(in); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	if _, err := ExtractToken(strings.Repeat("a", 128)); err != nil {
		t.Errorf("128 characters should pass: %v", err)
	}
	if _, err := ExtractToken(strings.Repeat("a", 8)); err != nil {
		t.Errorf("8 characters should pass: %v", err)
	}
}

func TestErrorsNeverContainInput(t *testing.T) {
	inputs := []string{
		"bad!tokenSECRET",
		"https://evil.example.com/android/enroll?et=SECRETTOKEN123",
		"https://enterprise.google.com/android/enroll?et=SEC RET",
	}
	for _, in := range inputs {
		_, err := ExtractToken(in)
		if err == nil {
			t.Fatalf("accepted %q", in)
		}
		for _, part := range []string{"SECRET", "bad!", "evil.example"} {
			if strings.Contains(err.Error(), part) {
				t.Errorf("error %q repeats input part %q", err, part)
			}
		}
	}
	list := []Profile{{ID: "p-1", Name: "A", Token: fakeToken}}
	_, _, err := Add(list, "B", "bad!tokenSECRET")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("Add error leaks input: %v", err)
	}
	_, err = Update(list, "p-1", "A", "bad!tokenSECRET")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("Update error leaks input: %v", err)
	}
}

func TestValidName(t *testing.T) {
	got, err := ValidName("  Corp VPN  ")
	if err != nil || got != "Corp VPN" {
		t.Fatalf("trimmed name: got %q, %v", got, err)
	}
	if _, err := ValidName("   "); err == nil {
		t.Error("blank name accepted")
	}
	if _, err := ValidName(strings.Repeat("x", 65)); err == nil {
		t.Error("65-character name accepted")
	}
	if _, err := ValidName(strings.Repeat("x", 64)); err != nil {
		t.Errorf("64-character name rejected: %v", err)
	}
	if _, err := ValidName("bad\tname"); err == nil {
		t.Error("control character accepted")
	}
	// 64 runes, each 3 bytes: a byte count would wrongly reject it.
	if _, err := ValidName(strings.Repeat("é", 64)); err != nil {
		t.Errorf("64 accented runes rejected: %v", err)
	}
}

func TestLink(t *testing.T) {
	want := "https://enterprise.google.com/android/enroll?et=" + fakeToken
	if got := Link(fakeToken); got != want {
		t.Errorf("Link: got %q, want %q", got, want)
	}
	// The built link must extract back to the same token.
	got, err := ExtractToken(Link(fakeToken))
	if err != nil || got != fakeToken {
		t.Errorf("round trip: got %q, %v", got, err)
	}
}

func TestAddAndFind(t *testing.T) {
	list, p, err := Add(nil, "Corp", fakeToken)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if len(list) != 1 || p.Name != "Corp" || p.Token != fakeToken || !strings.HasPrefix(p.ID, "p-") || len(p.ID) != 10 {
		t.Fatalf("unexpected profile %+v", p)
	}
	if p.CreatedAt.IsZero() {
		t.Error("CreatedAt not set")
	}
	if got, ok := Find(list, "corp"); !ok || got.ID != p.ID {
		t.Errorf("Find by name ignoring case: %+v, %v", got, ok)
	}
	if got, ok := Find(list, " "+p.ID+" "); !ok || got.ID != p.ID {
		t.Errorf("Find by id: %+v, %v", got, ok)
	}
	if _, ok := Find(list, "nope"); ok {
		t.Error("Find matched a missing name")
	}
	if _, ok := Find(list, "  "); ok {
		t.Error("Find matched an empty key")
	}
}

func TestAddRejectsDuplicateNameIgnoringCase(t *testing.T) {
	list, _, err := Add(nil, "A", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Add(list, "a", "OTHERTOKEN1234"); err == nil {
		t.Error("duplicate name 'a' after 'A' accepted")
	}
	if _, _, err := Add(list, "B", "OTHERTOKEN1234"); err != nil {
		t.Errorf("distinct name rejected: %v", err)
	}
}

func TestAddLimitsToMaxProfiles(t *testing.T) {
	var list []Profile
	for i := 0; i < MaxProfiles; i++ {
		var err error
		list, _, err = Add(list, "name"+strings.Repeat("x", i), fakeToken)
		if err != nil {
			t.Fatalf("profile %d: %v", i, err)
		}
	}
	if _, _, err := Add(list, "one more", fakeToken); err == nil {
		t.Errorf("profile %d accepted", MaxProfiles+1)
	}
}

func TestAddDoesNotChangeInput(t *testing.T) {
	list, _, err := Add(nil, "A", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	before := len(list)
	if _, _, err := Add(list, "B", "OTHERTOKEN1234"); err != nil {
		t.Fatal(err)
	}
	if len(list) != before {
		t.Errorf("Add changed the caller's slice length: %d -> %d", before, len(list))
	}
}

func TestUpdateRenamesAndKeepsTokenWhenEmpty(t *testing.T) {
	list, p, err := Add(nil, "Old", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Update(list, p.ID, "New", "")
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	got, ok := Find(out, p.ID)
	if !ok || got.Name != "New" || got.Token != fakeToken {
		t.Errorf("after rename: %+v, %v", got, ok)
	}
	if !got.CreatedAt.Equal(p.CreatedAt) {
		t.Errorf("CreatedAt changed on update")
	}
	if list[0].Name != "Old" {
		t.Error("Update changed the caller's slice")
	}
	out, err = Update(out, p.ID, "New", "  \n ")
	if err != nil {
		t.Fatalf("whitespace-only token: %v", err)
	}
	if got, _ := Find(out, p.ID); got.Token != fakeToken {
		t.Errorf("whitespace-only token replaced the saved one")
	}
	out, err = Update(out, p.ID, "New", "NEWTOKEN123456")
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	if got, _ := Find(out, p.ID); got.Token != "NEWTOKEN123456" {
		t.Errorf("token not replaced: %q", got.Token)
	}
}

func TestUpdateRejectsDuplicateAndMissing(t *testing.T) {
	list, a, err := Add(nil, "A", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	list, _, err = Add(list, "B", "OTHERTOKEN1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Update(list, a.ID, "b", ""); err == nil {
		t.Error("rename to another profile's name accepted")
	}
	if _, err := Update(list, a.ID, "A", ""); err != nil {
		t.Errorf("keeping own name rejected: %v", err)
	}
	if _, err := Update(list, "p-missing", "X", ""); err == nil {
		t.Error("missing id accepted")
	}
}

func TestRemove(t *testing.T) {
	list, a, err := Add(nil, "A", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	list, b, err := Add(list, "B", "OTHERTOKEN1234")
	if err != nil {
		t.Fatal(err)
	}
	out, err := Remove(list, a.ID)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(out) != 1 || out[0].ID != b.ID {
		t.Errorf("after remove: %+v", out)
	}
	if len(list) != 2 {
		t.Error("Remove changed the caller's slice")
	}
	if _, err := Remove(out, a.ID); err == nil {
		t.Error("removing a missing id succeeded")
	}
}

func TestLoadMissingFileGivesEmptyList(t *testing.T) {
	list, err := Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if list == nil || len(list) != 0 {
		t.Errorf("got %#v, want empty non-nil slice", list)
	}
}

func TestSaveLoadRoundTripAndMode(t *testing.T) {
	dir := t.TempDir()
	list, p, err := Add(nil, "Corp", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(dir, list); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("file mode %o, want 600", mode)
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got) != 1 || got[0].ID != p.ID || got[0].Name != "Corp" || got[0].Token != fakeToken {
		t.Errorf("round trip: %+v", got)
	}
	if !got[0].CreatedAt.Equal(p.CreatedAt) {
		t.Errorf("CreatedAt round trip: %v vs %v", got[0].CreatedAt, p.CreatedAt)
	}
	// The file uses the JSON keys from the plan.
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	var keys []map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "name", "token", "createdAt"} {
		if _, ok := keys[0][k]; !ok {
			t.Errorf("saved file lacks key %q", k)
		}
	}
}

func TestSaveNilListWritesEmptyArray(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != "[]" {
		t.Errorf("nil list saved as %q", raw)
	}
}

func TestLoadDamagedFileWrapsJSONError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	if err == nil {
		t.Fatal("damaged file loaded without error")
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Errorf("error does not wrap *json.SyntaxError: %v", err)
	}
}

func TestNewIDIsUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := NewID()
		if err != nil {
			t.Fatal(err)
		}
		if len(id) != 10 || !strings.HasPrefix(id, "p-") {
			t.Fatalf("bad id %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestValidNameRejectsInvisibleFormatCharacters(t *testing.T) {
	bad := []string{
		"a\u200Bb",   // zero-width space in the middle
		"\u202Eabc",  // right-to-left override at the start
		"\uFEFFname", // byte order mark
		"name\u2060", // word joiner at the end
		"\u200B",     // only an invisible character
	}
	for _, in := range bad {
		if _, err := ValidName(in); err == nil {
			t.Errorf("ValidName accepted %q", in)
		}
	}
	if _, err := ValidName("Corp VPN"); err != nil {
		t.Errorf("plain name rejected: %v", err)
	}
}

func TestValidNameRejectsProfileIDShape(t *testing.T) {
	bad := []string{
		"p-0123abcd",
		"P-0123ABCD",
		"p-0123ABCD",
		"  p-0123abcd  ", // trimmed first, so still an id shape
	}
	for _, in := range bad {
		if _, err := ValidName(in); err == nil {
			t.Errorf("ValidName accepted id-shaped name %q", in)
		}
		if _, _, err := Add(nil, in, fakeToken); err == nil {
			t.Errorf("Add accepted id-shaped name %q", in)
		}
	}
	list, p, err := Add(nil, "Corp", fakeToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Update(list, p.ID, "p-0123abcd", ""); err == nil {
		t.Error("Update accepted an id-shaped name")
	}
	// Near misses are ordinary names: wrong length, or not hex.
	near := []string{"p-0123abc", "p-0123abcg", "p-0123abcd-x", "pp-0123abcd", "p0123abcd"}
	for _, in := range near {
		if _, err := ValidName(in); err != nil {
			t.Errorf("ValidName rejected %q, which is not an id shape: %v", in, err)
		}
	}
}

func TestValidProfile(t *testing.T) {
	good := Profile{ID: "p-0123abcd", Name: "Corp", Token: fakeToken}
	if err := Valid(good); err != nil {
		t.Errorf("valid profile rejected: %v", err)
	}
	bad := map[string]Profile{
		"empty name":         {ID: "p-0123abcd", Name: "", Token: fakeToken},
		"padded name":        {ID: "p-0123abcd", Name: " Corp ", Token: fakeToken},
		"invisible char":     {ID: "p-0123abcd", Name: "Co\u200Brp", Token: fakeToken},
		"id-shaped name":     {ID: "p-0123abcd", Name: "p-0123abcd", Token: fakeToken},
		"token with space":   {ID: "p-0123abcd", Name: "Corp", Token: "has space inside 12345"},
		"token too short":    {ID: "p-0123abcd", Name: "Corp", Token: "short1"},
		"token too long":     {ID: "p-0123abcd", Name: "Corp", Token: strings.Repeat("a", 129)},
		"empty token":        {ID: "p-0123abcd", Name: "Corp", Token: ""},
		"token with symbols": {ID: "p-0123abcd", Name: "Corp", Token: "bad!char12345678"},
	}
	for name, p := range bad {
		if err := Valid(p); err == nil {
			t.Errorf("%s: Valid accepted %+v", name, p)
		}
	}
}

func TestValidErrorNeverContainsToken(t *testing.T) {
	p := Profile{ID: "p-0123abcd", Name: "Corp", Token: "bad!tokenSECRET"}
	err := Valid(p)
	if err == nil {
		t.Fatal("bad token accepted")
	}
	if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "bad!") {
		t.Errorf("Valid error repeats the token: %v", err)
	}
}

func TestLoadKeepsInvalidProfilesForValid(t *testing.T) {
	dir := t.TempDir()
	raw := `[{"id":"p-0123abcd","name":"Co\u200Brp","token":"` + fakeToken + `","createdAt":"2026-11-26T10:00:00Z"},` +
		`{"id":"p-0123abce","name":"Good","token":"bad!tokenSECRET","createdAt":"2026-11-26T10:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed on invalid profiles: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("Load dropped profiles: got %d, want 2", len(list))
	}
	if Valid(list[0]) == nil {
		t.Error("Valid accepted a name with an invisible character")
	}
	if Valid(list[1]) == nil {
		t.Error("Valid accepted a bad token")
	}
}
