// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

const mergePatch = "application/merge-patch+json"

func patchPath(t *testing.T, client *apiv1.ClientWithResponses, storageParam, path, body string) (*apiv1.UpdatePathResponse, error) {
	t.Helper()
	return client.UpdatePathWithBodyWithResponse(t.Context(), storageParam, &apiv1.UpdatePathParams{Path: path}, mergePatch, strings.NewReader(body))
}

// patched answers a patch the handler accepted.
func patched(t *testing.T, client *apiv1.ClientWithResponses, storageParam, path, body string) apiv1.PathWriteResult {
	t.Helper()
	response, err := patchPath(t, client, storageParam, path, body)
	return wantPatched(t, response, err)
}

func wantPatched(t *testing.T, response *apiv1.UpdatePathResponse, err error) apiv1.PathWriteResult {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode() != http.StatusOK || response.JSON200 == nil {
		t.Fatalf("patch = %d %s", response.StatusCode(), response.Body)
	}
	return *response.JSON200
}

// TestUpdatePathMergesPerKey edits a registered path: a null removes one
// key and keeps its siblings, a value sets, an absent member is unchanged,
// and the stored state is what the answer says.
func TestUpdatePathMergesPerKey(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	first := patched(t, client, "work", "atlas", `{"description":"Atlas","tags":{"project":"atlas","stage":"draft","retention":"keep"},"attributes":{"seed":7,"git.commit":"a1b2c3d"}}`)
	if !first.Created || !first.Changed || first.Registration == nil {
		t.Fatalf("first patch = %+v", first)
	}
	time.Sleep(time.Millisecond)

	edited := patched(t, client, "work", "atlas", `{"tags":{"stage":null,"retention":"  scratch  "},"attributes":{"seed":null}}`)
	path := edited.Registration
	if edited.Created || !edited.Changed || edited.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped {
		t.Fatalf("edit = %+v", edited)
	}
	if fmt.Sprint(path.Tags) != "map[project:atlas retention:scratch]" || fmt.Sprint(path.Attributes) != "map[git.commit:a1b2c3d]" || path.Description == nil || *path.Description != "Atlas" {
		t.Fatalf("after the edit = %+v", path)
	}
	if !path.UpdatedAt.After(first.Registration.UpdatedAt.Time) || path.RegisteredAt != first.Registration.RegisteredAt {
		t.Fatalf("times after the edit = %+v, before %+v", path, first.Registration)
	}
	if stored := getPath(t, client, "atlas"); !sameJSON(t, stored, *path) {
		t.Fatalf("stored = %+v, answered %+v", stored, *path)
	}

	same := patched(t, client, "work", "atlas", `{"tags":{"project":"atlas","stage":null},"attributes":{}}`)
	if same.Changed || same.Registration.UpdatedAt != path.UpdatedAt {
		t.Fatalf("a patch that changes nothing = %+v", same)
	}

	cleared := patched(t, client, "work", "atlas", `{"description":null,"tags":null,"attributes":null}`)
	if !cleared.Changed || cleared.Registration.Description != nil || len(cleared.Registration.Tags) != 0 || len(cleared.Registration.Attributes) != 0 {
		t.Fatalf("removing every member = %+v", cleared)
	}
}

// TestUpdatePathRegistration registers a path a patch sets something on,
// with its first observation, and writes nothing on a path a patch only
// removes from.
func TestUpdatePathRegistration(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)

	removing := patched(t, client, "work", "atlas", `{"description":null,"tags":{"stage":null}}`)
	if removing.Registration != nil || removing.Created || removing.Changed || removing.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || removing.Refresh.Source != nil {
		t.Fatalf("a removal on a path not registered = %+v", removing)
	}
	_, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: "atlas"})
	wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)

	setting := patched(t, client, "work", "atlas", `{"tags":{"project":"atlas"}}`)
	if !setting.Created || !setting.Changed || setting.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || setting.Registration.Observation == nil {
		t.Fatalf("a patch that registers = %+v", setting)
	}

	off := false
	unmeasured, err := client.UpdatePathWithBodyWithResponse(t.Context(), "work", &apiv1.UpdatePathParams{Path: "atlas/runs", Refresh: &off}, mergePatch, strings.NewReader(`{"description":"Runs"}`))
	result := wantPatched(t, unmeasured, err)
	if !result.Created || result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || result.Registration.Observation != nil {
		t.Fatalf("a patch that registers with refresh=false = %+v", result)
	}
}

