package server

import (
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// batchAnswer is the 202 body of POST /api/device/batch.
type batchAnswer struct {
	Batch string   `json:"batch"`
	Names []string `json:"names"`
	Count int      `json:"count"`
}

// waitBatch waits until every background batch has finished. It fails the
// test after 60 s.
func waitBatch(t *testing.T, m *Manager) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		m.batchWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("timed out waiting for the device batch")
	}
}

// batchStart posts a batch, wants 202, and returns the answer.
func batchStart(t *testing.T, m *Manager, body string) batchAnswer {
	t.Helper()
	rec := call(t, m, http.MethodPost, "/api/device/batch", body, nil)
	wantStatus(t, rec, http.StatusAccepted)
	var ans batchAnswer
	decode(t, rec, &ans)
	return ans
}

// devicesByName returns the devices with each name, keyed by name. It fails
// the test when one is missing.
func devicesByName(t *testing.T, m *Manager, names []string) map[string]Device {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]Device, len(names))
	for _, n := range names {
		i := -1
		for j := range m.devices {
			if m.devices[j].Name == n {
				i = j
			}
		}
		if i < 0 {
			t.Fatalf("device %s was not created", n)
		}
		out[n] = m.devices[i]
	}
	return out
}

// activityKindStatus counts the Activity entries of one kind and status.
func activityKindStatus(m *Manager, kind, status string) int {
	n := 0
	for _, e := range m.activity.list() {
		if e.kind == kind && e.status == status {
			n++
		}
	}
	return n
}

func TestBatchCloneCountThree(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "tpl-src")

	ans := batchStart(t, m, `{"mode":"clone","source":"`+src.ID+`","nameTemplate":"c-$AUTONUM","count":3}`)
	if strings.Join(ans.Names, ",") != "c-1,c-2,c-3" || ans.Count != 3 {
		t.Fatalf("answer names %v count %d, want c-1,c-2,c-3 and 3", ans.Names, ans.Count)
	}
	if !strings.HasPrefix(ans.Batch, "b") {
		t.Errorf("batch id %q, want a b-prefixed id", ans.Batch)
	}
	waitBatch(t, m)

	got := devicesByName(t, m, ans.Names)
	serials := map[string]bool{}
	for _, name := range ans.Names {
		d := got[name]
		if d.State != DeviceStopped || d.PID != 0 {
			t.Errorf("%s state %s pid %d, want stopped with no process", name, d.State, d.PID)
		}
		if !d.FreshID {
			t.Errorf("%s FreshID is false, want true", name)
		}
		if serials[d.Serial] || d.Serial == "" {
			t.Errorf("%s serial %q is empty or not distinct", name, d.Serial)
		}
		serials[d.Serial] = true
	}
	if n := activityKindStatus(m, actDeviceClone, activitySuccess); n != 3 {
		t.Errorf("%d successful device-clone entries, want 3", n)
	}
}

func TestBatchCreateCountTwo(t *testing.T) {
	m, _ := newTestServer(t)
	ans := batchStart(t, m, `{"mode":"create","image":"`+testImage+`","profile":"pixel_6","ramMB":2048,"diskGB":6,"nameTemplate":"n-$AUTONUM","count":2}`)
	if strings.Join(ans.Names, ",") != "n-1,n-2" {
		t.Fatalf("answer names %v, want n-1,n-2", ans.Names)
	}
	waitBatch(t, m)
	got := devicesByName(t, m, ans.Names)
	for _, name := range ans.Names {
		if got[name].State != DeviceStopped || got[name].Image != testImage {
			t.Errorf("%s: %+v, want a stopped device on %s", name, got[name], testImage)
		}
	}
	if n := activityKindStatus(m, actDeviceCreate, activitySuccess); n != 2 {
		t.Errorf("%d successful device-create entries, want 2", n)
	}
}

