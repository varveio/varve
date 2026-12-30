// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// otherMachineRecord is a record whose own machine has a Filesystem lab,
// with another machine sandbox, served by a handler whose machine notes
// every read of its disks and mount table and answers none.
type otherMachineRecord struct {
	record  *machineRecord
	trip    *machineTripwire
	client  *apiv1.ClientWithResponses
	own     apiv1.Machine
	sandbox apiv1.Machine
}

func newOtherMachineRecord(t *testing.T) otherMachineRecord {
	t.Helper()
	record := newMachineRecord(t)
	record.addFilesystem(t, "lab")
	client := localClient(t, record.backend)
	sandbox := addMachine(t, client, `{"slug": "sandbox"}`)
	own, err := client.GetMachineWithResponse(t.Context(), "lab-box")
	if err != nil || own.JSON200 == nil {
		t.Fatalf("get lab-box = %v", err)
	}

	trip := &machineTripwire{}
	record.backend.Service = teststorage.New(record.store, trip.machine(), storage.Readers{}, nil, nil)
	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) {
		trip.read("mount table")
		return nil, nil
	}

	return otherMachineRecord{record: record, trip: trip, client: localClient(t, record.backend), own: *own.JSON200, sandbox: sandbox}
}

func (fixture otherMachineRecord) add(t *testing.T, body string) (*apiv1.AddStorageResponse, error) {
	t.Helper()
	return fixture.client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
}

// state is what the record holds: getRecord, its machines and its
// storage.
func (fixture otherMachineRecord) state(t *testing.T) string {
	t.Helper()
	listed, err := fixture.client.ListStorageWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return recordState(t, fixture.client) + string(listed.Body)
}

