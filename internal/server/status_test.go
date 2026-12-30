// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

func TestRecordStatusView(t *testing.T) {
	serve := openRefreshHandler(t)
	const (
		location = "location=%7B%22unplaced%22%3A%22unavailable%22%7D"
		under    = "under=%7B%22storage_id%22%3A%22fs_d6jc2s8fctc5g3p2m7g0%22%2C%22path%22%3A%22atlas%22%7D"
		// A machine the record does not have.
		elsewhere = "location=%7B%22id%22%3A%22mch_d6jc2s8fctc5g3p2m7g0%22%2C%22path%22%3A%22%2Fwork%22%7D"
	)

	for _, tc := range []struct {
		target string
		status int
		code   apiv1.ErrorCode
	}{
		{"/api/v1/record?" + location, http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?include=conventions", http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?" + under, http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?tag=team%3Datlas", http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record?view=counts", http.StatusBadRequest, apiv1.ErrorCodeINVALIDREQUEST},
		{"/api/v1/record/status?include=conventions", http.StatusNotFound, apiv1.ErrorCodeNOTFOUND},
		{"/api/v1/record?view=status&" + elsewhere, http.StatusNotFound, apiv1.ErrorCodeMACHINENOTFOUND},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.target, nil)
		response := httptest.NewRecorder()
		serve.ServeHTTP(response, request)

		var envelope apiv1.Error
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s = %d: %s", tc.target, response.Code, response.Body)
		}
		if response.Code != tc.status || envelope.Error.Code != tc.code {
			t.Errorf("%s = %d %s, want %d %s", tc.target, response.Code, response.Body, tc.status, tc.code)
		}
	}

	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/record", nil)
	response := httptest.NewRecorder()
	serve.ServeHTTP(response, request)

	var record map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK {
		t.Fatalf("the record without the view = %d %s: %v", response.Code, response.Body, err)
	}
	var server struct {
		Features []string `json:"features"`
	}
	if err := json.Unmarshal(record["server"], &server); err != nil {
		t.Fatalf("the record without the view = %s: server: %v", response.Body, err)
	}
	if _, has := record["status"]; has || record["home_path"] == nil || server.Features == nil {
		t.Errorf("the record without the view = %s, want its own members, the server's features and no status", response.Body)
	}
}

func TestRecordStatusEmptyView(t *testing.T) {
	serve := openRefreshHandler(t)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/record?view=status&include=conventions&location=%7B%22unplaced%22%3A%22unavailable%22%7D", nil)
	response := httptest.NewRecorder()
	serve.ServeHTTP(response, request)
	var record apiv1.Record
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK || record.Status == nil {
		t.Fatalf("status = %d %s: %v", response.Code, response.Body, err)
	}
	status := record.Status
	if status.Counts.FilesystemCount != 0 || status.Counts.BucketCount != 0 || status.Counts.RegisteredPathCount != 0 ||
		status.Here.State != apiv1.RecordStatusHereStateUnavailable || status.Here.Nearest != nil || status.Here.Target != nil ||
		status.Conventions == nil || status.Conventions.Items == nil || len(status.Conventions.Items) != 0 || status.Conventions.More {
		t.Fatalf("empty status = %s", response.Body)
	}
}

func TestRecordStatusConventionsReadFailure(t *testing.T) {
	serve := openRefreshHandler(t)
	const target = "/api/v1/record?view=status"

	var plain apiv1.Record
	refreshRequestJSON(t, serve, http.MethodGet, target, "", http.StatusOK, &plain)

	// The scope has valid syntax, but its machine is absent from the record.
	under := url.QueryEscape(`{"id":"mch_d6jc2s8fctc5g3p2m7g0","path":"/work"}`)
	response := httptest.NewRecorder()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target+"&include=conventions&under="+under, nil)
	serve.ServeHTTP(response, request)
	var record apiv1.Record
	if err := json.Unmarshal(response.Body.Bytes(), &record); err != nil || response.Code != http.StatusOK || record.Status == nil {
		t.Fatalf("status with failed examples = %d %s: %v", response.Code, response.Body, err)
	}
	failure := record.Status.ConventionsError
	if failure == nil || failure.Code != apiv1.ErrorCodeMACHINENOTFOUND || failure.Message == "" {
		t.Fatalf("conventions error = %+v, want MACHINE_NOT_FOUND with a message", failure)
	}
	var wire struct {
		Status map[string]json.RawMessage
	}
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if _, present := wire.Status["conventions"]; present {
		t.Fatalf("failed response includes conventions: %s", response.Body)
	}

	record.Status.ConventionsError = nil
	if !reflect.DeepEqual(record, plain) {
		t.Fatalf("status with failed examples changed other members: %s", response.Body)
	}
}