func TestBatchBadModeIs400(t *testing.T) {
	m, _ := newTestServer(t)
	for _, body := range []string{`{"mode":"copy","nameTemplate":"x"}`, `{"nameTemplate":"x"}`} {
		wantStatus(t, call(t, m, http.MethodPost, "/api/device/batch", body, nil), http.StatusBadRequest)
	}
	if len(m.devices) != 0 {
		t.Errorf("a refused batch created %d devices", len(m.devices))
	}
}

func TestBatchCountDefaultsToOne(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "one-src")
	ans := batchStart(t, m, `{"mode":"clone","source":"one-src","nameTemplate":"one-$AUTONUM"}`)
	if strings.Join(ans.Names, ",") != "one-1" || ans.Count != 1 {
		t.Fatalf("answer names %v count %d, want one-1 and 1", ans.Names, ans.Count)
	}
	waitBatch(t, m)
	devicesByName(t, m, ans.Names)
}

func TestBatchCountOutOfRangeIs400(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "range-src")
	for _, count := range []string{"21", "-1"} {
		body := `{"mode":"clone","source":"range-src","nameTemplate":"r-$AUTONUM","count":` + count + `}`
		wantStatus(t, call(t, m, http.MethodPost, "/api/device/batch", body, nil), http.StatusBadRequest)
	}
	if len(m.devices) != 1 {
		t.Errorf("refused batches left %d devices, want only the source", len(m.devices))
	}
}

func TestBatchBadTemplateIs400(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "tpl-bad-src")
	for _, tpl := range []string{"bad$AUTONUMBER", "has space-$AUTONUM", "cost$5"} {
		body := `{"mode":"clone","source":"tpl-bad-src","nameTemplate":"` + tpl + `","count":1}`
		wantStatus(t, call(t, m, http.MethodPost, "/api/device/batch", body, nil), http.StatusBadRequest)
	}
	if len(m.devices) != 1 {
		t.Errorf("refused batches left %d devices, want only the source", len(m.devices))
	}
}

func TestBatchBlankTemplateUsesRand8(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "rand-src")
	ans := batchStart(t, m, `{"mode":"clone","source":"rand-src","count":2}`)
	waitBatch(t, m)
	hex8 := regexp.MustCompile(`^[0-9A-F]{8}$`)
	if len(ans.Names) != 2 {
		t.Fatalf("names %v, want two", ans.Names)
	}
	for _, n := range ans.Names {
		if !hex8.MatchString(n) {
			t.Errorf("name %q, want 8 capital hex characters", n)
		}
	}
	if ans.Names[0] == ans.Names[1] {
		t.Errorf("names %v are not distinct", ans.Names)
	}
}

func TestBatchUnknownSourceIs404(t *testing.T) {
	m, _ := newTestServer(t)
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/batch", `{"mode":"clone","source":"nope","nameTemplate":"x-$AUTONUM","count":2}`, nil), http.StatusNotFound)
	if len(m.devices) != 0 {
		t.Errorf("refused batch created %d devices", len(m.devices))
	}
}

func TestBatchRunningSourceIs409(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "busy-batch-src")
	if _, err := m.update(src.ID, func(d *Device) { d.State = DeviceRunning }); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, call(t, m, http.MethodPost, "/api/device/batch", `{"mode":"clone","source":"`+src.ID+`","nameTemplate":"b-$AUTONUM","count":2}`, nil), http.StatusConflict)
	if len(m.devices) != 1 {
		t.Errorf("refused batch left %d devices, want only the source", len(m.devices))
	}
}

func TestBatchSourceByName(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "by-name-src")
	ans := batchStart(t, m, `{"mode":"clone","source":"by-name-src","nameTemplate":"bn-$AUTONUM","count":1}`)
	waitBatch(t, m)
	got := devicesByName(t, m, ans.Names)
	if !got["bn-1"].FreshID || got["bn-1"].Image != testImage {
		t.Errorf("clone by name: %+v", got["bn-1"])
	}
}

