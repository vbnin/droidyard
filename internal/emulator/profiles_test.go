package emulator

import "testing"

func TestProfileCatalog(t *testing.T) {
	all := Profiles()
	if len(all) < 10 {
		t.Fatalf("got %d profiles, want at least 10", len(all))
	}
	seen := map[string]bool{}
	for _, p := range all {
		if p.ID == "" || p.Name == "" {
			t.Errorf("profile %+v has an empty ID or name", p)
		}
		if seen[p.ID] {
			t.Errorf("duplicate profile ID %q", p.ID)
		}
		seen[p.ID] = true
		if p.Width <= 0 || p.Height <= 0 || p.Density <= 0 {
			t.Errorf("profile %q has a non-positive size or density: %+v", p.ID, p)
		}
	}
}

func TestProfileByID(t *testing.T) {
	p, ok := ProfileByID("pixel_6")
	if !ok || p.Width != 1080 || p.Height != 2400 || p.Density != 420 {
		t.Fatalf("ProfileByID(pixel_6) = %+v, %v", p, ok)
	}
	if _, ok := ProfileByID("no_such_device"); ok {
		t.Fatal("ProfileByID accepted an unknown ID")
	}
}

func TestProfilesReturnsCopy(t *testing.T) {
	a := Profiles()
	a[0].ID = "changed"
	if Profiles()[0].ID == "changed" {
		t.Fatal("Profiles() exposed the catalog slice")
	}
}
