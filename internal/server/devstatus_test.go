package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"droidyard/internal/adbctl"
)

// Fixtures follow the shapes measured in docs/dev/notes/device-status.md.
const (
	// validatedMobile is the line Android prints for the validated mobile network.
	validatedMobile = "NetworkAgentInfo{network{103} handle{1018} ni{[type: MOBILE[LTE]]} " +
		"Score(Policies : EVER_EVALUATED&EVER_VALIDATED&IS_VALIDATED&...)}"
	// wifiConnecting is the Wi-Fi agent while it is still connecting. It has no IS_VALIDATED.
	wifiConnecting = "NetworkAgentInfo{network{101} handle{1016} ni{[type: WIFI[] state: CONNECTING]} " +
		"Score(Policies : EVER_EVALUATED&...)}"
	// defaultNetwork is the header that every dumpsys connectivity answer has.
	defaultNetwork = "Active default network: 103"
)

// withMarker answers like adb shell with adbctl's exit marker: the output, then
// __DY_EXIT__ and the exit code of the wrapped command.
func withMarker(out string, code int) string {
	return out + "\n__DY_EXIT__" + strconv.Itoa(code) + "\n"
}

func TestParseInternetFixtures(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "validated mobile and Wi-Fi still connecting",
			raw:  defaultNetwork + "\n" + validatedMobile + "\n" + wifiConnecting + "\n",
			want: internetYes,
		},
		{
			name: "header only, all networks off",
			raw:  defaultNetwork + "\nNetwork Requests:\n",
			want: internetNo,
		},
		{
			name: "empty output",
			raw:  "",
			want: internetUnknown,
		},
		{
			name: "Wi-Fi only, not validated",
			raw:  defaultNetwork + "\n" + wifiConnecting + "\n",
			want: internetNo,
		},
		{
			name: "output without the default network header",
			raw:  "Permission denied\n",
			want: internetUnknown,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseInternet(c.raw); got != c.want {
				t.Errorf("parseInternet = %q, want %q", got, c.want)
			}
		})
	}
}

func TestParseManagementFixtures(t *testing.T) {
	twoOwners := "2 owners:\n" +
		"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner\n" +
		"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ManagedProfileOwner(parentUserId=0)\n"
	cases := []struct {
		name       string
		raw        string
		wantStatus string
		wantDetail string
	}{
		{"no owners", "no owners\n", managementNone, ""},
		{"two owners of a work profile", twoOwners, managementManaged, "Work profile managed by com.google.android.apps.work.clouddpc (user 10)"},
		{"empty output", "", managementUnknown, ""},
		{"output that is neither", "Error: service not found\n", managementUnknown, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, detail := parseManagement(c.raw)
			if status != c.wantStatus || detail != c.wantDetail {
				t.Errorf("parseManagement = (%q, %q), want (%q, %q)", status, detail, c.wantStatus, c.wantDetail)
			}
		})
	}
}

func TestProbeDeviceStatusReadsBothChecks(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "dumpsys connectivity"):
			return withMarker(defaultNetwork+"\n"+validatedMobile, 0), nil
		case strings.Contains(joined, "dpm list-owners"):
			return withMarker("no owners", 0), nil
		}
		return "", errors.New("unexpected call: " + joined)
	}
	before := time.Now()
	s := m.probeDeviceStatus(context.Background(), m.devices[0])
	if s.Internet != internetYes {
		t.Errorf("Internet = %q, want yes", s.Internet)
	}
	if s.Management != managementNone || s.ManagementDetail != "" {
		t.Errorf("Management = %q %q, want none and no detail", s.Management, s.ManagementDetail)
	}
	if s.CheckedAt.Before(before) {
		t.Errorf("CheckedAt %v is before the probe started %v", s.CheckedAt, before)
	}
	for _, c := range fake.recorded() {
		if c.serial != "emulator-5554" {
			t.Errorf("adb serial %q, want emulator-5554", c.serial)
		}
	}
}

func TestProbeDeviceStatusManagedDetail(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "dpm list-owners") {
			return withMarker("1 owners:\nUser 0: admin=com.example.mdm/.Receiver,DeviceOwner", 0), nil
		}
		return withMarker(defaultNetwork, 0), nil
	}
	s := m.probeDeviceStatus(context.Background(), m.devices[0])
	if s.Management != managementManaged || s.ManagementDetail != "Managed by com.example.mdm (device owner)" {
		t.Errorf("Management = %q %q", s.Management, s.ManagementDetail)
	}
	if s.Internet != internetNo {
		t.Errorf("Internet = %q, want no", s.Internet)
	}
}