func TestBatchNamesSkipTakenAndOnDisk(t *testing.T) {
	m, _ := newTestServer(t)
	// "PRE-2" is taken by a device (case-insensitively) and pre-1 has AVD files on disk.
	createViaAPI(t, m, "src-pre")
	createViaAPI(t, m, "PRE-2")
	writeTestFile(t, filepath.Join(m.emu.AVDHome, "pre-1.ini"), "path=x\n")

	ans := batchStart(t, m, `{"mode":"clone","source":"src-pre","nameTemplate":"pre-$AUTONUM","count":2}`)
	if strings.Join(ans.Names, ",") != "pre-3,pre-4" {
		t.Fatalf("names %v, want pre-3,pre-4", ans.Names)
	}
	waitBatch(t, m)
	devicesByName(t, m, ans.Names)
}

func TestBatchOneFailureDoesNotStopTheOthers(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "fail-src")
	// Clone checks free space once per device, in order. The second device's
	// check reports too little space, so only that device fails.
	var calls atomic.Int32
	m.freeBytes = func(path string) (int64, error) {
		if path == m.root && calls.Add(1) == 2 {
			return 1 << 30, nil
		}
		return 100 << 30, nil
	}

	ans := batchStart(t, m, `{"mode":"clone","source":"`+src.ID+`","nameTemplate":"f-$AUTONUM","count":3}`)
	waitBatch(t, m)

	m.mu.Lock()
	has := func(name string) bool { return deviceNamed(m.devices, name) }
	ok1, ok2, ok3 := has(ans.Names[0]), has(ans.Names[1]), has(ans.Names[2])
	m.mu.Unlock()
	if !ok1 || ok2 || !ok3 {
		t.Fatalf("created f-1 %v f-2 %v f-3 %v, want true false true", ok1, ok2, ok3)
	}
	if n := activityKindStatus(m, actDeviceClone, activitySuccess); n != 2 {
		t.Errorf("%d successful clones, want 2", n)
	}
	if n := activityKindStatus(m, actDeviceClone, activityError); n != 1 {
		t.Errorf("%d failed clones, want 1", n)
	}
}

func TestBatchStopsWhenServerStops(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "stop-src")
	m.stopOnce.Do(func() { close(m.stopCh) })

	m.batchWG.Add(1)
	m.runBatch(batchRequest{Mode: batchModeClone, Source: src.ID}, src.ID, []string{"s-1", "s-2"})
	if len(m.devices) != 1 {
		t.Errorf("a stopping server started %d devices, want none", len(m.devices)-1)
	}
}

func TestBatchCreateRefusesUnknownProfileBeforeAnswer(t *testing.T) {
	// The check runs before the 202, so a refused create batch starts nothing.
	m, _ := newTestServer(t)
	body := `{"mode":"create","image":"` + testImage + `","profile":"no_such_profile","ramMB":2048,"diskGB":6,"nameTemplate":"z-$AUTONUM","count":2}`
	rec := call(t, m, http.MethodPost, "/api/device/batch", body, nil)
	wantStatus(t, rec, http.StatusBadRequest)
	var e map[string]string
	decode(t, rec, &e)
	if !strings.Contains(e["error"], "profile") {
		t.Errorf("error %q, want the profile message", e["error"])
	}
	if len(m.devices) != 0 {
		t.Errorf("refused batch created %d devices", len(m.devices))
	}
}

// reservedCount returns how many names batches hold in reservation.
func reservedCount(m *Manager) int {
	m.resMu.Lock()
	defer m.resMu.Unlock()
	return len(m.reservedNames)
}

func TestBatchPlanReservesNames(t *testing.T) {
	m, _ := newTestServer(t)
	first, err := m.planBatchNames("rs-$AUTONUM", 3)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.planBatchNames("rs-$AUTONUM", 3)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(first, ",") != "rs-1,rs-2,rs-3" || strings.Join(second, ",") != "rs-4,rs-5,rs-6" {
		t.Fatalf("plans %v and %v, want rs-1..rs-3 then rs-4..rs-6", first, second)
	}
	if n := reservedCount(m); n != 6 {
		t.Errorf("%d names reserved after two plans, want 6", n)
	}
	m.releaseNames(append(first, second...)...)
	if n := reservedCount(m); n != 0 {
		t.Errorf("%d names reserved after release, want 0", n)
	}
}

