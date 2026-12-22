// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// patchMachine sends body to updateMachine, or to updateRecordMachine when
// machine is "".
func patchMachine(t *testing.T, client *apiv1.ClientWithResponses, machine, body string) (*apiv1.Machine, []byte, error) {
	t.Helper()
	const media = "application/merge-patch+json"
	if machine == "" {
		response, err := client.UpdateRecordMachineWithBodyWithResponse(t.Context(), media, strings.NewReader(body))
		if err != nil {
			return nil, nil, err
		}
		return response.JSON200, response.Body, nil
	}
	response, err := client.UpdateMachineWithBodyWithResponse(t.Context(), machine, media, strings.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	return response.JSON200, response.Body, nil
}

// recordState is what getRecord and listMachines answer, as they came.
func recordState(t *testing.T, client *apiv1.ClientWithResponses) string {
	t.Helper()
	record, err := client.GetRecordWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	machines, err := client.ListMachinesWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(record.Body) + string(machines.Body)
}

func TestNewRecordHasNoMachine(t *testing.T) {
	record := newMachineRecord(t)
	record.entries = []mounts.Entry{{Mount: mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"}, Kind: mounts.KindLocal, Suggestion: mounts.Ticked}}
	for name, client := range clients(t, NewHandler(record.backend)) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			before := recordState(t, client)
			got, err := client.GetRecordWithResponse(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			wantJSON(t, got.JSON200, `{"home_path": "`+testHome+`", "own_machine": null, "default_machine_slug": "lab-box", "server": `+wantTestServer(t)+`}`)
			listed, err := client.ListMachinesWithResponse(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			wantJSON(t, listed.JSON200, `{"items": [], "total": 0, "next_cursor": null}`)

			// Correction 1: "-" reports the mounts of a record with no
			// machine, names no machine and no Filesystem, and creates none.
			mounted, err := client.ListMachineMountsWithResponse(ctx, recordMachineParam, nil)
			if err != nil {
				t.Fatal(err)
			}
			var report map[string]any
			if err := json.Unmarshal(mounted.Body, &report); err != nil {
				t.Fatal(err)
			}
			if mounted.StatusCode() != http.StatusOK || report["machine_id"] != nil {
				t.Fatalf("mounts = %d %s", mounted.StatusCode(), mounted.Body)
			}
			mountsOf, _ := report["mounts"].([]any)
			if len(mountsOf) != 1 || mountsOf[0].(map[string]any)["storage_id"] != nil {
				t.Fatalf("mounts = %s", mounted.Body)
			}
			if after := recordState(t, client); after != before {
				t.Fatalf("asking changed the record:\n%s\n%s", before, after)
			}

			// No other route takes "-", and a machine named must exist.
			for _, param := range []string{"-", "devbox", "mch_00000000000000000000"} {
				_, err := client.GetMachineWithResponse(ctx, param)
				failure := wantFailure(t, err, apierr.CodeMachineNotFound, http.StatusNotFound)
				if failure.Details()["machine"] != param {
					t.Errorf("show %s: details %v", param, failure.Details())
				}
			}
			_, err = client.CheckMachineFilesystemMarkersWithResponse(ctx, "-")
			wantFailure(t, err, apierr.CodeMachineNotFound, http.StatusNotFound)
			_, err = client.ListMachineMountsWithResponse(ctx, "devbox", nil)
			wantFailure(t, err, apierr.CodeMachineNotFound, http.StatusNotFound)
		})
	}
}

// TestUpdateRecordMachineCreatesIt patches the record's machine before
// the record has one: a body the server refuses (a null slug, a member the
// schema lacks) or one storage refuses (a key outside the grammar) creates
// nothing, and a slug creates the machine, answered and read back as the
// record's own machine, the one a Filesystem added is on. Storage's
// TestMachineUpdateRefusals holds every refusal of a patch's members.
func TestUpdateRecordMachineCreatesIt(t *testing.T) {
	record := newMachineRecord(t)
	client := record.client(t)
	ctx := t.Context()
	empty := recordState(t, client)

	for _, test := range []struct {
		body    string
		code    apierr.Code
		details string
	}{
		{`{"slug": "devbox", "tags": {"Owner": "dana"}}`, apierr.CodeInvalidKey, `{"key": "Owner", "reason": "grammar"}`},
		{`{"slug": null}`, apierr.CodeInvalidRequest, `{"field": "slug"}`},
		{`{"name": "devbox"}`, apierr.CodeInvalidRequest, `{"field": "name"}`},
	} {
		_, _, err := patchMachine(t, client, "", test.body)
		failure := wantFailure(t, err, test.code, http.StatusBadRequest)
		wantJSON(t, failure.Details(), test.details)
	}
	if after := recordState(t, client); after != empty {
		t.Fatalf("a refused patch changed the record:\n%s\n%s", empty, after)
	}

	created, _, err := patchMachine(t, client, "", `{"slug": "devbox"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.ID, "mch_") || created.CreatedAt != created.UpdatedAt {
		t.Fatalf("created = %+v", created)
	}
	wantJSON(t, created, `{"id": "`+created.ID+`", "slug": "devbox", "description": null, "tags": {}, "filesystem_count": 0,
		"created_at": `+jsonText(t, created.CreatedAt)+`, "updated_at": `+jsonText(t, created.UpdatedAt)+`}`)

	got, err := client.GetRecordWithResponse(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON(t, got.JSON200, `{"home_path": "`+testHome+`", "own_machine": `+jsonText(t, created)+`, "default_machine_slug": null, "server": `+wantTestServer(t)+`}`)

	// The record's machine is the one a Filesystem added is on.
	record.addFilesystem(t, "work")
	shown, err := client.GetMachineWithResponse(ctx, created.ID)
	if err != nil || shown.JSON200.FilesystemCount != 1 || shown.JSON200.Slug != "devbox" {
		t.Fatalf("show = %v %s", err, shown.Body)
	}
}

func TestUpdateRecordMachineTakesTheHostName(t *testing.T) {
	record := newMachineRecord(t)
	created, _, err := patchMachine(t, record.client(t), "", `{"description": "The lab dev box"}`)
	if err != nil {
		t.Fatal(err)
	}
	if created.Slug != "lab-box" || created.Description == nil || *created.Description != "The lab dev box" {
		t.Fatalf("created = %+v", created)
	}
}

func TestUpdateRecordMachineWithoutAHostName(t *testing.T) {
	record := newMachineRecordOn(t, "s3")
	server := httptest.NewServer(responsecheck.Handler(t, NewHandler(record.backend)))
	t.Cleanup(server.Close)
	client, err := apiclient.Remote(server.URL+"/api/v1", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	empty := recordState(t, client)

	_, _, err = patchMachine(t, client, "", `{"description": "The lab dev box"}`)
	failure := wantFailure(t, err, apierr.CodeSlugRequired, http.StatusBadRequest)
	wantJSON(t, failure.Details(), `{"resource": "machine", "candidate": "s3", "reason": "reserved"}`)
	if after := recordState(t, client); after != empty || !strings.Contains(after, `"default_machine_slug":null`) {
		t.Fatalf("record = %s", after)
	}
}

// TestUpdateMachineDescriptionAndTags edits a machine by its ID and by its
// slug: the answer is the machine as getMachine reads it, a null slug is
// refused naming it, and null removes the description and every tag.
// Storage's TestMachineUpdateRefusals holds which edits are refused and
// that a refused one writes nothing; the record's conformance suite
// (Machines/Update) what each edit stores and when updated_at moves.
func TestUpdateMachineDescriptionAndTags(t *testing.T) {
	record := newMachineRecord(t)
	client := record.client(t)
	created, _, err := patchMachine(t, client, "", `{"slug": "devbox"}`)
	if err != nil {
		t.Fatal(err)
	}

	edited, body, err := patchMachine(t, client, created.ID, `{"description": "The lab dev box", "tags": {"owner": "dana", "site": "lab-2"}}`)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON(t, edited, `{"id": "`+created.ID+`", "slug": "devbox", "description": "The lab dev box", "tags": {"owner": "dana", "site": "lab-2"},
		"filesystem_count": 0, "created_at": `+jsonText(t, created.CreatedAt)+`, "updated_at": `+jsonText(t, edited.UpdatedAt)+`}`)
	shown, err := client.GetMachineWithResponse(t.Context(), "devbox")
	if err != nil || string(shown.Body) != string(body) {
		t.Fatalf("shown:\n%s\nwant\n%s", shown.Body, body)
	}

	_, _, err = patchMachine(t, client, "devbox", `{"slug": null}`)
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	wantJSON(t, failure.Details(), `{"field": "slug"}`)

	cleared, _, err := patchMachine(t, client, "devbox", `{"description": null, "tags": null}`)
	if err != nil || cleared.Description != nil || len(cleared.Tags) != 0 {
		t.Fatalf("cleared = %v %+v", err, cleared)
	}
}

func TestRenameMachine(t *testing.T) {
	record := newMachineRecord(t)
	client := record.client(t)
	work, _ := record.addFilesystem(t, "work")
	machine, _, err := patchMachine(t, client, "", `{"slug": "devbox", "tags": {"owner": "dana"}}`)
	if err != nil {
		t.Fatal(err)
	}
	record.addOtherMachine(t, "rig")

	// Varve wrote its machine's slug on one of its own folders, and a
	// person wrote the same text under another key.
	record.exec(t, `INSERT INTO path_tags (storage_pk, path, key, value)
SELECT storage_pk, '', 'varve.machine_slug', 'devbox' FROM storage_resources WHERE slug = 'work'`)
	record.exec(t, `INSERT INTO path_tags (storage_pk, path, key, value)
SELECT storage_pk, '', 'host', 'devbox' FROM storage_resources WHERE slug = 'work'`)

	for slug, resource := range map[string]string{"work": "filesystem", "rig": "machine"} {
		_, _, err := patchMachine(t, client, "devbox", `{"slug": "`+slug+`", "description": "not written"}`)
		failure := wantFailure(t, err, apierr.CodeSlugInUse, http.StatusConflict)
		if failure.Details()["slug"] != slug || failure.Details()["resource"] != resource || !strings.Contains(failure.Details()["id"].(string), "_") {
			t.Errorf("%s: details %v", slug, failure.Details())
		}
	}
	for _, slug := range []string{"file", "c", "mch_d6jc2rofctc5g3p2m7f0", "Box"} {
		_, _, err := patchMachine(t, client, "devbox", `{"slug": "`+slug+`"}`)
		wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	}

	renamed, _, err := patchMachine(t, client, "devbox", `{"slug": "box"}`)
	if err != nil {
		t.Fatal(err)
	}
	if renamed.ID != machine.ID || renamed.CreatedAt != machine.CreatedAt || renamed.Slug != "box" || renamed.Tags["owner"] != "dana" || renamed.Description != nil {
		t.Fatalf("renamed = %+v", renamed)
	}
	_, err = client.GetMachineWithResponse(t.Context(), "devbox")
	wantFailure(t, err, apierr.CodeMachineNotFound, http.StatusNotFound)

	storageShown, err := client.GetStorageWithResponse(t.Context(), work)
	if err != nil || filesystemSettings(t, *storageShown.JSON200).MachineID != machine.ID {
		t.Fatalf("work = %v %s", err, storageShown.Body)
	}
	root, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: ""})
	if err != nil {
		t.Fatal(err)
	}
	if root.JSON200.Tags["varve.machine_slug"] != "box" || root.JSON200.Tags["host"] != "devbox" {
		t.Fatalf("root tags = %v", root.JSON200.Tags)
	}
	if !root.JSON200.UpdatedAt.Equal(renamed.UpdatedAt.Time) {
		t.Fatalf("root updated_at %v, rename at %v", root.JSON200.UpdatedAt, renamed.UpdatedAt)
	}

	listed, err := client.ListMachinesWithResponse(t.Context(), &apiv1.ListMachinesParams{})
	if err != nil {
		t.Fatal(err)
	}
	if listed.JSON200.Total != 2 || listed.JSON200.Items[0].Slug != "box" || listed.JSON200.Items[1].Slug != "rig" {
		t.Fatalf("list = %s", listed.Body)
	}
}

func TestListMachinesPages(t *testing.T) {
	record := newMachineRecord(t)
	record.addOtherMachine(t, "beta")
	record.addOtherMachine(t, "alpha")
	record.addOtherMachine(t, "gamma")
	client := record.client(t)
	ctx := t.Context()

	var slugs []string
	var firstCursor *string
	limit := 1
	params := &apiv1.ListMachinesParams{Limit: &limit}
	for range 4 {
		page, err := client.ListMachinesWithResponse(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		if page.JSON200.Total != 3 || len(page.JSON200.Items) == 0 {
			t.Fatalf("page = %s", page.Body)
		}
		for _, item := range page.JSON200.Items {
			slugs = append(slugs, item.Slug)
		}
		if page.JSON200.NextCursor == nil {
			break
		}
		if firstCursor == nil {
			firstCursor = page.JSON200.NextCursor
		}
		params = &apiv1.ListMachinesParams{Limit: &limit, Cursor: page.JSON200.NextCursor}
	}
	if strings.Join(slugs, " ") != "alpha beta gamma" || firstCursor == nil {
		t.Fatalf("slugs = %v", slugs)
	}

	// A cursor is valid only with the request that issued it, limit included.
	otherLimit := 2
	_, err := client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Limit: &otherLimit, Cursor: firstCursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	_, err = client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Cursor: firstCursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	cursor := "not-a-cursor"
	_, err = client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Cursor: &cursor})
	wantFailure(t, err, apierr.CodeInvalidCursor, http.StatusBadRequest)
	zero, most, tooMany := 0, 1000, 1001
	for _, refused := range []int{zero, tooMany} {
		_, err = client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Limit: &refused})
		wantDetails(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest, `{"field": "limit"}`)
	}
	if whole, err := client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Limit: &most}); err != nil || whole.JSON200 == nil || len(whole.JSON200.Items) != 3 || whole.JSON200.NextCursor != nil {
		t.Fatalf("limit 1000 = %v, %v", whole, err)
	}
}

func TestListMachineMounts(t *testing.T) {
	record := newMachineRecord(t)
	work, root := record.addFilesystem(t, "work")
	root = filepath.FromSlash(root)
	record.addOtherMachine(t, "rig")
	record.entries = []mounts.Entry{
		{
			Mount:            mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"},
			Kind:             mounts.KindLocal,
			Suggestion:       mounts.Ticked,
			MountsLeftOut:    1,
			MarkerSuggestion: mounts.Unticked,
			Capacity:         &mounts.Capacity{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: 300},
		},
		{
			Mount:      mounts.Mount{Point: "/proc", Source: "proc", Type: "proc"},
			Kind:       mounts.KindMemory,
			Suggestion: mounts.Hidden,
			Under:      "/",
		},
		{
			Mount:            mounts.Mount{Point: root, Source: "/dev/sdb1", Type: "xfs", Name: "scratch"},
			Kind:             mounts.KindLocal,
			Suggestion:       mounts.Unticked,
			Under:            "/",
			CountedIn:        "/",
			MarkerSuggestion: mounts.Ticked,
		},
	}
	client := record.client(t)
	ctx := t.Context()
	recorded, err := client.GetRecordWithResponse(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	own := recorded.JSON200.OwnMachine

	var reports []string
	for _, param := range []string{"-", own.Slug, own.ID} {
		got, err := client.ListMachineMountsWithResponse(ctx, param, nil)
		if err != nil {
			t.Fatal(err)
		}
		reports = append(reports, string(got.Body))
	}
	if reports[0] != reports[1] || reports[1] != reports[2] {
		t.Fatalf("the three names of the machine answer differently:\n%s", strings.Join(reports, "\n"))
	}
	var report apiv1.MountReport
	if err := json.Unmarshal([]byte(reports[0]), &report); err != nil {
		t.Fatal(err)
	}
	wantJSON(t, report, `{"machine_id": "`+own.ID+`", "mounts": [
		{"path": "/", "device": "/dev/sda1", "filesystem_type": "ext4", "kind": "local", "label": null,
		 "recommendation": "add", "marker_recommended": false, "container_root": false, "docker_volume": null,
		 "covered_by": null, "parent_path": null, "omitted_mount_count": 1, "omitted_reason": null,
		 "space": {"total_bytes": 1000, "free_bytes": 400, "available_bytes": 300}, "storage_id": null},
		{"path": `+quote(root)+`, "device": "/dev/sdb1", "filesystem_type": "xfs", "kind": "local", "label": "scratch",
		 "recommendation": "skip", "marker_recommended": true, "container_root": false, "docker_volume": null,
		 "covered_by": "/", "parent_path": "/", "omitted_mount_count": 0, "omitted_reason": null,
		 "space": null, "storage_id": "`+work+`"}]}`)

	all := true
	everything, err := client.ListMachineMountsWithResponse(ctx, "-", &apiv1.ListMachineMountsParams{All: &all})
	if err != nil || len(everything.JSON200.Mounts) != 3 || everything.JSON200.Mounts[1].Recommendation != apiv1.MountRecommendationHide {
		t.Fatalf("all = %v %s", err, everything.Body)
	}

	_, err = client.ListMachineMountsWithResponse(ctx, "rig", nil)
	failure := wantFailure(t, err, apierr.CodeOnOtherMachine, http.StatusConflict)
	if id, _ := failure.Details()["machine_id"].(string); !strings.HasPrefix(id, "mch_") || id == own.ID {
		t.Errorf("details %v", failure.Details())
	}

	record.backend.Mounts = func(context.Context) ([]mounts.Entry, error) { return nil, errors.ErrUnsupported }
	_, err = record.client(t).ListMachineMountsWithResponse(ctx, "-", nil)
	wantFailure(t, err, apierr.CodeNotImplemented, http.StatusNotImplemented)
	record.backend.Mounts = nil
	_, err = record.client(t).ListMachineMountsWithResponse(ctx, "-", nil)
	wantFailure(t, err, apierr.CodeNotImplemented, http.StatusNotImplemented)
}

// TestListMachineMountsBytes checks the exact bytes of the report, before
// and after the record has a machine: machine_id null, then the machine's.
func TestListMachineMountsBytes(t *testing.T) {
	record := newMachineRecord(t)
	record.entries = []mounts.Entry{{
		Mount:            mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"},
		Kind:             mounts.KindLocal,
		Suggestion:       mounts.Ticked,
		MarkerSuggestion: mounts.Unticked,
	}}
	handler := responsecheck.Handler(t, NewHandler(record.backend))
	mount := `{"container_root":false,"covered_by":null,"device":"/dev/sda1","docker_volume":null,` +
		`"filesystem_type":"ext4","kind":"local","label":null,"marker_recommended":false,` +
		`"omitted_mount_count":0,"omitted_reason":null,"parent_path":null,"path":"/",` +
		`"recommendation":"add","space":null,"storage_id":null}`

	body := func() string {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/machines/-/mounts", nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("mounts = %d %q %s", response.Code, response.Header().Get("Content-Type"), response.Body)
		}
		return response.Body.String()
	}

	if got, want := body(), `{"machine_id":null,"mounts":[`+mount+`]}`+"\n"; got != want {
		t.Fatalf("no machine:\ngot  %q\nwant %q", got, want)
	}

	record.addFilesystem(t, "work")
	recorded, err := record.client(t).GetRecordWithResponse(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := body(), `{"machine_id":"`+recorded.JSON200.OwnMachine.ID+`","mounts":[`+mount+`]}`+"\n"; got != want {
		t.Fatalf("own machine:\ngot  %q\nwant %q", got, want)
	}
}

// TestListMachineMountsListsARecordedSystemMount checks that a mount the
// proposal keeps out, a system folder's or a hidden one, is in the report
// once a Filesystem of this machine is recorded at it, with or without all,
// and that it takes nothing from the counts of the mount it is under.
func TestListMachineMountsListsARecordedSystemMount(t *testing.T) {
	record := newMachineRecord(t)
	work, root := record.addFilesystem(t, "work")
	table := []mounts.Mount{
		{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
		{Point: "/boot/efi", Root: "/", Device: "8:15", Type: "vfat", Source: "/dev/sda15"},
		{Point: "/dev", Root: "/", Device: "0:5", Type: "devtmpfs", Source: "udev"},
		{Point: "/dev/shm", Root: "/", Device: "0:26", Type: "tmpfs", Source: "tmpfs"},
	}
	devices := map[string]uint64{"/": 1, "/boot/efi": 2}
	record.entries = mounts.Propose(table, func(path string) (mounts.Point, error) {
		device, ok := devices[path]
		if !ok {
			t.Fatalf("inspected %s", path)
		}
		return mounts.Point{Device: device, Directory: true, Capacity: mounts.Capacity{TotalBytes: 1 << 30}}, nil
	})
	// Propose above takes a Linux mount table. Map those points onto an
	// absolute native fixture drive only at the API and record boundary.
	native := func(point string) string {
		if point == "" || runtime.GOOS != "windows" {
			return point
		}
		return `Q:` + filepath.FromSlash(point)
	}
	for index := range record.entries {
		entry := &record.entries[index]
		entry.Point = native(entry.Point)
		entry.Under = native(entry.Under)
		entry.CountedIn = native(entry.CountedIn)
	}

	client := record.client(t)
	all := true

	report := func(params *apiv1.ListMachineMountsParams) []string {
		t.Helper()
		got, err := client.ListMachineMountsWithResponse(t.Context(), "-", params)
		if err != nil {
			t.Fatal(err)
		}
		var listed []string
		for _, mount := range got.JSON200.Mounts {
			line := fmt.Sprintf("%s %s left=%d", mount.Path, mount.Recommendation, mount.OmittedMountCount)
			if mount.StorageID != nil {
				line += " " + *mount.StorageID
			}
			listed = append(listed, line)
		}
		return listed
	}
	placeWorkAt := func(from, to string) {
		t.Helper()
		record.exec(t, `UPDATE storage_resources SET current_locator = ? WHERE current_locator = ?`,
			diskTestURI(to), diskTestURI(from))
	}
	tests := []struct {
		place string
		some  []string
		all   []string
	}{
		{
			place: root,
			some:  []string{native("/") + " add left=1"},
			all:   []string{native("/") + " add left=1", native("/boot/efi") + " hide left=0"},
		},
		{
			place: native("/dev/shm"),
			some:  []string{native("/") + " add left=1", native("/dev/shm") + " skip left=0 " + work},
			all:   []string{native("/") + " add left=1", native("/boot/efi") + " hide left=0", native("/dev/shm") + " skip left=0 " + work},
		},
		{
			place: native("/boot/efi"),
			some:  []string{native("/") + " add left=1", native("/boot/efi") + " hide left=0 " + work},
			all:   []string{native("/") + " add left=1", native("/boot/efi") + " hide left=0 " + work},
		},
	}
	place := root
	for _, test := range tests {
		placeWorkAt(place, test.place)
		place = test.place
		if got := report(nil); !slices.Equal(got, test.some) {
			t.Errorf("work at %s, without all: %q, want %q", test.place, got, test.some)
		}
		if got := report(&apiv1.ListMachineMountsParams{All: &all}); !slices.Equal(got, test.all) {
			t.Errorf("work at %s, with all: %q, want %q", test.place, got, test.all)
		}
	}
}

// TestListMachineMountsListsARecordedSecondMount checks that a bind of a
// whole volume, which the proposal folds into the volume's first mount
// point, is in the report once a Filesystem of this machine is recorded at
// it, with or without all, while the first mount point stays the
// volume's entry and the counts stay as they are.
func TestListMachineMountsListsARecordedSecondMount(t *testing.T) {
	record := newMachineRecord(t)
	work, _ := record.addFilesystem(t, "work")
	table := []mounts.Mount{
		{Point: "/", Root: "/", Device: "8:1", Type: "ext4", Source: "/dev/sda1"},
		{Point: "/mnt/a", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
		{Point: "/mnt/b", Root: "/", Device: "8:17", Type: "ext4", Source: "/dev/sdb1"},
	}
	devices := map[string]uint64{"/": 1, "/mnt/a": 2, "/mnt/b": 2}
	record.entries = mounts.Propose(table, func(path string) (mounts.Point, error) {
		device, ok := devices[path]
		if !ok {
			t.Fatalf("inspected %s", path)
		}
		return mounts.Point{Device: device, Directory: true, Capacity: mounts.Capacity{TotalBytes: 1 << 30}}, nil
	})
	record.placeFilesystem(t, "work", "/mnt/b")

	want := []string{"/ add left=1", "/mnt/a add left=0", "/mnt/b skip left=0 " + work}
	assertMountReport(t, record.client(t), want)
}

// TestListMachineMountsListsARecordedFinderHiddenVolume checks that a Mac
// volume Finder does not show, which the proposal leaves out of its tree, is
// in the report once a Filesystem of this machine is recorded at its mount
// point, with or without all, uninspected and taking nothing from the
// counts.
func TestListMachineMountsListsARecordedFinderHiddenVolume(t *testing.T) {
	record := newMachineRecord(t)
	work, _ := record.addFilesystem(t, "work")
	disk := mounts.Capacity{TotalBytes: 100}
	table := []mounts.Volume{
		{Point: "/", Source: "/dev/disk3s1s1", Type: "apfs", Flags: mounts.VolumeFlags{Local: true, Root: true}, Capacity: disk},
		{Point: "/System/Volumes/Data", Source: "/dev/disk3s5", Type: "apfs", Flags: mounts.VolumeFlags{Local: true, DontBrowse: true, Data: true}, Capacity: disk},
		{Point: "/Volumes/Hidden", Source: "/dev/disk4s1", Type: "apfs", Flags: mounts.VolumeFlags{Local: true, DontBrowse: true}, Capacity: disk},
	}
	record.entries = mounts.ProposeMacOS(table, []string{"/Users", "/Volumes"}, map[string]string{"Macintosh HD": "/"}, func(path string) (mounts.Point, error) {
		if path != "/System/Volumes/Data" {
			t.Fatalf("inspected %s", path)
		}
		return mounts.Point{Device: 1, Directory: true}, nil
	})
	record.placeFilesystem(t, "work", "/Volumes/Hidden")

	want := []string{"/System/Volumes/Data add left=0", "/Volumes/Hidden skip left=0 " + work}
	assertMountReport(t, record.client(t), want)
}

// placeFilesystem records the Filesystem of the slug at the directory
// place.
func (record *machineRecord) placeFilesystem(t *testing.T, slug, place string) {
	t.Helper()
	record.exec(t, `UPDATE storage_resources SET current_locator = ? WHERE slug = ?`,
		(&url.URL{Scheme: "file", Path: place}).String(), slug)
}

// assertMountReport checks the report of the record's own machine, with and
// without all, as path, recommendation, omitted count and storage ID.
func assertMountReport(t *testing.T, client *apiv1.ClientWithResponses, want []string) {
	t.Helper()

	all := true
	for _, params := range []*apiv1.ListMachineMountsParams{nil, {All: &all}} {
		got, err := client.ListMachineMountsWithResponse(t.Context(), "-", params)
		if err != nil {
			t.Fatal(err)
		}
		if got.JSON200 == nil {
			t.Fatalf("status %d: %s", got.StatusCode(), got.Body)
		}
		var listed []string
		for _, mount := range got.JSON200.Mounts {
			line := fmt.Sprintf("%s %s left=%d", mount.Path, mount.Recommendation, mount.OmittedMountCount)
			if mount.StorageID != nil {
				line += " " + *mount.StorageID
			}
			listed = append(listed, line)
		}
		if !slices.Equal(listed, want) {
			t.Errorf("all=%v: %q, want %q", params != nil, listed, want)
		}
	}
}

// markerDisk is a marker disk whose tops are supplied by the test: the
// mount identity of each Filesystem's place, and what its marker says.
type markerDisk struct {
	storage.MarkerDisk
	tops map[string]storage.TopMarker
}

func (disk markerDisk) ReadTop(_ context.Context, directory string) (storage.TopMarker, error) {
	top, ok := disk.tops[directory]
	if !ok {
		return storage.TopMarker{}, storage.ErrDirectoryUnreachable
	}
	return top, nil
}

func TestCheckMachineFilesystemMarkers(t *testing.T) {
	record := newMachineRecord(t)
	client := record.client(t)
	ctx := t.Context()
	places := map[string]string{}
	var ids []string
	for _, slug := range []string{"absent", "inside", "other", "share", "plain"} {
		id, root := record.addFilesystem(t, slug)
		places[slug] = filepath.FromSlash(root)
		ids = append(ids, id)
	}
	record.addOtherMachine(t, "rig")
	recorded, err := client.GetRecordWithResponse(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	own := recorded.JSON200.OwnMachine

	checked, err := client.CheckMachineFilesystemMarkersWithResponse(ctx, own.Slug)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON(t, checked.JSON200, `{"machine_id": "`+own.ID+`", "eligible_count": 0, "checked_count": 0, "unchecked": [], "unreachable": []}`)

	// Every Filesystem but plain requires its marker. absent is the top of
	// a mount with no marker; inside is a folder inside a mount; other's
	// top holds another Filesystem's marker; share is on a network mount
	// and is never opened.
	record.exec(t, `UPDATE storage_resources SET marker_expected = 1 WHERE slug <> 'plain'`)
	volumeRoot := filepath.VolumeName(places["inside"]) + string(filepath.Separator)
	top := func(slug string) mounts.Location { return mounts.Location{Point: places[slug], Mount: slug} }
	supplied := storage.Machine{
		Markers: markerDisk{tops: map[string]storage.TopMarker{
			places["absent"]: {Location: top("absent"), State: storage.MarkerAbsent},
			places["inside"]: {Location: mounts.Location{Point: volumeRoot, Path: filepath.ToSlash(strings.TrimPrefix(places["inside"], volumeRoot)), Mount: "root"}},
			places["other"]:  {Location: top("other"), State: storage.MarkerNamed, ID: ids[4]},
		}},
		MountTops: func(context.Context) ([]mounts.Top, error) {
			return []mounts.Top{{Point: volumeRoot, Kind: mounts.KindLocal}, {Point: places["share"], Kind: mounts.KindNetwork}}, nil
		},
	}
	// A second service over the same record reads those tops in place of
	// this machine's.
	checking := record.backend
	checking.Service = teststorage.New(record.store, supplied, storage.Readers{}, nil, nil)
	checker, err := apiclient.Local(responsecheck.Handler(t, NewHandler(checking)))
	if err != nil {
		t.Fatal(err)
	}

	before := recordState(t, client)
	checked, err = checker.CheckMachineFilesystemMarkersWithResponse(ctx, own.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Unreachable Filesystems come in ID order.
	unreachable := []string{
		`{"storage_id": "` + ids[0] + `", "path": ` + quote(places["absent"]) + `, "reason": "marker_missing", "marker_id": null}`,
		`{"storage_id": "` + ids[1] + `", "path": ` + quote(places["inside"]) + `, "reason": "not_a_mount", "marker_id": null}`,
		`{"storage_id": "` + ids[2] + `", "path": ` + quote(places["other"]) + `, "reason": "marker_mismatch", "marker_id": "` + ids[4] + `"}`,
	}
	slices.Sort(unreachable)
	wantJSON(t, checked.JSON200, `{"machine_id": "`+own.ID+`", "eligible_count": 4, "checked_count": 3,
		"unchecked": [{"storage_id": "`+ids[3]+`", "path": `+quote(places["share"])+`, "kind": "network"}],
		"unreachable": [`+strings.Join(unreachable, ",")+`]}`)
	if after := recordState(t, client); after != before {
		t.Fatalf("the check changed the record:\n%s\n%s", before, after)
	}

	_, err = checker.CheckMachineFilesystemMarkersWithResponse(ctx, "rig")
	wantFailure(t, err, apierr.CodeOnOtherMachine, http.StatusConflict)
	_, err = checker.CheckMachineFilesystemMarkersWithResponse(ctx, "nowhere")
	wantFailure(t, err, apierr.CodeMachineNotFound, http.StatusNotFound)
}

// TestMachineOperationsNeedTheirBackend leaves the record's home out of
// the backend: getRecord is not built there, and nothing defaults to one.
func TestMachineOperationsNeedTheirBackend(t *testing.T) {
	record := newMachineRecord(t)
	record.backend.Home = ""
	_, err := record.client(t).GetRecordWithResponse(t.Context(), nil)
	wantFailure(t, err, apierr.CodeNotImplemented, http.StatusNotImplemented)

	client := localClient(t, Backend{})
	_, err = client.ListMachinesWithResponse(t.Context(), nil)
	wantFailure(t, err, apierr.CodeNotImplemented, http.StatusNotImplemented)
}

func TestMountSpaceAboveInt64IsUnknown(t *testing.T) {
	entry := mounts.Entry{
		Mount:      mounts.Mount{Point: "/", Source: "/dev/sda1", Type: "ext4"},
		Kind:       mounts.KindLocal,
		Suggestion: mounts.Ticked,
		Capacity:   &mounts.Capacity{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: 300},
	}
	mount, err := mountFromEntry(entry, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := (apiv1.Space{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: 300}); mount.Space == nil || *mount.Space != want {
		t.Fatalf("space = %+v, want %+v", mount.Space, want)
	}

	for _, capacity := range []mounts.Capacity{
		{TotalBytes: math.MaxInt64 + 1, FreeBytes: 400, AvailableBytes: 300},
		{TotalBytes: math.MaxUint64, FreeBytes: math.MaxUint64, AvailableBytes: math.MaxUint64},
		{TotalBytes: 1000, FreeBytes: 400, AvailableBytes: math.MaxInt64 + 1},
	} {
		entry.Capacity = &capacity
		mount, err := mountFromEntry(entry, nil)
		if err != nil {
			t.Fatal(err)
		}
		if mount.Space != nil {
			t.Errorf("capacity %+v: space = %+v, want unknown", capacity, *mount.Space)
		}
	}
}
