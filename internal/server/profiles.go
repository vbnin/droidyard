package server

import (
	"net/http"

	"droidyard/internal/emulator"
)

// profileView is one hardware profile, as GET /api/profiles reports it.
type profileView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Density int    `json:"density"`
}

// handleProfiles serves GET /api/profiles from the emulator package's catalog.
func handleProfiles(w http.ResponseWriter, r *http.Request) {
	list := emulator.Profiles()
	out := make([]profileView, 0, len(list))
	for _, p := range list {
		out = append(out, profileView{
			ID:      p.ID,
			Name:    p.Name,
			Width:   p.Width,
			Height:  p.Height,
			Density: p.Density,
		})
	}
	writeJSON(w, http.StatusOK, map[string][]profileView{"profiles": out})
}