func TestProbeDeviceStatusExecErrorIsUnknown(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func([]string) (string, error) {
		return "", errors.New("adb: device offline")
	}
	s := m.probeDeviceStatus(context.Background(), m.devices[0])
	if s.Internet != internetUnknown || s.Management != managementUnknown || s.ManagementDetail != "" {
		t.Errorf("after adb errors: %+v, want both unknown", s)
	}
}

func TestProbeDeviceStatusNonZeroExitIsUnknown(t *testing.T) {
	// A failed command must not read as "no" or "none".
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		joined := strings.Join(args, " ")
		if strings.Contains(joined, "dumpsys connectivity") {
			return withMarker(defaultNetwork+"\n"+validatedMobile, 1), nil
		}
		return withMarker("no owners", 1), nil
	}
	s := m.probeDeviceStatus(context.Background(), m.devices[0])
	if s.Internet != internetUnknown || s.Management != managementUnknown {
		t.Errorf("after exit 1: Internet %q Management %q, want both unknown", s.Internet, s.Management)
	}
}

func TestDeviceStatusCacheSetGetClear(t *testing.T) {
	m, _ := opsManager(t)
	if _, ok := m.getStatus("d-run001"); ok {
		t.Fatal("empty cache reports a status")
	}
	m.setStatus("d-run001", deviceStatus{Internet: internetYes, Management: managementNone})
	got, ok := m.getStatus("d-run001")
	if !ok || got.Internet != internetYes {
		t.Fatalf("getStatus after set = %+v, %v", got, ok)
	}
	m.clearStatus("d-run001")
	if _, ok := m.getStatus("d-run001"); ok {
		t.Error("status still cached after clearStatus")
	}
}