func TestBatchTwoPostsWithoutWaitingGetDisjointNames(t *testing.T) {
	m, _ := newTestServer(t)
	createViaAPI(t, m, "p-src")

	// Both POSTs go out before any device of the first batch is created.
	a := batchStart(t, m, `{"mode":"clone","source":"p-src","nameTemplate":"p-$AUTONUM","count":3}`)
	b := batchStart(t, m, `{"mode":"clone","source":"p-src","nameTemplate":"p-$AUTONUM","count":3}`)
	if strings.Join(a.Names, ",") != "p-1,p-2,p-3" || strings.Join(b.Names, ",") != "p-4,p-5,p-6" {
		t.Fatalf("batches planned %v and %v, want p-1..p-3 and p-4..p-6", a.Names, b.Names)
	}
	waitBatch(t, m)

	all := append(append([]string{}, a.Names...), b.Names...)
	devicesByName(t, m, all)
	if n := activityKindStatus(m, actDeviceClone, activitySuccess); n != 6 {
		t.Errorf("%d successful clones, want 6", n)
	}
	if n := reservedCount(m); n != 0 {
		t.Errorf("%d names still reserved after both batches, want 0", n)
	}
}

func TestBatchFailedDeviceReleasesItsName(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "rel-src")
	// The second clone finds too little free space and fails.
	var calls atomic.Int32
	m.freeBytes = func(path string) (int64, error) {
		if path == m.root && calls.Add(1) == 2 {
			return 1 << 30, nil
		}
		return 100 << 30, nil
	}

	batchStart(t, m, `{"mode":"clone","source":"`+src.ID+`","nameTemplate":"rf-$AUTONUM","count":2}`)
	waitBatch(t, m)
	if n := activityKindStatus(m, actDeviceClone, activityError); n != 1 {
		t.Fatalf("%d failed clones, want 1", n)
	}
	if n := reservedCount(m); n != 0 {
		t.Errorf("%d names still reserved after a failed device, want 0", n)
	}
}

func TestBatchStoppingReleasesUnstartedNames(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "stop-rel-src")
	names, err := m.planBatchNames("sr-$AUTONUM", 2)
	if err != nil {
		t.Fatal(err)
	}
	if n := reservedCount(m); n != 2 {
		t.Fatalf("%d names reserved, want 2", n)
	}
	m.stopOnce.Do(func() { close(m.stopCh) })

	m.batchWG.Add(1)
	m.runBatch(batchRequest{Mode: batchModeClone, Source: src.ID}, src.ID, names)
	if n := reservedCount(m); n != 0 {
		t.Errorf("%d names still reserved after a stopped batch, want 0", n)
	}
}

func TestBatchCloneRandomSerialFlag(t *testing.T) {
	m, _ := newTestServer(t)
	src := createViaAPI(t, m, "flag-src")

	// false keeps the source's serial.
	kept := batchStart(t, m, `{"mode":"clone","source":"`+src.ID+`","nameTemplate":"kept-$AUTONUM","count":2,"randomSerial":false}`)
	waitBatch(t, m)
	for name, d := range devicesByName(t, m, kept.Names) {
		if d.Serial != src.Serial {
			t.Errorf("%s serial %q, want the source's %q", name, d.Serial, src.Serial)
		}
	}

	// An absent field and an explicit true both give new serials.
	for _, body := range []string{
		`{"mode":"clone","source":"` + src.ID + `","nameTemplate":"absent-$AUTONUM","count":2}`,
		`{"mode":"clone","source":"` + src.ID + `","nameTemplate":"true-$AUTONUM","count":2,"randomSerial":true}`,
	} {
		ans := batchStart(t, m, body)
		waitBatch(t, m)
		seen := map[string]bool{src.Serial: true}
		for name, d := range devicesByName(t, m, ans.Names) {
			if d.Serial == "" || seen[d.Serial] {
				t.Errorf("%s serial %q is empty or shared; body %s", name, d.Serial, body)
			}
			seen[d.Serial] = true
		}
	}
}