func TestRecordStatusOwnLocationWithoutMachine(t *testing.T) {
	disk := testtemp.NewDisk(t)
	serve := openRefreshHandler(t)
	location := url.QueryEscape(`{"id":"-","path":` + strconv.Quote(disk.Address.Path+"/runs") + `}`)
	var record apiv1.Record
	refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/record?view=status&location="+location, "", http.StatusOK, &record)
	if record.OwnMachine != nil || record.Status == nil ||
		record.Status.Here.State != apiv1.RecordStatusHereStateOutsideRecordedFilesystem ||
		record.Status.Here.Target != nil || record.Status.Here.Nearest != nil {
		t.Fatalf("own location without a machine = %+v", record.Status)
	}
}

// TestRecordStatusExamples checks where a location is placed in a Filesystem
// with and without a slug, the counts, and which placement examples the status
// view selects for the nearest registered path, an under scope, and tag
// filters on effective tags.
func TestRecordStatusExamples(t *testing.T) {
	root := testtemp.ResolvedDir(t)
	backend := openTestBackend(t)
	serve := responsecheck.Handler(t, service.NewAPIHandler(backend))

	status := func(t *testing.T, query string) *apiv1.RecordStatus {
		t.Helper()
		var record apiv1.Record
		refreshRequestJSON(t, serve, http.MethodGet, "/api/v1/record?view=status&"+query, "", http.StatusOK, &record)
		if record.Status == nil {
			t.Fatalf("status %q returned nil status", query)
		}
		return record.Status
	}

	addBody, err := json.Marshal(map[string]any{
		"filesystem": map[string]any{"path": root},
		"refresh":    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	var receipt apiv1.CreateStorageResult
	refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage", string(addBody), http.StatusCreated, &receipt)
	work := receipt.Storage
	filesystem := work.Filesystem
	if filesystem == nil || work.Kind != apiv1.StorageKindFilesystem {
		t.Fatalf("addStorage answered %+v, want a Filesystem", work)
	}
	rootLocation := func() string {
		machinePath := filepath.ToSlash(root)
		if filepath.VolumeName(root) != "" {
			machinePath = "/" + machinePath
		}
		return "location=" + url.QueryEscape(`{"id":"-","path":`+strconv.Quote(machinePath)+`}`)
	}()

	t.Run("a Filesystem without a slug", func(t *testing.T) {
		machine, err := backend.Store.GetRecordMachine(t.Context())
		if err != nil || machine == nil {
			t.Fatalf("record machine = %v, error %v", machine, err)
		}
		here := status(t, rootLocation).Here
		if here.Address == nil || *here.Address != machine.Name+":"+root || here.Target == nil || here.Target.StorageID != work.ID {
			t.Errorf("here = %+v, want the address %s:%s in %s", here, machine.Name, root, work.ID)
		}
	})

	patch := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/api/v1/storage/"+work.ID, strings.NewReader(`{"slug":"work"}`))
	patch.Header.Set("Content-Type", "application/merge-patch+json")
	patchResp := httptest.NewRecorder()
	serve.ServeHTTP(patchResp, patch)
	if patchResp.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/storage/%s = %d: %s", work.ID, patchResp.Code, patchResp.Body)
	}
	t.Run("an unmarked Filesystem", func(t *testing.T) {
		path := placedIn(t, *filesystem, root)
		here := status(t, rootLocation).Here
		if here.State != apiv1.RecordStatusHereStateExact || here.Target == nil || here.Target.StorageID != work.ID || here.Target.Path != path {
			t.Errorf("here = %+v with target %+v, want the registered path %s:%s", here, here.Target, work.ID, path)
		}
	})

	now := time.Now()
	if _, _, err := recordStore(t, backend).AddBucket(t.Context(), storage.BucketAddition{
		Record: storage.BucketRecord{
			ID: extid.Payload{1}, Slug: "archive", Provider: storage.BucketProviderGCS,
			Namespace: "gcs", Name: "status-archive", CreatedAt: now, UpdatedAt: now,
		},
		Repeat: func(storage.Resource) error { return nil },
		Admit:  func() error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	for _, seed := range []string{
		`{"path":"project","tags":{"project":"a"},"refresh":false}`,
		`{"path":"project/reports","tags":{"kind":"report"},"description":"Reports","refresh":false}`,
		`{"path":"other","tags":{"project":"b","kind":"report"},"description":"Other reports","refresh":false}`,
		`{"path":"excluded","tags":{"project":"c","kind":"report"},"description":"Excluded","refresh":false}`,
	} {
		var reg map[string]any
		refreshRequestJSON(t, serve, http.MethodPost, "/api/v1/storage/work/paths", seed, http.StatusCreated, &reg)
	}
	childLocation := "location=" + url.QueryEscape(`{"storage_id":`+strconv.Quote(work.ID)+`,"path":"project/child"}`)
	underProject := "under=" + url.QueryEscape(`{"storage_id":`+strconv.Quote(work.ID)+`,"path":"project"}`)

	examples := func(got *apiv1.RecordStatus) []string {
		var paths []string
		if got.Conventions != nil {
			for _, item := range got.Conventions.Items {
				paths = append(paths, item.Target.Path)
			}
		}
		slices.Sort(paths)
		return paths
	}

	t.Run("counts", func(t *testing.T) {
		got := status(t, childLocation)
		if got.Counts.FilesystemCount != 1 || got.Counts.BucketCount != 1 || got.Counts.RegisteredPathCount != 6 || got.Conventions != nil {
			t.Errorf("plain status: %+v", got)
		}
	})
	t.Run("the nearest registered path", func(t *testing.T) {
		got := status(t, childLocation+"&include=conventions")
		if got.Here.State != apiv1.RecordStatusHereStateRegisteredAncestor ||
			got.Here.Nearest == nil || got.Here.Nearest.Target.Path != "project" ||
			got.Here.Nearest.EffectiveTags["project"].Value != "a" ||
			got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeNearest ||
			!slices.Equal(examples(got), []string{"project/reports"}) || got.Conventions.More {
			t.Errorf("examples of the nearest registered path: %+v, %+v", got.Here, got.Conventions)
		}
	})
	t.Run("tag filters on effective tags", func(t *testing.T) {
		got := status(t, childLocation+"&tag=project%3Da&tag=project%3Db&tag=kind%3Dreport")
		if got.Conventions == nil || !slices.Equal(examples(got), []string{"other", "project/reports"}) ||
			!reflect.DeepEqual(got.Conventions.Tags, apiv1.TagFilter{"project": {"a", "b"}, "kind": {"report"}}) {
			t.Errorf("tag-filtered examples %v, filters %+v", examples(got), got.Conventions)
		}
	})
	t.Run("a tag filter as a write stores its value", func(t *testing.T) {
		got := status(t, childLocation+"&tag=project%3D%20b%0D%0A")
		if got.Conventions == nil || !slices.Equal(examples(got), []string{"other"}) ||
			!reflect.DeepEqual(got.Conventions.Tags, apiv1.TagFilter{"project": {" b\r\n"}}) {
			t.Errorf("tag-filtered examples %v, filters %+v", examples(got), got.Conventions)
		}
	})
	for _, tc := range []struct {
		name  string
		query string
		want  []string
	}{
		{"under", childLocation + "&" + underProject, []string{"project/reports"}},
		{"under and tag", childLocation + "&" + underProject + "&tag=kind%3Dreport", []string{"project/reports"}},
		{"under and a tag nothing there has", childLocation + "&" + underProject + "&tag=project%3Db", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := status(t, tc.query)
			if got.Conventions == nil || got.Conventions.Scope != apiv1.RecordStatusConventionsScopeUnder ||
				got.Conventions.Items == nil || !slices.Equal(examples(got), tc.want) || got.Counts.RegisteredPathCount != 6 {
				t.Errorf("examples = %v in %+v, want %v under work:project", examples(got), got.Conventions, tc.want)
			}
		})
	}
}

// placedIn is the path inside filesystem of the folder, as
// api/v1/spec/api/schemas/FilesystemSettings.md places a machine's path: after
// the Filesystem's path, or on a Mac's boot disk after the deepest firmlink
// whose machine path holds it.
func placedIn(t *testing.T, filesystem apiv1.FilesystemSettings, folder string) string {
	t.Helper()
	depth := func(path string) int {
		return len(strings.FieldsFunc(filepath.ToSlash(path), func(r rune) bool { return r == '/' }))
	}

	placed, deepest := "", -1
	if relative, err := filepath.Rel(filesystem.Path, folder); err == nil && relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		placed, deepest = filepath.ToSlash(relative), depth(filesystem.Path)
		if placed == "." {
			placed = ""
		}
	}
	if group := filesystem.BootVolumeGroup; group != nil {
		slashed := filepath.ToSlash(folder)
		for _, firmlink := range group.Firmlinks {
			rest, under := strings.CutPrefix(slashed, firmlink.MachinePath)
			if !under || (rest != "" && !strings.HasPrefix(rest, "/")) || depth(firmlink.MachinePath) <= deepest {
				continue
			}
			placed, deepest = strings.TrimPrefix(firmlink.FilesystemPath+rest, "/"), depth(firmlink.MachinePath)
		}
	}
	if deepest < 0 {
		t.Fatalf("no part of Filesystem %+v holds %s", filesystem, folder)
	}
	return placed
}
