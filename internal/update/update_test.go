package update

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	droidyard "droidyard"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"2.36.0", "2.35.0", true},
		{"2.35.0", "2.35.0", false},
		{"2.35.0", "2.36.1", false},
		{"2.35.1", "tart 2.35.0", true},
		{"v1.55", "1.55-dev19", true},
		{"v1.54", "1.55-dev19", false},
		{"v1.55", "1.55", false},
		{"v1.55.1", "1.55", true},
		{"v1.56-dev1", "1.55", true},
		{"garbage", "1.55", false},
		{"2.36.0", "", false},
		{"v1.0.3", "1.0.2", true},
		{"1.0.2", "1.0.2", false},
		{"1.0.2", "1.0.2-dev1", true},
		{"1.0.2-dev1", "1.0.2", false},
		{"1.0.10", "1.0.9", true},
		{"garbage", "1.0.2", false},
	}
	for _, c := range cases {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.latest, c.current, got, c.want)
		}
	}
}

func TestFetchLatestReleaseReadsTagName(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") == "" {
			t.Error("missing User-Agent")
		}
		w.Write([]byte(`{"tag_name":"v9.9","name":"ignored"}`))
	}))
	defer srv.Close()
	got, err := FetchLatestRelease(srv.URL)
	if err != nil || got != "v9.9" {
		t.Fatalf("FetchLatestRelease = %q, %v", got, err)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer bad.Close()
	if _, err := FetchLatestRelease(bad.URL); err == nil {
		t.Fatal("expected an error for a non-200 response")
	}
}

func TestFetchLatestReleaseOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name":"v1.0.3"}`))
	}))
	defer srv.Close()
	got, err := FetchLatestRelease(srv.URL)
	if err != nil {
		t.Fatalf("FetchLatestRelease error: %v", err)
	}
	if got != "v1.0.3" {
		t.Fatalf("FetchLatestRelease = %q, want %q", got, "v1.0.3")
	}
}

func TestFetchLatestRelease404IsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	if _, err := FetchLatestRelease(srv.URL); err == nil {
		t.Fatal("expected an error for a 404 response")
	}
}

func TestFetchLatestReleaseBadJSONIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"tag_name": `))
	}))
	defer srv.Close()
	if _, err := FetchLatestRelease(srv.URL); err == nil {
		t.Fatal("expected an error for malformed JSON")
	}
}

func TestFetchLatestReleaseEmptyTagIsError(t *testing.T) {
	for _, body := range []string{`{"tag_name":""}`, `{"tag_name":"   "}`, `{"name":"no tag"}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(body))
		}))
		_, err := FetchLatestRelease(srv.URL)
		srv.Close()
		if err == nil {
			t.Errorf("body %s: expected an error for an empty tag_name", body)
		}
	}
}

func TestFetchLatestReleaseSendsHeaders(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got, want := r.Header.Get("User-Agent"), "droidyard/"+droidyard.Version; got != want {
			t.Errorf("User-Agent = %q, want %q", got, want)
		}
		if got, want := r.Header.Get("Accept"), "application/vnd.github+json"; got != want {
			t.Errorf("Accept = %q, want %q", got, want)
		}
		w.Write([]byte(`{"tag_name":"v1.0.3"}`))
	}))
	defer srv.Close()
	if _, err := FetchLatestRelease(srv.URL); err != nil {
		t.Fatalf("FetchLatestRelease error: %v", err)
	}
}

func TestNewView(t *testing.T) {
	cases := []struct {
		name          string
		latestTag     string
		current       string
		dismissed     string
		wantLatest    string
		wantAvailable bool
		wantURL       string
	}{
		{"newer tag offered", "v1.0.3", "1.0.2", "", "1.0.3", true, ReleasePage},
		{"same version not offered", "v1.0.2", "1.0.2", "", "1.0.2", false, ReleasePage},
		{"dev build sees final release", "v1.0.2", "1.0.2-dev1", "", "1.0.2", true, ReleasePage},
		{"dev tag is older than final release", "1.0.2-dev1", "1.0.2", "", "1.0.2-dev1", false, ReleasePage},
		{"dismissed tag hidden", "v1.0.3", "1.0.2", "v1.0.3", "1.0.3", false, ReleasePage},
		{"other dismissed tag does not hide", "v1.0.3", "1.0.2", "v1.0.4", "1.0.3", true, ReleasePage},
		{"no tag gives empty view", "", "1.0.2", "", "", false, ""},
		{"no tag and dismissed gives empty view", "", "1.0.2", "v1.0.3", "", false, ""},
		{"garbage latest is not available", "garbage", "1.0.2", "", "garbage", false, ReleasePage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := NewView(c.latestTag, c.current, c.dismissed)
			if got.Latest != c.wantLatest {
				t.Errorf("Latest = %q, want %q", got.Latest, c.wantLatest)
			}
			if got.Available != c.wantAvailable {
				t.Errorf("Available = %v, want %v", got.Available, c.wantAvailable)
			}
			if got.URL != c.wantURL {
				t.Errorf("URL = %q, want %q", got.URL, c.wantURL)
			}
		})
	}
}

func TestNewViewStripsLeadingV(t *testing.T) {
	if got := NewView("v1.0.3", "1.0.2", "").Latest; strings.HasPrefix(got, "v") {
		t.Fatalf("Latest = %q, want no leading v", got)
	}
}
