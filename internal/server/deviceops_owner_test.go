package server

import (
	"net/http"
	"strings"
	"testing"

	"droidyard/internal/adbctl"
)

func TestDeviceInfoShowsOwnerListAndSummary(t *testing.T) {
	m, fake := opsManager(t)
	fake.reply = func(args []string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "list-owners") {
			return "2 owners:\n" +
				"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner\n" +
				"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ManagedProfileOwner(parentUserId=0)\n", nil
		}
		return "", nil
	}
	rec := call(t, m, http.MethodGet, "/api/device/info?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	var got struct {
		Info struct {
			Owners       []string    `json:"owners"`
			OwnerList    []ownerJSON `json:"ownerList"`
			OwnerSummary string      `json:"ownerSummary"`
		} `json:"info"`
	}
	decode(t, rec, &got)
	if got.Info.OwnerSummary != "Work profile managed by com.google.android.apps.work.clouddpc (user 10)" {
		t.Errorf("ownerSummary %q", got.Info.OwnerSummary)
	}
	if len(got.Info.OwnerList) != 2 || got.Info.OwnerList[0].Kind != "profile-owner" ||
		got.Info.OwnerList[1].Kind != "managed-profile-owner" || got.Info.OwnerList[1].ParentUser != 0 {
		t.Errorf("ownerList: %+v", got.Info.OwnerList)
	}
	if len(got.Info.Owners) != 3 {
		t.Errorf("raw owners lines %v, want the three lines kept", got.Info.Owners)
	}

	fake.reply = func(args []string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "list-owners") {
			return "no owners\n", nil
		}
		return "", nil
	}
	rec = call(t, m, http.MethodGet, "/api/device/info?id=d-run001", "", nil)
	wantStatus(t, rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"ownerSummary":"Not managed"`) || !strings.Contains(rec.Body.String(), `"ownerList":[]`) {
		t.Errorf("unmanaged info: %s", rec.Body.String())
	}
}

func TestOwnerListJSONIsNeverNil(t *testing.T) {
	// ownerListJSON never returns nil, so the JSON shows [].
	if got := ownerListJSON([]adbctl.Owner{}); got == nil || len(got) != 0 {
		t.Errorf("ownerListJSON(empty) = %#v, want a non-nil empty slice", got)
	}
}
