package adbctl

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// The three outputs below were captured on emulators (see
// docs/dev/notes/adb-capabilities.md, "Manager for Android enrollment").

const ownersNone = "no owners"

const ownersDevice = "1 owner:\nUser  0: admin=com.afwsamples.testdpc/.DeviceAdminReceiver,DeviceOwner,Affiliated"

const ownersBYOD = "2 owners:\n" +
	"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ProfileOwner\n" +
	"User 10: admin=com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver,ManagedProfileOwner(parentUserId=0)"

const adpComponent = "com.google.android.apps.work.clouddpc/.receivers.CloudDeviceAdminReceiver"

func TestParseOwnersRealCaptures(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []Owner
	}{
		{"no owners", ownersNone, []Owner{}},
		{"device owner", ownersDevice, []Owner{
			{User: 0, Component: "com.afwsamples.testdpc/.DeviceAdminReceiver", Kind: "device-owner", ParentUser: -1},
		}},
		{"byod work profile", ownersBYOD, []Owner{
			{User: 10, Component: adpComponent, Kind: "profile-owner", ParentUser: -1},
			{User: 10, Component: adpComponent, Kind: "managed-profile-owner", ParentUser: 0},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseOwners(tc.raw)
			if got == nil {
				t.Fatal("ParseOwners returned nil, want a non-nil slice")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseOwners = %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestParseOwnersEmptyAndGarbage(t *testing.T) {
	inputs := map[string]string{
		"empty":          "",
		"blank lines":    "\n  \n\r\n",
		"header only":    "2 owners:\n",
		"header 1":       "1 owner:",
		"garbage":        "Device owner: com.example.mdm\nsomething else entirely\n",
		"truncated line": "User 10: admin=",
		"no user":        "admin=com.example/.R,DeviceOwner",
	}
	for name, raw := range inputs {
		got := ParseOwners(raw)
		if got == nil || len(got) != 0 {
			t.Errorf("%s: ParseOwners = %+v, want empty non-nil", name, got)
		}
	}
}

func TestParseOwnersManagedProfileParentUser(t *testing.T) {
	got := ParseOwners("User 10: admin=com.example.dpc/.R,ManagedProfileOwner(parentUserId=7)")
	want := []Owner{{User: 10, Component: "com.example.dpc/.R", Kind: "managed-profile-owner", ParentUser: 7}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseOwners = %+v, want %+v", got, want)
	}
}

func TestParseOwnersManagedProfileWithoutParentUser(t *testing.T) {
	got := ParseOwners("User 10: admin=com.example.dpc/.R,ManagedProfileOwner")
	if len(got) != 1 || got[0].Kind != "managed-profile-owner" || got[0].ParentUser != -1 {
		t.Errorf("ParseOwners = %+v, want managed-profile-owner with ParentUser -1", got)
	}
}

func TestParseOwnersUnknownFlags(t *testing.T) {
	// Unknown words are ignored; the first recognised kind wins.
	got := ParseOwners("User 0: admin=a.b/.C,Frobnicated,Affiliated\n" +
		"User 0: admin=a.b/.C,Frobnicated,DeviceOwner\n" +
		"User 3: admin=a.b/.C,ProfileOwner,DeviceOwner")
	want := []Owner{
		{User: 0, Component: "a.b/.C", Kind: "unknown", ParentUser: -1},
		{User: 0, Component: "a.b/.C", Kind: "device-owner", ParentUser: -1},
		{User: 3, Component: "a.b/.C", Kind: "profile-owner", ParentUser: -1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseOwners = %+v\nwant %+v", got, want)
	}
}

func TestOwnerSummary(t *testing.T) {
	cases := map[string]struct {
		owners []Owner
		want   string
	}{
		"nil":          {nil, "Not managed"},
		"empty":        {[]Owner{}, "Not managed"},
		"device owner": {ParseOwners(ownersDevice), "Managed by com.afwsamples.testdpc (device owner)"},
		"byod":         {ParseOwners(ownersBYOD), "Work profile managed by com.google.android.apps.work.clouddpc (user 10)"},
		"unknown kind": {ParseOwners("User 4: admin=x.y/.Z,Other"), "Managed by x.y (user 4)"},
		"no slash":     {[]Owner{{User: 0, Component: "x.y", Kind: "device-owner", ParentUser: -1}}, "Managed by x.y (device owner)"},
	}
	for name, tc := range cases {
		if got := OwnerSummary(tc.owners); got != tc.want {
			t.Errorf("%s: OwnerSummary = %q, want %q", name, got, tc.want)
		}
	}
}

func TestInfoOwnerFields(t *testing.T) {
	cases := []struct {
		name        string
		owners      string
		ownersErr   error
		wantList    []Owner
		wantSummary string
	}{
		{"no owners", ownersNone, nil, []Owner{}, "Not managed"},
		{"byod", ownersBYOD, nil, ParseOwners(ownersBYOD), "Work profile managed by com.google.android.apps.work.clouddpc (user 10)"},
		{"unparseable output", "Device owner: x\n", nil, []Owner{}, "Owner state unknown"},
		{"dpm error", "", errors.New("dpm: not found"), []Owner{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, err := New(infoRunner("", "", tc.owners, tc.ownersErr), "S").Info(context.Background())
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if info.OwnerList == nil {
				t.Fatal("OwnerList is nil, want a non-nil slice")
			}
			if !reflect.DeepEqual(info.OwnerList, tc.wantList) {
				t.Errorf("OwnerList = %+v, want %+v", info.OwnerList, tc.wantList)
			}
			if info.OwnerSummary != tc.wantSummary {
				t.Errorf("OwnerSummary = %q, want %q", info.OwnerSummary, tc.wantSummary)
			}
		})
	}
}

func TestInfoOwnersRawUnchangedWithParsing(t *testing.T) {
	info, err := New(infoRunner("", "", ownersBYOD, nil), "S").Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	want := []string{"2 owners:", "User 10: admin=" + adpComponent + ",ProfileOwner",
		"User 10: admin=" + adpComponent + ",ManagedProfileOwner(parentUserId=0)"}
	if !reflect.DeepEqual(info.Owners, want) {
		t.Errorf("Owners = %q, want %q", info.Owners, want)
	}
}