// TestPatchIsCheckedWhole refuses a patch with one bad member and writes
// none of the others.
func TestPatchIsCheckedWhole(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	patched(t, client, "work", "atlas", `{"tags":{"project":"atlas"},"attributes":{"seed":7}}`)
	before := getPath(t, client, "atlas")
	// Each value is within its own limit; together they are over 64 KiB.
	var many []string
	for index := range 40 {
		many = append(many, fmt.Sprintf(`"note.%d":"%s"`, index, strings.Repeat("x", 2<<10)))
	}
	huge := strings.Join(many, ",")

	for _, test := range []struct {
		name    string
		body    string
		code    apierr.Code
		details map[string]any
	}{
		{"attribute that is an array", `{"tags":{"stage":"draft"},"attributes":{"seed":[7]}}`, apierr.CodeInvalidRequest, map[string]any{"field": "attributes.seed"}},
		{"description of white space", `{"tags":{"stage":"draft"},"description":"   "}`, apierr.CodeInvalidRequest, map[string]any{"field": "description"}},
		{"empty description", `{"tags":{"stage":"draft"},"description":""}`, apierr.CodeInvalidRequest, map[string]any{"field": "description"}},
		{"tag value with NUL", `{"tags":{"stage":"dr\u0000aft"},"description":"x"}`, apierr.CodeInvalidRequest, map[string]any{"field": "tags.stage"}},
		{"tag value of white space", `{"tags":{"stage":" "},"description":"x"}`, apierr.CodeInvalidRequest, map[string]any{"field": "tags.stage"}},
		{"attributes over the size limit", `{"tags":{"stage":"draft"},"attributes":{` + huge + `}}`, apierr.CodeInvalidRequest, map[string]any{"field": "attributes"}},
		{"uppercase key", `{"tags":{"stage":"draft","Stage":"x"}}`, apierr.CodeInvalidKey, map[string]any{"key": "Stage", "reason": "grammar"}},
		{"setting a reserved key", `{"tags":{"stage":"draft","varve.contents":"x"}}`, apierr.CodeInvalidKey, map[string]any{"key": "varve.contents", "reason": "reserved"}},
		{"removing a reserved key", `{"tags":{"stage":"draft"},"attributes":{"varve.inventory_id":null}}`, apierr.CodeInvalidKey, map[string]any{"key": "varve.inventory_id", "reason": "reserved"}},
		{"unknown member", `{"tags":{"stage":"draft"},"labels":{}}`, apierr.CodeInvalidRequest, map[string]any{"field": "labels"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := patchPath(t, client, "work", "atlas", test.body)
			failure := wantFailure(t, err, test.code, http.StatusBadRequest)
			if !sameJSON(t, failure.Details(), test.details) {
				t.Fatalf("details = %v, want %v", failure.Details(), test.details)
			}
			if after := getPath(t, client, "atlas"); !sameJSON(t, after, before) {
				t.Fatalf("a refused patch wrote: %+v, before %+v", after, before)
			}
		})
	}
}

