package emulator

// Profile is a hardware profile for a new AVD. The ID is the device name the
// emulator knows (hw.device.name).
type Profile struct {
	ID      string
	Name    string
	Width   int
	Height  int
	Density int
}

// profiles is the MVP catalog. Only pixel_6 comes from the MVP brief. Every
// other value is unconfirmed: from memory, not checked against the SDK's
// device definitions.
var profiles = []Profile{
	{ID: "pixel_6", Name: "Pixel 6", Width: 1080, Height: 2400, Density: 420},
	{ID: "pixel_7", Name: "Pixel 7", Width: 1080, Height: 2400, Density: 420},           // unconfirmed: from memory
	{ID: "pixel_7_pro", Name: "Pixel 7 Pro", Width: 1440, Height: 3120, Density: 560},   // unconfirmed: from memory
	{ID: "pixel_8", Name: "Pixel 8", Width: 1080, Height: 2400, Density: 420},           // unconfirmed: from memory
	{ID: "pixel_5", Name: "Pixel 5", Width: 1080, Height: 2340, Density: 440},           // unconfirmed: from memory
	{ID: "pixel_4", Name: "Pixel 4", Width: 1080, Height: 2280, Density: 440},           // unconfirmed: from memory
	{ID: "pixel_tablet", Name: "Pixel Tablet", Width: 2560, Height: 1600, Density: 320}, // unconfirmed: from memory
	{ID: "medium_phone", Name: "Medium Phone", Width: 1080, Height: 2340, Density: 420}, // unconfirmed: from memory
	{ID: "small_phone", Name: "Small Phone", Width: 720, Height: 1280, Density: 320},    // unconfirmed: from memory
	{ID: "tablet", Name: "Tablet", Width: 1920, Height: 1200, Density: 240},             // unconfirmed: from memory
}

// Profiles returns a copy of the profile catalog, in display order.
func Profiles() []Profile {
	return append([]Profile(nil), profiles...)
}

// ProfileByID returns the profile with the given ID.
func ProfileByID(id string) (Profile, bool) {
	for _, p := range profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}