// TestAddFilesystemOfAnotherMachine adds a Filesystem of another machine
// at a path that is no folder of the server's, and reads that nothing of
// the server's machine was read: no folder, mount table or marker. The
// same request again is a repeat, and one that differs is a conflict.
func TestAddFilesystemOfAnotherMachine(t *testing.T) {
	fixture := newOtherMachineRecord(t)
	body := `{"slug": "scratch", "description": "Build scratch", "tags": {"team": "ci"},
		"filesystem": {"path": "/workspace/not-on-the-server", "machine_id": "` + fixture.sandbox.ID + `", "mount_only": true}}`

	added, err := fixture.add(t, body)
	if err != nil {
		t.Fatal(err)
	}
	if added.StatusCode() != http.StatusCreated || added.JSON201 == nil || !added.JSON201.Created {
		t.Fatalf("add = %d %s", added.StatusCode(), added.Body)
	}
	result := *added.JSON201
	if result.RegistrationResult != nil || result.Marker != nil {
		t.Errorf("registration_result %v, marker %v, want both null", result.RegistrationResult, result.Marker)
	}
	settings := result.Storage.Filesystem
	if settings.MachineID != fixture.sandbox.ID || settings.Path != "/workspace/not-on-the-server" || settings.MarkerRequired || settings.VolumeID != nil || settings.BootVolumeGroup != nil {
		t.Errorf("settings = %+v, want sandbox's /workspace/not-on-the-server, no marker required", settings)
	}
	if !result.Storage.LiveListing || result.Storage.Slug == nil || *result.Storage.Slug != "scratch" {
		t.Errorf("storage = %s", added.Body)
	}
	if len(fixture.trip.reads) != 0 {
		t.Errorf("the server read its machine: %q", fixture.trip.reads)
	}

	paths, err := fixture.client.ListPathsWithResponse(t.Context(), result.Storage.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if paths.JSON200 == nil || paths.JSON200.Total != 1 || paths.JSON200.Items[0].Path != "" {
		t.Errorf("paths = %s, want the root alone", paths.Body)
	}
	machine, err := fixture.client.GetMachineWithResponse(t.Context(), "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if machine.JSON200 == nil || machine.JSON200.FilesystemCount != 1 {
		t.Errorf("sandbox = %s, want one Filesystem", machine.Body)
	}

	before := fixture.state(t)
	for _, repeat := range []string{
		body,
		`{"filesystem": {"path": "/workspace/not-on-the-server", "machine_id": "` + strings.ToUpper(fixture.sandbox.ID) + `"}}`,
	} {
		again, err := fixture.add(t, repeat)
		if err != nil {
			t.Fatal(err)
		}
		if again.StatusCode() != http.StatusOK || again.JSON200 == nil || again.JSON200.Created || again.JSON200.Storage.ID != result.Storage.ID {
			t.Fatalf("repeat = %d %s", again.StatusCode(), again.Body)
		}
	}

	_, err = fixture.add(t, `{"description": "other", "filesystem": {"path": "/workspace/not-on-the-server", "machine_id": "`+fixture.sandbox.ID+`"}}`)
	wantDetails(t, err, apierr.CodeStorageConflict, http.StatusConflict, `{"storage_id": "`+result.Storage.ID+`", "slug": "scratch", "field": "description"}`)

	_, err = fixture.add(t, `{"slug": "lab", "filesystem": {"path": "/other", "machine_id": "`+fixture.sandbox.ID+`"}}`)
	if failure := wantFailure(t, err, apierr.CodeSlugInUse, http.StatusConflict); failure.Details()["resource"] != "filesystem" {
		t.Errorf("details = %v", failure.Details())
	}

	if after := fixture.state(t); after != before {
		t.Errorf("the record changed: %s", after)
	}
	if len(fixture.trip.reads) != 0 {
		t.Errorf("the server read its machine: %q", fixture.trip.reads)
	}
}

// TestAddFilesystemOfAnotherMachineRefusals refuses what a Filesystem the
// server does not reach cannot take, and a machine or path it cannot
// place, and reads that each refusal wrote and read nothing.
func TestAddFilesystemOfAnotherMachineRefusals(t *testing.T) {
	fixture := newOtherMachineRecord(t)
	before := fixture.state(t)
	request := func(settings string, members string) string {
		return `{"filesystem": {` + settings + `}` + members + `}`
	}
	sandbox := `"machine_id": "` + fixture.sandbox.ID + `"`
	const users = `"boot_volume_group": {"firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}]}`

	for _, test := range []struct {
		name    string
		body    string
		code    apierr.Code
		details string
	}{
		{"refresh false", request(`"path": "/workspace", `+sandbox, `, "refresh": false`), apierr.CodeInvalidRequest, `{"field": "refresh"}`},
		{"refresh true", request(`"path": "/workspace", `+sandbox, `, "refresh": true`), apierr.CodeInvalidRequest, `{"field": "refresh"}`},
		{"mount_only false", request(`"path": "/workspace", "mount_only": false, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.mount_only"}`},
		{"write_marker true", request(`"path": "/workspace", "write_marker": true, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.write_marker"}`},
		{"refresh named before write_marker", request(`"path": "/workspace", "write_marker": true, `+sandbox, `, "refresh": true`), apierr.CodeInvalidRequest, `{"field": "refresh"}`},
		{"a relative path", request(`"path": "workspace", `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.path"}`},
		{"a boot volume group on a Windows drive", request(`"path": "C:\\", `+users+`, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.boot_volume_group"}`},
		{"a firmlink at the machine's root", request(`"path": "/Data", "boot_volume_group": {"firmlinks": [{"machine_path": "/", "filesystem_path": "Users"}]}, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.boot_volume_group"}`},
		{"firmlinks out of order", request(`"path": "/Data", "boot_volume_group": {"firmlinks": [{"machine_path": "/b", "filesystem_path": "b"}, {"machine_path": "/a", "filesystem_path": "a"}]}, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.boot_volume_group"}`},
		{"more firmlinks than a group holds", request(`"path": "/Data", "boot_volume_group": {"firmlinks": [`+firmlinks(129)+`]}, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.boot_volume_group"}`},
		{"the path before the boot volume group", request(`"path": "/Data/", "boot_volume_group": {"firmlinks": [{"machine_path": "/", "filesystem_path": ""}]}, `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.path"}`},
		{"a boot volume group of the server's machine", request(`"path": "/", `+users, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.boot_volume_group"}`},
		{"a boot volume group of the server's machine by ID", request(`"path": "/", `+users+`, "machine_id": "`+fixture.own.ID+`"`, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.boot_volume_group"}`},
		{"a marker of the server's machine", request(`"path": "/", "marker_id": "fs_d6jc2s8fctc5g3p2m7g0"`, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.marker_id"}`},
		{"a machine's ID in the marker", request(`"path": "/workspace", "marker_id": "`+fixture.sandbox.ID+`", `+sandbox, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.marker_id"}`},
		{"a marker no Filesystem has", request(`"path": "/workspace", "marker_id": "fs_d6jc2s8fctc5g3p2m7g0", `+sandbox, ""), apierr.CodeMarkerConflict, `{"reason": "unknown_id", "marker_path": "/workspace/.varveio-fs", "marker_id": "fs_d6jc2s8fctc5g3p2m7g0", "found_path": "/workspace"}`},
		{"the path before the slug", request(`"path": "workspace", `+sandbox, `, "slug": "-bad-"`), apierr.CodeInvalidRequest, `{"field": "filesystem.path"}`},
		{"the path before a tag", request(`"path": "workspace", `+sandbox, `, "tags": {"varve.x": "y"}`), apierr.CodeInvalidRequest, `{"field": "filesystem.path"}`},
		{"the path before the retention", request(`"path": "workspace", `+sandbox, `, "inventory_retention": "some"`), apierr.CodeInvalidRequest, `{"field": "filesystem.path"}`},
		{"a machine no one has", request(`"path": "/workspace", "machine_id": "mch_d6jc2v8fctc5g3p2m7k0"`, ""), apierr.CodeMachineNotFound, `{"machine": "mch_d6jc2v8fctc5g3p2m7k0"}`},
		{"a machine refused before the members", request(`"path": "workspace", "machine_id": "mch_d6jc2v8fctc5g3p2m7k0"`, `, "refresh": true`), apierr.CodeMachineNotFound, `{"machine": "mch_d6jc2v8fctc5g3p2m7k0"}`},
		{"a slug for a machine", request(`"path": "/workspace", "machine_id": "sandbox"`, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.machine_id"}`},
		{"a Filesystem's ID for a machine", request(`"path": "/workspace", "machine_id": "fs_d6jc2s8fctc5g3p2m7g0"`, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.machine_id"}`},
		{"a null machine", request(`"path": "/workspace", "machine_id": null`, ""), apierr.CodeInvalidRequest, `{"field": "filesystem.machine_id"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := fixture.add(t, test.body)
			wantDetails(t, err, test.code, apierr.StatusForCode(test.code), test.details)

			if after := fixture.state(t); after != before {
				t.Fatalf("the record changed: %s", after)
			}
			if len(fixture.trip.reads) != 0 {
				t.Fatalf("the server read its machine: %q", fixture.trip.reads)
			}
		})
	}
}

// TestAddFilesystemAtAPathOfItsMachine adds Filesystems of another machine
// by paths of each accepted form: each is answered as that machine spells
// it, whatever system the server runs on, and a second spelling of a path
// is a repeat (storagepath holds the forms). A machine has paths of one
// form: the POSIX ones are sandbox's, and the Windows ones pc's.
func TestAddFilesystemAtAPathOfItsMachine(t *testing.T) {
	fixture := newOtherMachineRecord(t)
	pc := addMachine(t, fixture.client, `{"slug": "pc"}`)
	added := map[string]apiv1.StorageID{}
	for _, test := range []struct {
		path, answered, uri string
		created             bool
	}{
		{"/mnt/work", "/mnt/work", "file:///mnt/work", true},
		{"c:/data/", `C:\data`, "file:///C:/data", true},
		{`C:\data`, `C:\data`, "file:///C:/data", false},
		{`C:\Data`, `C:\Data`, "file:///C:/Data", true},
		{"/C:/data", "/C:/data", "file:///C%3A/data", true},
		{"C:/", `C:\`, "file:///C:", true},
		{"//NAS/Lab/data", `\\NAS\Lab\data`, "file://nas/lab/data", true},
		{`\\nas\lab\data\`, `\\NAS\Lab\data`, "file://nas/lab/data", false},
		{"/nas/lab/data", "/nas/lab/data", "file:///nas/lab/data", true},
	} {
		t.Run(test.path, func(t *testing.T) {
			machine := pc.ID
			if strings.HasPrefix(test.answered, "/") {
				machine = fixture.sandbox.ID
			}
			response, err := fixture.add(t, `{"filesystem": {"path": `+jsonText(t, test.path)+`, "machine_id": "`+machine+`"}}`)
			if err != nil {
				t.Fatal(err)
			}
			result := response.JSON201
			if !test.created {
				result = response.JSON200
			}
			if result == nil || result.Created != test.created {
				t.Fatalf("add = %d %s, want created %v", response.StatusCode(), response.Body, test.created)
			}
			settings := result.Storage.Filesystem
			if settings == nil || settings.Path != test.answered || result.Storage.URI != test.uri {
				t.Errorf("answered %+v at %q, want %q at %q", settings, result.Storage.URI, test.answered, test.uri)
			}
			if id, recorded := added[test.answered]; recorded == test.created || recorded && id != result.Storage.ID {
				t.Errorf("the Filesystem is %s, recorded before as %q", result.Storage.ID, id)
			}
			added[test.answered] = result.Storage.ID
		})
	}
}

// firmlinks is count firmlinks of a boot volume group, in order.
func firmlinks(count int) string {
	pairs := make([]string, count)
	for index := range pairs {
		pairs[index] = fmt.Sprintf(`{"machine_path": "/f%03d", "filesystem_path": "f%03d"}`, index, index)
	}
	return strings.Join(pairs, ", ")
}

// TestAddFilesystemRefusesTwoAtOnePlace refuses an add, new or repeated, that
// would put two Filesystems of another machine at one place, naming the
// other and writing nothing; a disk mounted inside another Filesystem is at
// a place of its own (api/v1/spec/api/addStorage.md, Two Filesystems at one place).
func TestAddFilesystemRefusesTwoAtOnePlace(t *testing.T) {
	const data = "/System/Volumes/Data"
	const users = `, "boot_volume_group": {"firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}]}`
	for _, test := range []struct {
		name     string
		recorded []string // each a path and what follows it in settings
		refused  string
		other    []int // the Filesystems of recorded that can be named, none for no refusal
	}{
		{"a group beside /", []string{`"/"`}, `"` + data + `"` + users, []int{0}},
		{"/ beside a group", []string{`"` + data + `"` + users}, `"/"`, []int{0}},
		{"a second group", []string{`"` + data + `"` + users}, `"/Volumes/Data"` + users, []int{0}},
		{"a repeat that gives a group beside /", []string{`"` + data + `"`, `"/"`}, `"` + data + `"` + users, []int{1}},
		{"one place through a firmlink", []string{`"` + data + `"` + users, `"` + data + `/Users/lab"`}, `"/Users/lab"`, []int{1}},
		{"a group that joins two places", []string{`"` + data + `"`, `"/Users/lab"`, `"` + data + `/Users/lab"`}, `"` + data + `"` + users, []int{1, 2}},
		{"a disk inside another", []string{`"` + data + `"` + users}, `"/Users/lab"`, nil},
		{"a group around a disk", []string{`"` + data + `"`, `"/Users/lab"`}, `"` + data + `"` + users, nil},
		{"a repeat that gives no group", []string{`"` + data + `"` + users}, `"` + data + `"`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newOtherMachineRecord(t)
			body := func(settings string) string {
				return `{"filesystem": {"machine_id": "` + fixture.sandbox.ID + `", "path": ` + settings + `}}`
			}
			var ids []apiv1.StorageID
			for _, settings := range test.recorded {
				added, err := fixture.add(t, body(settings))
				if err != nil || added.JSON201 == nil {
					t.Fatalf("add %s = %v", settings, err)
				}
				ids = append(ids, added.JSON201.Storage.ID)
			}

			before := fixture.state(t)
			_, err := fixture.add(t, body(test.refused))
			if test.other == nil {
				if err != nil {
					t.Fatalf("add %s = %v, want it taken", test.refused, err)
				}
				return
			}
			details := wantFailure(t, err, apierr.CodeFilesystemConflict, http.StatusConflict).Details()
			if named := slices.ContainsFunc(test.other, func(index int) bool { return details["storage_id"] == ids[index] }); !named || details["reason"] != "same_place" || len(details) != 2 {
				t.Errorf("details = %v, want the storage_id of one of %v of %q", details, test.other, ids)
			}
			if after := fixture.state(t); after != before {
				t.Errorf("the record changed: %s", after)
			}
		})
	}
}

// TestAddFilesystemRecordsTheBootVolumeGroupGiven adds a Mac's boot disk of
// another machine with the boot volume group its client read, and answers
// it; the server reads nothing of its own disks.
func TestAddFilesystemRecordsTheBootVolumeGroupGiven(t *testing.T) {
	fixture := newOtherMachineRecord(t)
	added, err := fixture.add(t, `{"filesystem": {"path": "/System/Volumes/Data", "machine_id": "`+fixture.sandbox.ID+`",
		"boot_volume_group": {"firmlinks": [{"machine_path": "/Users", "filesystem_path": "Users"}, {"machine_path": "/usr/local", "filesystem_path": "usr/local"}]}}}`)
	if err != nil || added.JSON201 == nil {
		t.Fatalf("add = %v", err)
	}
	settings := added.JSON201.Storage.Filesystem
	want := apiv1.BootVolumeGroup{Firmlinks: []apiv1.Firmlink{{MachinePath: "/Users", FilesystemPath: "Users"}, {MachinePath: "/usr/local", FilesystemPath: "usr/local"}}}
	if !reflect.DeepEqual(settings.BootVolumeGroup, &want) {
		t.Errorf("boot_volume_group = %+v, want %+v", settings.BootVolumeGroup, want)
	}
	if len(fixture.trip.reads) != 0 {
		t.Errorf("the server read its machine: %q", fixture.trip.reads)
	}
}

// TestAddFilesystemOfTheServersOwnMachineByID adds a folder with the ID of
// the server's own machine as it adds one without it: it reads the disk,
// and finds the Filesystem recorded there.
func TestAddFilesystemOfTheServersOwnMachineByID(t *testing.T) {
	record := newMachineRecord(t)
	id, root := record.addFilesystem(t, "lab")
	client := localClient(t, record.backend)
	own, err := client.GetMachineWithResponse(t.Context(), "lab-box")
	if err != nil || own.JSON200 == nil {
		t.Fatalf("get lab-box = %v", err)
	}

	body := `{"refresh": false, "filesystem": {"path": ` + jsonText(t, filepath.FromSlash(root)) + `, "machine_id": "` + own.JSON200.ID + `", "mount_only": false}}`
	response, err := client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK || response.JSON200 == nil || response.JSON200.Storage.ID != id {
		t.Fatalf("add with the own machine's ID = %d %s", response.StatusCode(), response.Body)
	}

	missing := `{"filesystem": {"path": ` + jsonText(t, filepath.Join(root, "missing")) + `, "machine_id": "` + own.JSON200.ID + `"}}`
	_, err = client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(missing))
	wantDetails(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "filesystem.path"}`)
}

// TestAddFilesystemOfAnotherMachineAtTheOwnMachinesPath adds a Filesystem
// of another machine at the path of one of the server's: the two are
// distinct, each of its own machine.
func TestAddFilesystemOfAnotherMachineAtTheOwnMachinesPath(t *testing.T) {
	record := newMachineRecord(t)
	id, root := record.addFilesystem(t, "lab")
	client := localClient(t, record.backend)
	sandbox := addMachine(t, client, `{"slug": "sandbox"}`)

	body := `{"filesystem": {"path": ` + jsonText(t, filepath.FromSlash(root)) + `, "machine_id": "` + sandbox.ID + `"}}`
	response, err := client.AddStorageWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusCreated || response.JSON201 == nil || response.JSON201.Storage.ID == id {
		t.Fatalf("add = %d %s, want a new Filesystem", response.StatusCode(), response.Body)
	}
}

// TestAddFilesystemOfAnotherMachineRequiresTheMarkerFound records that a
// Filesystem requires its marker once a client says it found it there, which no
// later request undoes. The marker of any other Filesystem is refused, and
// changes nothing.
func TestAddFilesystemOfAnotherMachineRequiresTheMarkerFound(t *testing.T) {
	fixture := newOtherMachineRecord(t)
	add := func(path, more string) (*apiv1.AddStorageResponse, error) {
		return fixture.add(t, `{"filesystem": {"path": "`+path+`", "machine_id": "`+fixture.sandbox.ID+`"`+more+`}}`)
	}
	var ids []string
	for _, path := range []string{"/workspace", "/other"} {
		added, err := add(path, "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, added.JSON201.Storage.ID)
	}

	before := fixture.state(t)
	_, err := add("/workspace", `, "marker_id": "`+ids[1]+`"`)
	wantDetails(t, err, apierr.CodeMarkerConflict, http.StatusConflict, `{"reason": "recorded_elsewhere", "marker_path": "/workspace/.varveio-fs", "marker_id": "`+ids[1]+`", "found_path": "/workspace",
		"storage_id": "`+ids[1]+`", "slug": null, "machine_id": "`+fixture.sandbox.ID+`", "recorded_path": "/other"}`)
	if after := fixture.state(t); after != before {
		t.Errorf("the record changed: %s", after)
	}

	for _, more := range []string{`, "marker_id": "` + strings.ToUpper(ids[0]) + `"`, ""} {
		again, err := add("/workspace", more)
		if err != nil {
			t.Fatal(err)
		}
		if again.JSON200 == nil || !again.JSON200.Storage.Filesystem.MarkerRequired {
			t.Errorf("add with %q = %s, want the marker required", more, again.Body)
		}
	}
}
