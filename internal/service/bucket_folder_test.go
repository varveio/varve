// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// answered is what an operation answered: its status, its error code for
// a refusal, and the path the answer names, with details.folder_path.
type answered struct {
	status     int
	code       apierr.Code
	path       string
	folderPath string
}

// answerOf is the answer of an operation that returned err, or that
// answered, which gives its status and the path its body names.
func answerOf(t *testing.T, err error, answer func() (int, string)) answered {
	t.Helper()
	var failure *apierr.Error
	switch {
	case errors.As(err, &failure):
		details := failure.Details()
		named, _ := details["path"].(string)
		folder, _ := details["folder_path"].(string)
		return answered{status: failure.HTTPStatus(), code: failure.Code(), path: named, folderPath: folder}
	case err != nil:
		t.Fatal(err)
	}

	status, path := answer()
	return answered{status: status, path: path}
}

// TestBucketPathWithoutItsFinalSlash checks what each operation does with a
// Bucket path given without its final slash
// (api/v1/spec/api/wire-rules.md#a-bucket-path-without-its-final-slash).
// The inventory in use has keys under folder/ and under odd key #1/ but no
// object at either key; an object both and keys under both/; an object
// obj; the folder marker marker/ alone; nothing at nope or under it.
// reg-only/ is registered, and the
// inventory has nothing at it or under it. A read answers for the folder
// where only the folder exists, for the key where the object is there or
// nothing is, and for the key with exact; each answer names its path. A
// write takes its path exactly, and a refusal of it names the folder.
func TestBucketPathWithoutItsFinalSlash(t *testing.T) {
	ctx := t.Context()
	record := newListerRecord(t)
	client := pricedUsageClient(t, record, []pricedUsageObject{
		{"both", 1, "STANDARD"},
		{"both/x", 2, "STANDARD"},
		{"folder/x", 3, "STANDARD"},
		{"marker/", 0, "STANDARD"},
		{"obj", 4, "STANDARD"},
		{"odd key #1/x", 5, "STANDARD"},
		{"pages/x1", 6, "STANDARD"},
		{"pages/x2", 7, "STANDARD"},
	})
	register := func(path string) {
		t.Helper()
		registered, err := client.RegisterPathWithResponse(ctx, "priced", apiv1.CreatePathRequest{Path: path, Refresh: new(false)})
		if err != nil || registered.JSON201 == nil || registered.JSON201.Registration.Path != path {
			t.Fatalf("register %s = %v %s, want %s registered as given", path, err, registered.Body, path)
		}
	}
	register("reg-only/")

	exact := new(true)
	ok := func(path string) answered { return answered{status: http.StatusOK, path: path} }
	refused := func(code apierr.Code, status int, path string) answered {
		return answered{status: status, code: code, path: path}
	}
	notInInventory := func(path string) answered { return refused(apierr.CodeInvalidPath, http.StatusBadRequest, path) }
	notRegistered := func(path string) answered {
		return refused(apierr.CodePathNotRegistered, http.StatusNotFound, path)
	}
	type read struct {
		name  string
		path  string
		exact *bool
		want  answered
	}
	check := func(t *testing.T, operation string, c read, got answered) {
		t.Helper()
		if got != c.want {
			t.Errorf("%s: %s of %q = %+v, want %+v", c.name, operation, c.path, got, c.want)
		}
	}

	t.Run("listEntries", func(t *testing.T) {
		for _, c := range []read{
			{"only the folder", "folder", nil, ok("folder/")},
			{"only the folder, odd characters", "odd key #1", nil, ok("odd key #1/")},
			{"only the folder, registered", "reg-only", nil, notInInventory("reg-only/")},
			{"the object and the folder", "both", nil, notInInventory("both")},
			{"only the object", "obj", nil, notInInventory("obj")},
			{"neither", "nope", nil, notInInventory("nope")},
			{"only the folder, exact", "folder", exact, notInInventory("folder")},
		} {
			response, err := client.ListEntriesWithResponse(ctx, "priced", &apiv1.ListEntriesParams{Path: &c.path, Exact: c.exact})
			check(t, "listEntries", c, answerOf(t, err, func() (int, string) { return response.StatusCode(), response.JSON200.Path }))
		}
	})

	t.Run("getUsage", func(t *testing.T) {
		for _, c := range []read{
			{"only the folder", "folder", nil, ok("folder/")},
			{"only the folder, odd characters", "odd key #1", nil, ok("odd key #1/")},
			{"only the folder, registered", "reg-only", nil, ok("reg-only/")},
			{"only a folder marker", "marker", nil, ok("marker/")},
			{"the object and the folder", "both", nil, ok("both")},
			{"only the object", "obj", nil, ok("obj")},
			{"neither", "nope", nil, ok("nope")},
			{"only the folder, exact", "folder", exact, ok("folder")},
		} {
			response, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Path: &c.path, Exact: c.exact})
			check(t, "getUsage", c, answerOf(t, err, func() (int, string) { return response.StatusCode(), response.JSON200.Path }))
		}
		response, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Path: new("folder")})
		if err != nil || response.JSON200.Kind == nil || *response.JSON200.Kind != apiv1.EntryKindPrefix || response.JSON200.Subtree.FileCount == nil || *response.JSON200.Subtree.FileCount != 1 {
			t.Errorf("getUsage of folder = %v %s, want the key prefix folder/ with its one object", err, response.Body)
		}
		response, err = client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Path: new("both")})
		if err != nil || response.JSON200.Kind == nil || *response.JSON200.Kind != apiv1.EntryKindObject {
			t.Errorf("getUsage of both = %v %s, want the object both", err, response.Body)
		}
	})

	t.Run("getPathPatterns", func(t *testing.T) {
		for _, c := range []read{
			{"only the folder", "folder", nil, ok("folder/")},
			{"only the folder, odd characters", "odd key #1", nil, ok("odd key #1/")},
			{"only the object", "obj", nil, refused(apierr.CodeInvalidPath, http.StatusBadRequest, "obj")},
			{"only the folder, exact", "folder", exact, refused(apierr.CodeInvalidPath, http.StatusBadRequest, "folder")},
		} {
			response, err := client.GetPathPatternsWithResponse(ctx, "priced", &apiv1.GetPathPatternsParams{Path: &c.path, Exact: c.exact})
			check(t, "getPathPatterns", c, answerOf(t, err, func() (int, string) { return response.StatusCode(), response.JSON200.Path }))
		}

		// pages, decided as the folder pages/ first, is then refused for
		// its two objects, past a limit of one, without being read.
		backend, closeRecord, err := OpenReadBackendWithLimits(ctx, record.home, "test", scanLimits(1))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = closeRecord() })
		limited, err := apiclient.Local(NewAPIHandler(backend))
		if err != nil {
			t.Fatal(err)
		}
		path := "pages"
		_, err = limited.GetPathPatternsWithResponse(ctx, "priced", &apiv1.GetPathPatternsParams{Path: &path})
		var refusal *apierr.Error
		if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit || fmt.Sprint(refusal.Details()["file_count"], refusal.Details()["entries_read"]) != "2 0" {
			t.Errorf("getPathPatterns of pages past the limit = %v %v", err, refusal)
		}
	})

	t.Run("getPath", func(t *testing.T) {
		for _, c := range []read{
			{"only the folder", "folder", nil, notRegistered("folder/")},
			{"only the folder, registered", "reg-only", nil, ok("reg-only/")},
			{"the object and the folder", "both", nil, notRegistered("both")},
			{"neither", "nope", nil, notRegistered("nope")},
			{"only the folder, registered, exact", "reg-only", exact, notRegistered("reg-only")},
		} {
			response, err := client.GetPathWithResponse(ctx, "priced", &apiv1.GetPathParams{Path: c.path, Exact: c.exact})
			check(t, "getPath", c, answerOf(t, err, func() (int, string) { return response.StatusCode(), response.JSON200.Path }))
		}
	})

	t.Run("a cursor of the folder, given once the key is meant", func(t *testing.T) {
		page, err := client.ListEntriesWithResponse(ctx, "priced", &apiv1.ListEntriesParams{Path: new("pages"), Limit: new(1)})
		if err != nil || page.JSON200 == nil || page.JSON200.Path != "pages/" || page.JSON200.NextCursor == nil {
			t.Fatalf("first page of pages = %v %s, want a page of pages/ with a cursor", err, page.Body)
		}
		register("pages")
		_, err = client.ListEntriesWithResponse(ctx, "priced", &apiv1.ListEntriesParams{Path: new("pages"), Limit: new(1), Cursor: page.JSON200.NextCursor})
		if got := answerOf(t, err, func() (int, string) { return 0, "" }); got.code != apierr.CodeInvalidCursor {
			t.Errorf("the cursor of pages/ given with pages, now a registered key = %+v, want INVALID_CURSOR", got)
		}
	})

	t.Run("writes take the path as given", func(t *testing.T) {
		created, err := client.RegisterPathWithResponse(ctx, "priced", apiv1.CreatePathRequest{Path: "folder", Refresh: new(false)})
		if err != nil || created.JSON201 == nil || created.JSON201.Registration.Path != "folder" {
			t.Errorf("registerPath of folder = %v %s, want the key folder registered", err, created.Body)
		}

		patch := apiv1.PathPatch{Tags: wire.Of(map[string]*string{"owner": new("dana")})}
		updated, err := client.UpdatePathWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, "priced", &apiv1.UpdatePathParams{Path: "reg-only"}, patch)
		if err != nil || updated.JSON200 == nil || updated.JSON200.Registration == nil || updated.JSON200.Registration.Path != "reg-only" || !updated.JSON200.Created {
			t.Errorf("updatePath of reg-only = %v %s, want the key reg-only registered", err, updated.Body)
		}
		removed, err := client.UnregisterPathWithResponse(ctx, "priced", &apiv1.UnregisterPathParams{Path: "reg-only", Force: new(true)})
		if err != nil || removed.JSON200 == nil || removed.JSON200.Path != "reg-only" {
			t.Fatalf("unregisterPath of reg-only = %v %s, want reg-only removed", err, removed.Body)
		}

		// The same request again names the folder, and leaves it.
		_, err = client.UnregisterPathWithResponse(ctx, "priced", &apiv1.UnregisterPathParams{Path: "reg-only", Force: new(true)})
		want := answered{http.StatusNotFound, apierr.CodePathNotRegistered, "reg-only", "reg-only/"}
		if got := answerOf(t, err, func() (int, string) { return 0, "" }); got != want {
			t.Errorf("unregisterPath of reg-only again = %+v, want %+v", got, want)
		}
		if kept, err := client.GetPathWithResponse(ctx, "priced", &apiv1.GetPathParams{Path: "reg-only/"}); err != nil || kept.JSON200 == nil {
			t.Errorf("getPath of reg-only/ after two removals of reg-only = %v %s, want it registered", err, kept.Body)
		}

		_, err = client.RefreshPathWithResponse(ctx, "priced", &apiv1.RefreshPathParams{Path: "odd key #1"}, apiv1.RefreshRequest{Source: new(apiv1.SourceInventory)})
		want = answered{http.StatusNotFound, apierr.CodePathNotRegistered, "odd key #1", "odd key #1/"}
		if got := answerOf(t, err, func() (int, string) { return 0, "" }); got != want {
			t.Errorf("refreshPath of odd key #1 = %+v, want %+v", got, want)
		}
	})
}