// TestRemovingAWholeMemberKeepsVarveKeys removes every tag and attribute a
// request may remove: the keys Varve wrote stay, and do not refuse the
// patch.
func TestRemovingAWholeMemberKeepsVarveKeys(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	patched(t, client, "work", "atlas", `{"tags":{"project":"atlas"},"attributes":{"seed":7}}`)
	now := time.Now()
	if _, err := record.backend.Store.PatchTags(t.Context(), record.id.Owner(), "atlas", map[string]string{"varve.contents": "inventories"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := record.backend.Store.SetPathAttributes(t.Context(), record.id, "atlas", map[string]storage.AttributeValue{"varve.inventory_id": "inv_x"}, now); err != nil {
		t.Fatal(err)
	}

	cleared := patched(t, client, "work", "atlas", `{"tags":null,"attributes":null}`)
	path := cleared.Registration
	if !cleared.Changed || fmt.Sprint(path.Tags) != "map[varve.contents:inventories]" || fmt.Sprint(path.Attributes) != "map[varve.inventory_id:inv_x]" {
		t.Fatalf("after removing every member = %+v", path)
	}
}

// TestEffectiveTagsFollowTheAboveRule reads effective_tags where the
// nearest path above sets a key, where the path's own value wins, and
// where a path of a longer name is not above: atlas-old in a Filesystem,
// run and runs in a Bucket.
func TestEffectiveTagsFollowTheAboveRule(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Region: &region})
	client := localClient(t, record.backend)
	for _, write := range []struct{ storage, path, body string }{
		{"work", "", `{"tags":{"site":"lab-2","retention":"keep"}}`},
		{"work", "atlas", `{"tags":{"project":"atlas","retention":"keep-long"}}`},
		{"work", "atlas-old", `{"tags":{"project":"old"}}`},
		{"work", "atlas/runs/42", `{"tags":{"retention":"scratch"}}`},
		{"archive", "", `{"tags":{"site":"s3"}}`},
		{"archive", "run", `{"tags":{"a":"run"}}`},
		{"archive", "runs", `{"tags":{"a":"runs"}}`},
		{"archive", "runs/", `{"tags":{"b":"runs/"}}`},
		{"archive", "runs/42", `{"description":"run 42"}`},
	} {
		patched(t, client, write.storage, write.path, write.body)
	}

	own, inherited := func(value string) string { return value + " own" }, func(value, from string) string { return value + " from " + fmt.Sprintf("%q", from) }
	for _, test := range []struct {
		storage, path string
		want          map[string]string
	}{
		{"work", "atlas/runs/42", map[string]string{"project": inherited("atlas", "atlas"), "retention": own("scratch"), "site": inherited("lab-2", "")}},
		{"work", "atlas", map[string]string{"project": own("atlas"), "retention": own("keep-long"), "site": inherited("lab-2", "")}},
		{"archive", "runs/42", map[string]string{"b": inherited("runs/", "runs/"), "site": inherited("s3", "")}},
		{"archive", "runs", map[string]string{"a": own("runs"), "site": inherited("s3", "")}},
	} {
		shown, err := client.GetPathWithResponse(t.Context(), test.storage, &apiv1.GetPathParams{Path: test.path})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for key, tag := range shown.JSON200.EffectiveTags {
			switch {
			case !tag.Inherited && tag.InheritedFrom == nil:
				got[key] = own(tag.Value)
			case tag.Inherited && tag.InheritedFrom != nil:
				got[key] = inherited(tag.Value, *tag.InheritedFrom)
			default:
				t.Fatalf("%s %q: %s has inherited %v from %v", test.storage, test.path, key, tag.Inherited, tag.InheritedFrom)
			}
		}
		if !sameJSON(t, got, test.want) {
			t.Errorf("%s %q: effective tags %v, want %v", test.storage, test.path, got, test.want)
		}
	}
}

// TestUpdatePathRefusals answers the contract's codes for a path that is
// not valid, a storage that does not exist and a missing body.
func TestUpdatePathRefusals(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)

	_, err := patchPath(t, client, "work", "/atlas", `{"description":"x"}`)
	wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
	_, err = patchPath(t, client, "wrok", "atlas", `{"description":"x"}`)
	wantFailure(t, err, apierr.CodeStorageNotFound, http.StatusNotFound)
	_, err = patchPath(t, client, "work", "atlas", ``)
	wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
}

// TestDecodingRefusalNamesItsMember refuses requests the generated decoder
// cannot read and names the member or parameter at fault.
func TestDecodingRefusalNamesItsMember(t *testing.T) {
	handler := NewHandler(newTestRecord(t).backend)
	for _, test := range []struct {
		name, method, target, body, field string
	}{
		{"a tag value that is a number", http.MethodPatch, "/api/v1/storage/work/path?path=atlas", `{"tags":{"project":7}}`, "tags"},
		{"a refresh that is not a boolean", http.MethodPatch, "/api/v1/storage/work/path?path=atlas&refresh=perhaps", `{}`, "refresh"},
		{"no path", http.MethodGet, "/api/v1/storage/work/path", ``, "path"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A request without a body carries none, as the server receives it.
			var body io.Reader
			if test.body != "" {
				body = strings.NewReader(test.body)
			}
			r := httptest.NewRequestWithContext(t.Context(), test.method, test.target, body)
			r.Header.Set("Content-Type", mergePatch)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			var envelope apiv1.Error
			if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || w.Code != http.StatusBadRequest || envelope.Error.Code != apiv1.ErrorCode(apierr.CodeInvalidRequest) || envelope.Error.Details["field"] != test.field {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
		})
	}
}