func TestDeviceStatusJSONKeys(t *testing.T) {
	b, err := json.Marshal(deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: time.Unix(0, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{`"internet":"yes"`, `"management":"none"`, `"checkedAt":"1970-01-01T00:00:00Z"`} {
		if !strings.Contains(got, want) {
			t.Errorf("json %s lacks %s", got, want)
		}
	}
	if strings.Contains(got, "managementDetail") {
		t.Errorf("empty managementDetail should be omitted: %s", got)
	}
	if strings.Contains(got, "stale") {
		t.Errorf("a fresh status should omit stale: %s", got)
	}
	b, err = json.Marshal(deviceStatus{Internet: internetNo, Management: managementUnknown, CheckedAt: time.Unix(0, 0).UTC(), Stale: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"stale":true`) {
		t.Errorf("stale status json %s lacks stale:true", b)
	}
}

func TestDeviceStatusAttachedToCachedDevices(t *testing.T) {
	m, _ := opsManager(t)
	// d-run002 is running and has no cached probe yet.
	m.devices = append(m.devices, Device{ID: "d-run002", Name: "second", State: DeviceRunning, Port: 5556})
	m.setStatus("d-run001", deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: time.Now()})
	m.setStatus("d-off001", deviceStatus{Internet: internetNo, Management: managementNone, CheckedAt: time.Now()})

	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Devices []struct {
			ID     string        `json:"id"`
			Status *deviceStatus `json:"status"`
		} `json:"devices"`
	}
	decode(t, rec, &got)
	if len(got.Devices) != 3 {
		t.Fatalf("got %d devices, want 3", len(got.Devices))
	}
	for _, d := range got.Devices {
		switch d.ID {
		case "d-run001":
			if d.Status == nil || d.Status.Internet != internetYes || d.Status.Stale {
				t.Errorf("running device with a fresh cached probe: status %+v", d.Status)
			}
		case "d-run002":
			if d.Status != nil {
				t.Errorf("running device without a probe has status %+v", d.Status)
			}
		case "d-off001":
			// A stopped device keeps its last probe, shown as stale.
			if d.Status == nil || !d.Status.Stale || d.Status.Internet != internetNo {
				t.Errorf("stopped device with a cached probe: status %+v, want it shown as stale", d.Status)
			}
		}
	}
	// Two devices have a cached probe, so two "status" keys. The device without
	// one has no key.
	if n := strings.Count(rec.Body.String(), `"status"`); n != 2 {
		t.Errorf("answer has %d status keys, want 2: %s", n, rec.Body.String())
	}
}

// connectedReply answers the two status probes. online selects a validated
// mobile network; the device has no owners either way.
func connectedReply(online bool) func([]string) (string, error) {
	return func(args []string) (string, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "dumpsys connectivity"):
			if online {
				return withMarker(defaultNetwork+"\n"+validatedMobile, 0), nil
			}
			return withMarker(defaultNetwork+"\n", 0), nil
		case strings.Contains(joined, "dpm list-owners"):
			return withMarker("no owners", 0), nil
		}
		return "", errors.New("unexpected call: " + joined)
	}
}

// probeCount counts the connectivity probes the fake adb has seen. Each probe
// makes one such call.
func probeCount(f *fakeADB) int {
	n := 0
	for _, c := range f.recorded() {
		if strings.Contains(strings.Join(c.args, " "), "dumpsys connectivity") {
			n++
		}
	}
	return n
}

// waitStateEvent fails unless a "state" event is waiting on ch. statusTick
// publishes before it returns, so no wait is needed.
func waitStateEvent(t *testing.T, ch chan event) {
	t.Helper()
	select {
	case ev := <-ch:
		if ev.name != "state" {
			t.Fatalf("event %q, want state", ev.name)
		}
	default:
		t.Fatal("no state event was published")
	}
}

// noStateEvent fails if any event is waiting on ch.
func noStateEvent(t *testing.T, ch chan event) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected %q event published", ev.name)
	default:
	}
}

func TestStatusTickProbesARunningDeviceOnce(t *testing.T) {
	m, fake := opsManager(t)
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Minute
	fake.reply = connectedReply(true)

	m.statusTick(context.Background())
	if n := probeCount(fake); n != 1 {
		t.Fatalf("first tick probed %d times, want 1 (the stopped device is not probed)", n)
	}
	clock.Advance(30 * time.Second)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 1 {
		t.Fatalf("tick within max age probed again: %d probes, want 1", n)
	}
	s, ok := m.getStatus("d-run001")
	if !ok || s.Internet != internetYes || s.Management != managementNone {
		t.Fatalf("cached status = %+v, %v", s, ok)
	}

	clock.Advance(2 * time.Minute)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 2 {
		t.Errorf("tick after max age: %d probes, want 2", n)
	}
}

func TestStatusTickRetriesUnknownResult(t *testing.T) {
	m, fake := opsManager(t)
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Hour // only an unknown field can trigger a retry here
	fake.reply = func([]string) (string, error) {
		return "", errors.New("adb: device offline")
	}

	m.statusTick(context.Background())
	if n := probeCount(fake); n != 1 {
		t.Fatalf("first tick: %d probes, want 1", n)
	}
	s, _ := m.getStatus("d-run001")
	if s.Internet != internetUnknown || s.Management != managementUnknown {
		t.Fatalf("after adb errors: %+v, want both unknown", s)
	}

	clock.Advance(time.Second)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 2 {
		t.Fatalf("unknown result was not retried on the next tick: %d probes, want 2", n)
	}

	fake.reply = connectedReply(true)
	clock.Advance(time.Second)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 3 {
		t.Fatalf("retry with a good answer: %d probes, want 3", n)
	}
	if s, _ := m.getStatus("d-run001"); s.Internet != internetYes {
		t.Fatalf("Internet = %q after the retry, want yes", s.Internet)
	}

	clock.Advance(time.Second)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 3 {
		t.Errorf("a known status within max age was probed again: %d probes, want 3", n)
	}
}

func TestStatusTickMarksStoppedDeviceStale(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = connectedReply(true)
	events := m.hub.subscribe()
	defer m.hub.unsubscribe(events)

	m.statusTick(context.Background())
	waitStateEvent(t, events) // the first probe is a new status

	m.mu.Lock()
	m.devices[0].State = DeviceStopped
	m.mu.Unlock()
	m.statusTick(context.Background())
	// The stopped device keeps its last values, marked stale, and the change is
	// published once.
	s, ok := m.getStatus("d-run001")
	if !ok || !s.Stale || s.Internet != internetYes {
		t.Fatalf("stopped device: status %+v, %v; want the last values, stale", s, ok)
	}
	waitStateEvent(t, events)
	m.statusTick(context.Background())
	noStateEvent(t, events) // already stale: nothing new to show

	// Running again, the stale status is probed and the flag goes away.
	m.mu.Lock()
	m.devices[0].State = DeviceRunning
	m.mu.Unlock()
	m.statusTick(context.Background())
	waitStateEvent(t, events)
	if s, _ := m.getStatus("d-run001"); s.Stale {
		t.Error("re-probed running device is still stale")
	}

	// A device that is deleted loses its status on the next tick.
	m.mu.Lock()
	m.devices = m.devices[1:]
	m.mu.Unlock()
	m.statusTick(context.Background())
	if _, ok := m.getStatus("d-run001"); ok {
		t.Error("deleted device still has a cached status")
	}
	waitStateEvent(t, events)
}

func TestStatusTickPublishesOnlyOnChange(t *testing.T) {
	m, fake := opsManager(t)
	clock := newFakeClock(10, 0)
	m.now = clock.Now
	m.statusMaxAge = time.Minute
	events := m.hub.subscribe()
	defer m.hub.unsubscribe(events)
	fake.reply = connectedReply(true)

	m.statusTick(context.Background())
	waitStateEvent(t, events)

	// Same answer, newer CheckedAt: probed again, but no event.
	clock.Advance(2 * time.Minute)
	m.statusTick(context.Background())
	if n := probeCount(fake); n != 2 {
		t.Fatalf("aged status: %d probes, want 2", n)
	}
	noStateEvent(t, events)

	// Internet goes from yes to no: one event.
	clock.Advance(2 * time.Minute)
	fake.reply = connectedReply(false)
	m.statusTick(context.Background())
	waitStateEvent(t, events)
	if s, _ := m.getStatus("d-run001"); s.Internet != internetNo {
		t.Fatalf("Internet = %q, want no", s.Internet)
	}
}

func TestStatusLoopTicksAndStops(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = connectedReply(true)
	m.statusEvery = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.statusLoop(ctx)
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := m.getStatus("d-run001"); ok {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("status loop never probed the running device")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("status loop did not stop")
	}
}

// blockingADB holds every call until the call's context ends, as a stuck adb
// does. entered closes when the first call arrives.
type blockingADB struct {
	once    sync.Once
	entered chan struct{}
}

func (b *blockingADB) Run(ctx context.Context, serial string, args ...string) (string, error) {
	b.once.Do(func() { close(b.entered) })
	<-ctx.Done()
	return "", ctx.Err()
}

// A probe that is cut short by its context must not store anything, and
// statusTick must return once its context ends rather than wait out the adb
// timeout.
func TestStatusTickCancelledProbeStoresNothing(t *testing.T) {
	m, _ := opsManager(t)
	blk := &blockingADB{entered: make(chan struct{})}
	m.adbRunner = func(Device) adbctl.Runner { return blk }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		m.statusTick(ctx)
		close(done)
	}()

	select {
	case <-blk.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the probe never reached adb")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("statusTick still blocked after its context ended")
	}
	if _, ok := m.getStatus("d-run001"); ok {
		t.Error("a cancelled probe stored a status")
	}
}

// managedReply answers the two status probes for a device with one owner.
func managedReply(args []string) (string, error) {
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "dumpsys connectivity"):
		return withMarker(defaultNetwork+"\n"+validatedMobile, 0), nil
	case strings.Contains(joined, "dpm list-owners"):
		return withMarker("1 owners:\n"+
			"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner\n", 0), nil
	}
	return "", errors.New("unexpected call: " + joined)
}

// A status cached for one run is kept through a stop, marked stale, and the new
// run shows it as stale until its own first probe replaces it.
func TestStatusStaleAfterStopAndRunAgain(t *testing.T) {
	m, _ := newTestServer(t)
	fake := &fakeADB{reply: managedReply}
	m.adbRunner = func(Device) adbctl.Runner { return fake }
	d := createViaAPI(t, m, "cycled")
	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })

	m.statusTick(context.Background())
	if s, ok := m.getStatus(d.ID); !ok || s.Management != managementManaged {
		t.Fatalf("cached status of the first run = %+v, %v; want managed", s, ok)
	}

	running := waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	wantStatus(t, postID(t, m, "/api/device/stop", d.ID), http.StatusOK)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceStopped })
	waitGone(t, running.PID)
	// The stop keeps the last known values, marked stale, and the list shows them so.
	if s, ok := m.getStatus(d.ID); !ok || !s.Stale || s.Management != managementManaged {
		t.Fatalf("cached status after the stop = %+v, %v; want managed and stale", s, ok)
	}
	if s := listedStatus(t, m, d.ID); s == nil || !s.Stale || s.Management != managementManaged {
		t.Errorf("GET /api/devices after the stop = %+v; want managed and stale", s)
	}

	runViaAPI(t, m, d.ID)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
	// The new run keeps the old values, still stale, until its own probe.
	if s, ok := m.getStatus(d.ID); !ok || !s.Stale {
		t.Fatalf("cached status of the second run before a probe = %+v, %v; want stale", s, ok)
	}
	if s := listedStatus(t, m, d.ID); s == nil || !s.Stale {
		t.Errorf("GET /api/devices for the second run before a probe = %+v; want stale", s)
	}

	m.statusTick(context.Background())
	if s, ok := m.getStatus(d.ID); !ok || s.Stale || s.Management != managementManaged {
		t.Fatalf("after the probe of the second run = %+v, %v; want managed and not stale", s, ok)
	}
	if s := listedStatus(t, m, d.ID); s == nil || s.Stale {
		t.Errorf("GET /api/devices after the probe = %+v; want not stale", s)
	}
}

// listedStatus returns the status that GET /api/devices shows for one device, or
// nil when the device shows none.
func listedStatus(t *testing.T, m *Manager, id string) *deviceStatus {
	t.Helper()
	rec := call(t, m, http.MethodGet, "/api/devices", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Devices []struct {
			ID     string        `json:"id"`
			Status *deviceStatus `json:"status"`
		} `json:"devices"`
	}
	decode(t, rec, &got)
	for _, x := range got.Devices {
		if x.ID == id {
			return x.Status
		}
	}
	t.Fatalf("device %s is not in GET /api/devices", id)
	return nil
}

// A stale entry of a running device is probed even within its max age, and the
// new probe clears the flag and publishes the change.
func TestStatusTickReprobesStaleEntry(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = connectedReply(true)
	m.statusMaxAge = time.Hour
	events := m.hub.subscribe()
	defer m.hub.unsubscribe(events)
	m.setStatus("d-run001", deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: time.Now(), Stale: true})

	m.statusTick(context.Background())
	if n := probeCount(fake); n != 1 {
		t.Fatalf("stale entry: %d probes, want 1", n)
	}
	s, ok := m.getStatus("d-run001")
	if !ok || s.Stale || s.Internet != internetYes {
		t.Fatalf("after the re-probe = %+v, %v; want yes and not stale", s, ok)
	}
	waitStateEvent(t, events)
}

func TestMarkStatusStale(t *testing.T) {
	m, _ := opsManager(t)
	if m.markStatusStale("d-run001") {
		t.Error("marking a device with no entry reported a change")
	}
	if _, ok := m.getStatus("d-run001"); ok {
		t.Error("marking created an entry")
	}
	m.setStatus("d-run001", deviceStatus{Internet: internetNo, Management: managementManaged, ManagementDetail: "x"})
	if !m.markStatusStale("d-run001") {
		t.Fatal("first mark reported no change")
	}
	s, _ := m.getStatus("d-run001")
	if !s.Stale || s.Internet != internetNo || s.Management != managementManaged || s.ManagementDetail != "x" {
		t.Errorf("after the mark = %+v; want the values kept and stale", s)
	}
	if m.markStatusStale("d-run001") {
		t.Error("marking an already stale entry reported a change")
	}
}

// A wipe removes the cached status outright, because the old values would
// describe a device whose data is gone.
func TestWipeClearsStatus(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "wiped")
	m.setStatus(d.ID, deviceStatus{Internet: internetYes, Management: managementManaged, CheckedAt: time.Now(), Stale: true})
	rec := call(t, m, http.MethodPost, "/api/device/wipe", `{"id":"`+d.ID+`","confirm":true}`, nil)
	wantStatus(t, rec, http.StatusOK)
	if _, ok := m.getStatus(d.ID); ok {
		t.Error("wipe kept the cached status")
	}
	waitActivity(t, m, actDeviceWipe, "wiped", activitySuccess)
	waitFor(t, m, d.ID, 15*time.Second, func(x Device) bool { return x.State == DeviceRunning })
}

// A deleted device loses its cached status on the next tick.
func TestDeleteClearsStatus(t *testing.T) {
	m, _ := newTestServer(t)
	d := createViaAPI(t, m, "gone")
	m.setStatus(d.ID, deviceStatus{Internet: internetYes, Management: managementNone, CheckedAt: time.Now(), Stale: true})
	wantStatus(t, postID(t, m, "/api/device/delete", d.ID), http.StatusOK)
	m.statusTick(context.Background())
	if _, ok := m.getStatus(d.ID); ok {
		t.Error("deleted device still has a cached status")
	}
}
