package server

import (
	"net/http"
	"testing"
)

func TestProfilesListsTheCatalog(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodGet, "/api/profiles", "", nil)
	wantStatus(t, rec, http.StatusOK)

	var body struct {
		Profiles []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Width   int    `json:"width"`
			Height  int    `json:"height"`
			Density int    `json:"density"`
		} `json:"profiles"`
	}
	decode(t, rec, &body)
	if len(body.Profiles) == 0 {
		t.Fatal("no profiles")
	}
	first := body.Profiles[0]
	if first.ID != "pixel_6" || first.Name != "Pixel 6" || first.Width != 1080 || first.Height != 2400 || first.Density != 420 {
		t.Errorf("first profile: %+v", first)
	}
}

func TestProfilesRejectsOtherMethods(t *testing.T) {
	m := newTestManager(t)
	rec := call(t, m, http.MethodPost, "/api/profiles", "{}", nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status %d, want 405", rec.Code)
	}
}
