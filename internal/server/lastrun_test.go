package server

import (
	"net/http"
	"testing"
	"time"
)

// The device list gives each device the start of its newest run in the run
// history. A device with no run in the history gets no lastRun field.
func TestDevicesListLastRunIsNewestStart(t *testing.T) {
	m := newTestManager(t)
	m.devices = append(m.devices,
		Device{ID: "d-1a2b3c", Name: "first", Image: "system-images;android-35;google_apis;arm64-v8a", State: DeviceStopped},
		Device{ID: "d-4d5e6f", Name: "second", Image: "system-images;android-35;google_apis;arm64-v8a", State: DeviceStopped},
	)
	older := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 11, 27, 8, 30, 0, 0, time.UTC)
	stopped := newer.Add(time.Minute)
	m.history = []RunEvent{
		{Name: "first", StartedAt: older, StoppedAt: &stopped, Trigger: "manual"},
		{Name: "first", StartedAt: newer, Trigger: "manual"}, // open run
	}

	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var out struct {
		Devices []map[string]any `json:"devices"`
	}
	decode(t, rec, &out)
	if len(out.Devices) != 2 {
		t.Fatalf("devices: got %d, want 2", len(out.Devices))
	}
	byName := map[string]map[string]any{}
	for _, d := range out.Devices {
		byName[d["name"].(string)] = d
	}

	if got := byName["first"]["lastRun"]; got != "2026-11-27T08:30:00Z" {
		t.Errorf("first lastRun: got %v, want 2026-11-27T08:30:00Z", got)
	}
	if v, ok := byName["second"]["lastRun"]; ok {
		t.Errorf("second lastRun: got %v, want the field omitted", v)
	}
}
