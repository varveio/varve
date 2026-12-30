// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

func TestRegisterAndShow(t *testing.T) {
	for name, client := range clients(t, NewHandler(newTestRecord(t).backend)) {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			// Each transport registers under its own folder of the one record.
			atlas := "atlas"
			if name == "http" {
				atlas = "atlas/runs"
			}
			tag := "atlas"

			first, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{
				Path:        atlas,
				Description: wire.Of("Atlas experiments"),
				Tags:        wire.Of(map[string]*string{"project": &tag}),
				Attributes:  wire.Of(map[string]any{"git.commit": "a1b2c3d", "seed": 7}),
			})
			if err != nil {
				t.Fatal(err)
			}
			created := first.JSON201
			if first.StatusCode() != http.StatusCreated || created == nil || !created.Created || !created.Changed || created.Registration == nil {
				t.Fatalf("first registration = %d %s", first.StatusCode(), first.Body)
			}
			if created.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || created.Refresh.Source == nil || *created.Refresh.Source != apiv1.SourceLive {
				t.Fatalf("first refresh = %+v", created.Refresh)
			}
			if observation := created.Registration.Observation; observation == nil || observation.Kind != apiv1.ObservedKindDirectory || observation.Subtree == nil || observation.Subtree.FileCount == 0 {
				t.Fatalf("first observation = %s", first.Body)
			}

			repeat, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: atlas})
			if err != nil {
				t.Fatal(err)
			}
			again := repeat.JSON200
			if repeat.StatusCode() != http.StatusOK || again == nil || again.Created || again.Changed || again.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || again.Refresh.Source != nil || again.Refresh.Error != nil {
				t.Fatalf("repeat = %d %s", repeat.StatusCode(), repeat.Body)
			}
			if !sameJSON(t, again.Registration, created.Registration) {
				t.Fatalf("repeat registration\n%s\nwant\n%s", repeat.Body, first.Body)
			}

			shown, err := client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: atlas})
			if err != nil {
				t.Fatal(err)
			}
			path := shown.JSON200
			if path == nil || path.StorageID != created.Registration.StorageID || path.Path != atlas || path.Description == nil || *path.Description != "Atlas experiments" {
				t.Fatalf("show = %s", shown.Body)
			}
			if fmt.Sprint(path.Tags) != "map[project:atlas]" || fmt.Sprint(path.Attributes) != "map[git.commit:a1b2c3d seed:7]" {
				t.Fatalf("show tags and attributes = %s", shown.Body)
			}
			own := path.EffectiveTags["project"]
			if len(path.EffectiveTags) != 1 || own.Value != "atlas" || own.Inherited || own.InheritedFrom != nil {
				t.Fatalf("show effective tags = %s", shown.Body)
			}

			// A path below, registered unmeasured, inherits the tag.
			below := atlas + "/drafts"
			off := false
			drafts, err := client.RegisterPathWithResponse(ctx, created.Registration.StorageID, apiv1.CreatePathRequest{Path: below, Refresh: &off})
			if err != nil {
				t.Fatal(err)
			}
			if drafts.JSON201 == nil || drafts.JSON201.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || drafts.JSON201.Registration.Observation != nil {
				t.Fatalf("unmeasured registration = %s", drafts.Body)
			}
			inherited := drafts.JSON201.Registration.EffectiveTags["project"]
			if len(drafts.JSON201.Registration.Tags) != 0 || !inherited.Inherited || inherited.InheritedFrom == nil || *inherited.InheritedFrom != atlas {
				t.Fatalf("inherited tags = %s", drafts.Body)
			}

			_, err = client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: atlas + "/missing"})
			failure := wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
			details := failure.Details()
			if details["storage_id"] != created.Registration.StorageID || details["path"] != atlas+"/missing" || details["nearest_registered_path"] != atlas {
				t.Fatalf("not registered details = %v", details)
			}

			_, err = client.RegisterPathWithBodyWithResponse(ctx, "work", "application/json", strings.NewReader(`{}`))
			wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)

			_, err = client.GetPathWithResponse(ctx, "wrok", &apiv1.GetPathParams{Path: atlas})
			failure = wantFailure(t, err, apierr.CodeStorageNotFound, http.StatusNotFound)
			if failure.Details()["storage"] != "wrok" {
				t.Fatalf("storage not found details = %v", failure.Details())
			}

			_, err = client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: "/" + atlas})
			wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)

			// A repeat removes by null as a patch does.
			removed, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: atlas, Description: wire.Null[string]()})
			if err != nil {
				t.Fatal(err)
			}
			if removed.JSON200 == nil || removed.JSON200.Created || !removed.JSON200.Changed || removed.JSON200.Registration.Description != nil {
				t.Fatalf("repeat removing the description = %s", removed.Body)
			}
		})
	}
}

func TestRepeatRegisterRefreshesWhenRequested(t *testing.T) {
	for _, form := range []string{"single", "batch"} {
		t.Run(form, func(t *testing.T) {
			record := newTestRecord(t)
			reads := 0
			record.readBy(stubReader{liveFilesystem: liveFilesystem{source: localfs.NewSource("test")}, live: &reads})
			client := localClient(t, record.backend)
			ctx := t.Context()

			first, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "atlas"})
			if err != nil {
				t.Fatal(err)
			}
			if first.JSON201 == nil || first.JSON201.Registration == nil || first.JSON201.Registration.Observation == nil {
				t.Fatalf("first registration = %s", first.Body)
			}
			before := first.JSON201.Registration.Observation
			initialReads := reads
			if err := os.WriteFile(filepath.Join(record.root, "atlas", "new.txt"), []byte("new\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			repeat := func(refreshMember string) *apiv1.PathWriteResult {
				t.Helper()
				body := `{"path":"atlas"` + refreshMember + `}`
				var result *apiv1.PathWriteResult
				if form == "single" {
					response, err := client.RegisterPathWithBodyWithResponse(ctx, "work", "application/json", strings.NewReader(body))
					if err != nil {
						t.Fatal(err)
					}
					result = response.JSON200
				} else {
					batch := applied(t, client, "work", `{"items":[`+body+`]}`)
					if len(batch.Items) != 1 {
						t.Fatalf("repeat batch = %+v", batch)
					}
					result = batch.Items[0].Result
				}
				if result == nil || result.Created || result.Registration == nil {
					t.Fatalf("repeat %s = %+v, want an existing registration", body, result)
				}
				return result
			}

			for _, refreshMember := range []string{"", `,"refresh":false`} {
				result := repeat(refreshMember)
				if reads != initialReads || result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped ||
					!sameJSON(t, result.Registration.Observation, before) ||
					!sameJSON(t, getPath(t, client, "atlas").Observation, before) {
					t.Fatalf("repeat with member %q took %d readings, outcome %s or changed the observation", refreshMember, reads-initialReads, result.Refresh.Outcome)
				}
			}

			result := repeat(`,"refresh":true`)
			if result.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded {
				t.Fatalf("repeat refresh:true outcome = %s, want succeeded", result.Refresh.Outcome)
			}
			after := result.Registration.Observation
			if reads != initialReads+1 || after == nil || after.Subtree == nil || before.Subtree == nil ||
				!after.ObservedAt.After(before.ObservedAt.Time) || after.Subtree.FileCount != before.Subtree.FileCount+1 ||
				!sameJSON(t, getPath(t, client, "atlas").Observation, after) {
				t.Fatalf("repeat refresh:true took %d readings, observation before %+v, after %+v", reads-initialReads, before, after)
			}
		})
	}
}

// TestCreatePathRequestBoundary sends createPath bodies the contract admits
// or refuses member by member. A refused request registers nothing.
func TestCreatePathRequestBoundary(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)
	ctx := t.Context()
	if _, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "kept", Attributes: wire.Of(map[string]any{"seed": 7})}); err != nil {
		t.Fatal(err)
	}
	longest := strings.Repeat("a", 128)
	tooLong := longest + "a"

	for _, test := range []struct {
		name    string
		body    string
		status  int
		code    apierr.Code
		details map[string]any
	}{
		{"empty patches on a new path", `{"path":"fresh","tags":{},"attributes":{}}`, http.StatusCreated, "", nil},
		{"empty attributes on a registered path", `{"path":"kept","attributes":{}}`, http.StatusOK, "", nil},
		{"tag key with a slash", `{"path":"k1","tags":{"bad/key":"x"}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": "bad/key", "reason": "grammar"}},
		{"attribute key with a space", `{"path":"k2","attributes":{"bad key":1}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": "bad key", "reason": "grammar"}},
		{"tag key with surrounding spaces", `{"path":"k3","tags":{" project ":"x"}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": " project ", "reason": "grammar"}},
		{"uppercase tag key", `{"path":"k4","tags":{"Project":"x"}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": "Project", "reason": "grammar"}},
		{"tag key of the longest length", `{"path":"l1","tags":{"` + longest + `":"x"}}`, http.StatusCreated, "", nil},
		{"tag key one character too long", `{"path":"l2","tags":{"` + tooLong + `":"x"}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": tooLong, "reason": "grammar"}},
		{"attribute key one character too long", `{"path":"l3","attributes":{"` + tooLong + `":1}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": tooLong, "reason": "grammar"}},
		{"key before removal", `{"path":"k5","tags":{"a\nb":null}}`, http.StatusBadRequest, apierr.CodeInvalidKey, map[string]any{"key": "a\nb", "reason": "grammar"}},
		{"empty description", `{"path":"d1","description":""}`, http.StatusBadRequest, apierr.CodeInvalidRequest, map[string]any{"field": "description"}},
		{"empty tag value", `{"path":"d2","tags":{"project":""}}`, http.StatusBadRequest, apierr.CodeInvalidRequest, map[string]any{"field": "tags.project"}},
		{"attribute value that is an array", `{"path":"d3","attributes":{"seed":[7]}}`, http.StatusBadRequest, apierr.CodeInvalidRequest, map[string]any{"field": "attributes.seed"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var body struct{ Path string }
			if err := json.Unmarshal([]byte(test.body), &body); err != nil {
				t.Fatal(err)
			}
			response, err := client.RegisterPathWithBodyWithResponse(ctx, "work", "application/json", strings.NewReader(test.body))
			if test.code != "" {
				failure := wantFailure(t, err, test.code, test.status)
				if !sameJSON(t, failure.Details(), test.details) {
					t.Fatalf("details = %v, want %v", failure.Details(), test.details)
				}
				_, err = client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: body.Path})
				wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
				return
			}

			if err != nil {
				t.Fatalf("got %v, want %d", err, test.status)
			}
			if response.StatusCode() != test.status {
				t.Fatalf("got %s, want %d", response.Body, test.status)
			}
			if test.status == http.StatusOK && (response.JSON200.Changed || fmt.Sprint(response.JSON200.Registration.Attributes) != "map[seed:7]") {
				t.Fatalf("an empty patch changed the path: %s", response.Body)
			}
		})
	}
}

// TestRefusalHoldsRequestTextAsSent refuses a key holding a newline: the
// message carries the key as the request sent it, unquoted, so the command
// line escapes it once when it prints.
func TestRefusalHoldsRequestTextAsSent(t *testing.T) {
	client := localClient(t, newTestRecord(t).backend)

	_, err := client.RegisterPathWithBodyWithResponse(t.Context(), "work", "application/json", strings.NewReader(`{"path":"n1","tags":{"a\nb":"x"}}`))
	failure := wantFailure(t, err, apierr.CodeInvalidKey, http.StatusBadRequest)
	if !strings.Contains(failure.Message(), "\"a\nb\"") || strings.Contains(failure.Message(), `\`) {
		t.Fatalf("message = %q, want the key unquoted", failure.Message())
	}
}

// TestFirstObservationOfAnUnreachableFilesystem registers a path on a
// Filesystem that requires its marker while the top of its mount holds
// another Filesystem's: the path is registered and the receipt says why it
// was not measured, in the contract's words.
func TestFirstObservationOfAnUnreachableFilesystem(t *testing.T) {
	record := newTestRecord(t)
	ctx := t.Context()
	if _, _, err := record.backend.Service.WriteStorageMarker(ctx, storage.ParseStorageRef(record.id.String()), false); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	slug := "other"
	if _, err := record.backend.Service.AddFilesystem(ctx, storage.NewFilesystem{Folder: other, Slug: &slug, WriteMarker: true}); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(other, storage.MarkerFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(record.root, storage.MarkerFileName), marker, 0o644); err != nil {
		t.Fatal(err)
	}

	client := localClient(t, record.backend)
	response, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || response.JSON201 == nil {
		t.Fatalf("registration = %v %s", err, response.Body)
	}
	refresh := response.JSON201.Refresh
	want := map[string]any{"storage_id": record.id.String(), "reason": "marker_mismatch"}
	if refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != apiv1.ErrorCode(apierr.CodeStorageUnreachable) || !sameJSON(t, refresh.Error.Details, want) {
		t.Fatalf("refresh = %s", response.Body)
	}
}

// TestDeadlineIsCanceled serves a request whose deadline has passed. The
// generated client refuses to send one, so the handler is called directly.
func TestDeadlineIsCanceled(t *testing.T) {
	handler := responsecheck.Handler(t, NewHandler(newTestRecord(t).backend))
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()

	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/storage/work/path?path=atlas", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	var envelope apiv1.Error
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || w.Code != 499 || envelope.Error.Code != apiv1.ErrorCode(apierr.CodeCanceled) {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// TestRegisteringRefusesASymbolicLink registers a symbolic link on the
// disk by createPath and by updatePath: each answers 400 INVALID_PATH
// naming the path, and the path stays unregistered. Localfs's
// TestLookAtPathRefusesASymbolicLink holds which paths the look refuses,
// and storage's TestAWriteLooksAtAPathItWouldRegister which writes look.
func TestRegisteringRefusesASymbolicLink(t *testing.T) {
	record := newTestRecord(t)
	testtemp.Symlink(t, filepath.Join(record.root, "atlas"), filepath.Join(record.root, "latest"))
	client := localClient(t, record.backend)
	ctx := t.Context()

	_, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "latest"})
	failure := wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
	wantFailureDetails(t, failure, map[string]any{"path": "latest"})

	_, err = patchPath(t, client, "work", "latest", `{"tags":{"project":"atlas"}}`)
	failure = wantFailure(t, err, apierr.CodeInvalidPath, http.StatusBadRequest)
	wantFailureDetails(t, failure, map[string]any{"path": "latest"})

	_, err = client.GetPathWithResponse(ctx, "work", &apiv1.GetPathParams{Path: "latest"})
	wantFailure(t, err, apierr.CodePathNotRegistered, http.StatusNotFound)
}

const mergePatch = "application/merge-patch+json"

// TestUpdatePathMergesPerKey edits a registered path: a null removes one
// key and keeps its siblings, a value sets, an absent member is unchanged,
// and the stored state is what the answer says.
func TestUpdatePathMergesPerKey(t *testing.T) {
	record := newTestRecordWithClock(t, steppingClock())
	client := localClient(t, record.backend)
	first := patched(t, client, "work", "atlas", `{"description":"Atlas","tags":{"project":"atlas","stage":"draft","retention":"keep"},"attributes":{"seed":7,"git.commit":"a1b2c3d"}}`)
	if !first.Created || !first.Changed || first.Registration == nil {
		t.Fatalf("first patch = %+v", first)
	}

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

// TestEffectiveTagsFollowTheAboveRule reads effective_tags where the
// nearest path above sets a key, where the path's own value wins, and
// where a path of a longer name is not above: atlas-old in a Filesystem,
// run and runs in a Bucket.
func TestEffectiveTagsFollowTheAboveRule(t *testing.T) {
	record := newTestRecord(t)
	slug, region := "archive", "us-east-1"
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}})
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
		{"a tag value that is a number", http.MethodPatch, "/api/v1/storage/work/path?path=atlas", `{"tags":{"project":7}}`, "tags.project"},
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

// committedStore is the record's store, which runs committed once after its
// first atomic write that commits, before the write's caller sees the
// result.
type committedStore struct {
	*sqlite.Store
	committed func(ctx context.Context)
}

func (store *committedStore) ApplyRegistrationsAtomically(ctx context.Context, id extid.StorageID, writes []storage.RegistrationWrite, now time.Time) ([]storage.RegistrationWriteResult, error) {
	results, err := store.Store.ApplyRegistrationsAtomically(ctx, id, writes, now)
	if committed := store.committed; err == nil && committed != nil {
		store.committed = nil
		committed(ctx)
	}
	return results, err
}

// TestAPatchThatOnlyRemovesAnswersWhatItsTransactionSaw removes a tag from
// a path that is not registered; another call registers the path with that
// tag after the patch commits and before it answers. The patch wrote
// nothing, and answers a null registration, not the other call's. Storage's
// test of the same name holds that the write returns the state its
// transaction read; this one holds that the server answers from that state
// rather than reading the path again.
func TestAPatchThatOnlyRemovesAnswersWhatItsTransactionSaw(t *testing.T) {
	record := newTestRecord(t)
	other := record.backend.Service
	blue := "blue"
	store := &committedStore{Store: record.store, committed: func(ctx context.Context) {
		if _, err := other.CreatePath(ctx, record.id, "atlas", storage.PathPatch{Tags: map[string]*string{"team": &blue}}); err != nil {
			t.Errorf("register = %v", err)
		}
	}}
	record.backend.Service = teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	client := localClient(t, record.backend)

	removed := patched(t, client, "work", "atlas", `{"tags":{"team":null}}`)
	if removed.Created || removed.Changed || removed.Registration != nil {
		t.Fatalf("patch = %+v, registration %+v, want nothing written and a null registration", removed, removed.Registration)
	}
	if stored := getPath(t, client, "atlas"); stored.Tags["team"] != "blue" {
		t.Fatalf("stored = %+v, want the other call's registration", stored)
	}
}

// TestAWriteClaimsTheRegistrationItCommitted registers a path by
// createPath, by updatePath and by an atomic batch; after each write
// commits and before its first observation claims the path, another call
// removes the path and registers it again, with a description and no
// refresh. The first observation asks for the registration the write
// committed, by its key: it failed with PATH_NOT_REGISTERED, the answer is
// the write's own registration, and the other call's stays unobserved.
func TestAWriteClaimsTheRegistrationItCommitted(t *testing.T) {
	record := newTestRecord(t)
	other := record.backend.Service
	store := &committedStore{Store: record.store}
	record.backend.Service = teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	client := localClient(t, record.backend)
	replaceAfterCommit := func(path string) {
		description := "a replacement"
		store.committed = func(ctx context.Context) {
			if _, err := record.store.UnregisterPath(ctx, storage.NamedStorage{ID: record.id}, path, true, func(storage.MetadataState) error { return nil }); err != nil {
				t.Errorf("unregister %s = %v", path, err)
			}
			if _, err := other.CreatePath(ctx, record.id, path, storage.PathPatch{Description: &description}); err != nil {
				t.Errorf("register %s = %v", path, err)
			}
		}
	}

	replaceAfterCommit("atlas")
	created, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	replaceAfterCommit("atlas/runs")
	updated := patched(t, client, "work", "atlas/runs", `{"tags":{"stage":"raw"}}`)
	replaceAfterCommit("atlas/runs/42")
	batch := applied(t, client, "work", `{"atomic":true,"items":[{"path":"atlas/runs/42"}]}`)

	for _, written := range []apiv1.PathWriteResult{*created.JSON201, updated, *batch.Items[0].Result} {
		path := written.Registration.Path
		if !written.Created || written.Registration.Description != nil || written.Registration.Observation != nil {
			t.Fatalf("%s registration = %+v, want its own, unobserved", path, written.Registration)
		}
		if refresh := written.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || string(refresh.Error.Code) != string(apierr.CodePathNotRegistered) {
			t.Fatalf("%s refresh = %+v, want failed with PATH_NOT_REGISTERED", path, refresh)
		}
		if replacement := getPath(t, client, path); replacement.Description == nil || *replacement.Description != "a replacement" || replacement.Observation != nil {
			t.Fatalf("%s replacement = %+v, want the other call's, unobserved", path, replacement)
		}
	}
}

// stubReader reads a Filesystem live from its folder, a Bucket live by
// listed, and an inventory by inventory, else by every path being a
// folder of one file. during, when set, runs as each read starts, with the
// paths it was asked for, as a concurrent call could act while a read is
// under way; live counts the live reads.
type stubReader struct {
	liveFilesystem
	listed    func(path string) observation.TargetResult
	inventory func(handle storage.InventoryHandleRecord, path string) observation.TargetResult
	during    func(ctx context.Context, source storage.InventoryHandleRecord, paths []string)
	live      *int
}

func (reader stubReader) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	if reader.live != nil {
		*reader.live++
	}
	if id.Type == extid.Filesystem {
		source, err := reader.liveFilesystem.Resolve(ctx, id, binding)
		return reader.hooked(source, storage.InventoryHandleRecord{}), err
	}
	return reader.hooked(listing(reader.listed), storage.InventoryHandleRecord{}), nil
}

func (reader stubReader) ResolveInventory(_ context.Context, id extid.StorageID, _ storage.RefreshBinding, handle storage.InventoryHandleRecord) (observation.MultiSource, error) {
	if reader.inventory != nil {
		return reader.hooked(listing(func(path string) observation.TargetResult { return reader.inventory(handle, path) }), handle), nil
	}
	kind := observation.KindDirectory
	if id.Type == extid.Bucket {
		kind = observation.KindPrefix
	}
	return reader.hooked(listing(func(path string) observation.TargetResult {
		result := found(path, kind, observation.CoverageFull)
		if !handle.PublishedAt.IsZero() {
			result.Result.StartedAt, result.Result.ObservedAt = handle.PublishedAt, handle.PublishedAt
		}
		return result
	}), handle), nil
}

// hooked is source with during run as each of its reads starts; handle is
// the inventory it reads, zero for a live read.
func (reader stubReader) hooked(source observation.MultiSource, handle storage.InventoryHandleRecord) observation.MultiSource {
	if reader.during == nil || source == nil {
		return source
	}
	return hookedRead{source: source, before: func(ctx context.Context, paths []string) { reader.during(ctx, handle, paths) }}
}

// hookedRead runs before as each read starts.
type hookedRead struct {
	source observation.MultiSource
	before func(ctx context.Context, paths []string)
}

func (read hookedRead) ObserveMany(ctx context.Context, target observation.Target, paths []string, limits observation.Limits) ([]observation.TargetResult, error) {
	read.before(ctx, paths)
	return read.source.ObserveMany(ctx, target, paths, limits)
}

// listing reads each path by the function.
type listing func(path string) observation.TargetResult

func (read listing) ObserveMany(_ context.Context, _ observation.Target, paths []string, _ observation.Limits) ([]observation.TargetResult, error) {
	results := make([]observation.TargetResult, len(paths))
	for index, path := range paths {
		results[index] = read(path)
	}
	return results, nil
}

// found is a path read whole or in part, holding one file of 3 bytes.
func found(path string, kind observation.Kind, coverage observation.Coverage) observation.TargetResult {
	now := time.Now().UTC()
	size := int64(3)
	result := observation.Result{Kind: kind, Coverage: coverage, Consistency: observation.ConsistencyBestEffort, Stats: &observation.Stats{Count: 1, Bytes: 4096, SizeBytes: &size}, StartedAt: now, ObservedAt: now, Producer: "test", ProducerVersion: "v1"}
	return observation.TargetResult{Path: path, Meaningful: true, Result: result}
}

// readBy makes the record's first observations read through reader.
func (record *testRecord) readBy(reader stubReader) {
	record.backend.Observer = storage.NewRefresher(record.store, reader, record.backend.Service, nil)
}

// useInventory puts an imported inventory of id that lists everything in
// use, as commitInventory does, and answers its ID.
func (record *testRecord) useInventory(t *testing.T, id extid.StorageID) extid.Payload {
	t.Helper()
	inventoryID := extid.Payload{9}
	record.putInUse(t, id, inventoryID, time.Now().UTC().Add(-time.Hour))
	return inventoryID
}

// putInUse puts an imported inventory of id, of its own listing, which
// ended at listed, in use as commitInventory does.
func (record *testRecord) putInUse(t *testing.T, id extid.StorageID, inventoryID extid.Payload, listed time.Time) {
	t.Helper()
	manifest := strings.Repeat(fmt.Sprintf("%02x", inventoryID[0]), 32)
	location := "/listings/" + id.String() + "/" + manifest[:2]
	row := storage.ExternalInventory{
		ID:         inventoryID,
		StorageID:  id,
		Location:   location,
		ImportedAt: listed,
		Result:     storage.InventoryResult{Coverage: storage.InventoryCoverageFull, ListingStartedAt: &listed, FileCount: new(int64(0)), ListingFinishedAt: listed, ManifestSHA256: manifest},
	}
	if _, _, err := record.store.InsertExternalInventory(t.Context(), row); err != nil {
		t.Fatal(err)
	}

	// A read that captured no path keeps every registered path as it is.
	use := storage.InventoryUse{
		StorageID:   id,
		InventoryID: inventoryID,
		Handle:      storage.InventoryHandleRecord{Location: location, PublishedAt: listed, ManifestSHA256: manifest},
		Read:        storage.PathRead{StorageID: id, Source: storage.ObservationSourceInventory, InventoryID: &inventoryID, Run: manifest, BeganAt: listed, EndedAt: listed, Captured: map[string]bool{}},
	}
	if result, err := record.store.PutInventoryInUse(t.Context(), use, listed); err != nil || result.Refusal != nil {
		t.Fatalf("put inventory in use = (%+v, %v)", result, err)
	}
}

// TestFirstObservationOfABucket registers paths on a Bucket with no
// inventory in use. With live listing on, a path the provider lists gets
// a live observation; a path the provider's listing stopped before
// reaching keeps no observation, and its first observation failed with
// INCOMPLETE_COVERAGE. With live listing off nothing is read. Once an
// inventory that lists the path is in use, it is read in place of the
// provider, and the observation names it.
func TestFirstObservationOfABucket(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	id := addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}, LiveListing: &live})
	reads := 0
	record.readBy(stubReader{listed: func(path string) observation.TargetResult {
		reads++
		if path == "stopped/" {
			return observation.TargetResult{Path: path}
		}
		return found(path, observation.KindPrefix, observation.CoverageTruncated)
	}})
	client := localClient(t, record.backend)
	register := func(path string) apiv1.PathWriteResult {
		t.Helper()
		response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: path})
		if err != nil || response.JSON201 == nil {
			t.Fatalf("register %s = %v %s", path, err, response.Body)
		}
		return *response.JSON201
	}

	listed := register("runs/")
	if refresh := listed.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceLive {
		t.Fatalf("runs/ refresh = %+v", refresh)
	}
	if observation := listed.Registration.Observation; observation == nil || observation.Source != apiv1.SourceLive || observation.Coverage != apiv1.CoverageTruncated || observation.InventoryID != nil {
		t.Fatalf("runs/ observation = %+v", observation)
	}

	stopped := register("stopped/")
	want := map[string]any{"storage_id": id.String(), "path": "stopped/", "truncated_count": 0, "not_reached_count": 1, "reason": "not_reached"}
	if refresh := stopped.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != "INCOMPLETE_COVERAGE" || !sameJSON(t, refresh.Error.Details, want) {
		t.Fatalf("stopped/ refresh = %+v", refresh)
	}
	if stopped.Registration.Observation != nil {
		t.Fatalf("stopped/ observation = %+v, want none", stopped.Registration.Observation)
	}

	off := false
	if _, err := record.backend.Service.UpdateStorage(t.Context(), storage.StorageRef{ID: &id}, storage.StorageUpdate{LiveListing: &off}); err != nil {
		t.Fatal(err)
	}
	readsBefore := reads
	if refresh := register("off/").Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || refresh.Error != nil || reads != readsBefore {
		t.Fatalf("off/ refresh = %+v after %d reads, want skipped and none", refresh, reads-readsBefore)
	}

	inventoryID := record.useInventory(t, id)
	fromInventory := register("listed/")
	if refresh := fromInventory.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || refresh.Source == nil || *refresh.Source != apiv1.SourceInventory {
		t.Fatalf("listed/ refresh = %+v", refresh)
	}
	observation := fromInventory.Registration.Observation
	wantID := extid.ID{Type: extid.Inventory, Payload: inventoryID}.String()
	if observation == nil || observation.Source != apiv1.SourceInventory || observation.InventoryID == nil || *observation.InventoryID != wantID {
		t.Fatalf("listed/ observation = %+v, want one naming %s", observation, wantID)
	}
}

// TestFirstObservationNeverReadsAnInventoryWithoutItsID attaches a
// listing to the Filesystem with no inventory in use, as the old surface
// could: an observation from it could not name its inventory, so the
// first observation passes it over and reads the folder live.
func TestFirstObservationNeverReadsAnInventoryWithoutItsID(t *testing.T) {
	record := newTestRecord(t)
	record.readBy(stubReader{liveFilesystem: liveFilesystem{source: localfs.NewSource("test")}})
	record.useInventory(t, record.id)
	db, err := sql.Open("sqlite", record.database)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), "PRAGMA foreign_keys = OFF; DELETE FROM inventories"); err != nil {
		t.Fatal(err)
	}
	client := localClient(t, record.backend)

	response, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || response.JSON201 == nil {
		t.Fatalf("register = %v %s", err, response.Body)
	}
	observation := response.JSON201.Registration.Observation
	if refresh := response.JSON201.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || observation == nil || observation.Source != apiv1.SourceLive || observation.InventoryID != nil {
		t.Fatalf("register = %s", response.Body)
	}
}

// TestRepeatRootRegistrationSkipsObservation checks both registration routes
// with live listing enabled, files on disk, and no inventory in use.
func TestRepeatRootRegistrationSkipsObservation(t *testing.T) {
	for _, route := range []string{"single", "batch"} {
		t.Run(route, func(t *testing.T) {
			record := newTestRecord(t)
			reads := 0
			record.readBy(stubReader{liveFilesystem: liveFilesystem{source: localfs.NewSource("test")}, live: &reads})
			on := true
			if _, err := record.backend.Service.UpdateStorage(t.Context(), storage.StorageRef{ID: &record.id}, storage.StorageUpdate{LiveListing: &on}); err != nil {
				t.Fatal(err)
			}
			client := localClient(t, record.backend)

			var result apiv1.PathWriteResult
			switch route {
			case "single":
				response, err := client.RegisterPathWithBodyWithResponse(t.Context(), "work", "application/json", strings.NewReader(`{"path":"","refresh":true,"description":"Root metadata"}`))
				if err != nil {
					t.Fatal(err)
				}
				if response.JSON200 == nil {
					t.Fatalf("register root = %d %s", response.StatusCode(), response.Body)
				}
				result = *response.JSON200
			case "batch":
				batch := applied(t, client, "work", `{"items":[{"path":"","refresh":true,"description":"Root metadata"}]}`)
				if len(batch.Items) != 1 || batch.Items[0].Result == nil {
					t.Fatalf("register root in batch = %+v", batch.Items)
				}
				result = *batch.Items[0].Result
			}

			if result.Created || !result.Changed || result.Registration == nil {
				t.Fatalf("root write = %+v, want a changed existing registration", result)
			}
			if refresh := result.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeSkipped || refresh.Source != nil || refresh.Error != nil {
				source := "null"
				if refresh.Source != nil {
					source = string(*refresh.Source)
				}
				t.Errorf("root refresh outcome = %s, source = %s, want skipped with null source", refresh.Outcome, source)
			}
			if reads != 0 {
				t.Errorf("root registration performed %d live reads, want zero", reads)
			}
			shown, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: ""})
			if err != nil {
				t.Fatal(err)
			}
			if shown.JSON200 == nil || shown.JSON200.Description == nil || *shown.JSON200.Description != "Root metadata" || shown.JSON200.Observation != nil {
				t.Errorf("stored root = %s, want updated description and no observation", shown.Body)
			}
		})
	}
}

// TestAFirstObservationLandsOnlyOnItsRegistration registers a path by
// createPath, by updatePath and by a batch; while each first observation
// reads, another call removes the path and registers it again without a
// refresh, leaving an unobserved row at the first generation. The first
// observation is not published onto that row: it failed with
// PATH_NOT_REGISTERED, and each answer is the registration its own write
// made. A claim of a registration that is no longer the path's is refused.
func TestAFirstObservationLandsOnlyOnItsRegistration(t *testing.T) {
	record := newTestRecord(t)
	record.useInventory(t, record.id)
	var client *apiv1.ClientWithResponses
	replaced := map[string]bool{}
	record.readBy(stubReader{during: func(ctx context.Context, _ storage.InventoryHandleRecord, paths []string) {
		path := paths[0]
		if replaced[path] {
			return
		}
		replaced[path] = true
		replaceUnobserved(ctx, t, client, path)
	}})
	client = localClient(t, record.backend)

	created, err := client.RegisterPathWithResponse(t.Context(), "work", apiv1.CreatePathRequest{Path: "atlas"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	updated := patched(t, client, "work", "atlas/runs", `{"tags":{"stage":"raw"}}`)
	batch := applied(t, client, "work", `{"items":[{"path":"atlas/runs/42"}]}`)
	for _, written := range []apiv1.PathWriteResult{*created.JSON201, updated, *batch.Items[0].Result} {
		path := written.Registration.Path
		if written.Registration.Description != nil || written.Registration.Observation != nil {
			t.Fatalf("%s registration = %+v, want its own, unobserved", path, written.Registration)
		}
		if refresh := written.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || string(refresh.Error.Code) != string(apierr.CodePathNotRegistered) {
			t.Fatalf("%s refresh = %+v, want failed with PATH_NOT_REGISTERED", path, refresh)
		}
		replacement := getPath(t, client, path)
		if replacement.Description == nil || *replacement.Description != "a replacement" || replacement.Observation != nil {
			t.Fatalf("%s replacement = %+v, want its own, unobserved", path, replacement)
		}
	}

	_, err = record.backend.Observer.ObserveFirst(t.Context(), record.id, "atlas", storage.RegistrationKey(-1), false)
	if !errors.Is(err, storage.ErrRegistrationGone) {
		t.Fatalf("a claim of another registration = %v, want ErrRegistrationGone", err)
	}
}

// replaceUnobserved removes path and registers it again with a
// description and no refresh, as a concurrent call could.
func replaceUnobserved(ctx context.Context, t *testing.T, client *apiv1.ClientWithResponses, path string) {
	t.Helper()
	force, refresh := true, false
	deleted, err := client.UnregisterPathWithResponse(ctx, "work", &apiv1.UnregisterPathParams{Path: path, Force: &force})
	if err != nil || deleted.StatusCode() != http.StatusOK {
		t.Errorf("delete %s = %v %v", path, err, deleted)
	}
	created, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: path, Description: wire.Of("a replacement"), Refresh: &refresh})
	if err != nil || created.JSON201 == nil || created.JSON201.Registration.Observation != nil {
		t.Errorf("create %s = %v %v", path, err, created)
	}
}

// TestABatchAnswersWithTheObservationItPublished observes a path a batch
// registered from the inventory in use; another call then refreshes it
// live before the batch answers. The item answers with the observation
// the batch published, which names the inventory and was taken when its
// listing ended.
func TestABatchAnswersWithTheObservationItPublished(t *testing.T) {
	record := newTestRecord(t)
	record.readBy(stubReader{liveFilesystem: liveFilesystem{source: localfs.NewSource("test")}})
	listed := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	record.putInUse(t, record.id, extid.Payload{9}, listed)
	client := localClient(t, record.backend)
	live := storage.EntrySourceLive
	batchCommitted = func(ctx context.Context) {
		if _, err := record.backend.Observer.RefreshPath(ctx, record.id, "atlas", storage.PathRefreshRequest{Source: &live}); err != nil {
			t.Errorf("refresh = %v", err)
		}
	}
	t.Cleanup(func() { batchCommitted = nil })

	result := applied(t, client, "work", `{"items":[{"path":"atlas"}]}`)
	written := result.Items[0].Result
	if written.Refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded || written.Refresh.Source == nil || *written.Refresh.Source != apiv1.SourceInventory {
		t.Fatalf("refresh = %+v", written.Refresh)
	}
	observation := written.Registration.Observation
	if observation == nil || observation.Source != apiv1.SourceInventory || observation.InventoryID == nil || !observation.ObservedAt.Equal(listed) {
		t.Fatalf("observation = %+v, want the inventory's, of %s", observation, listed)
	}
	if stored := getPath(t, client, "atlas").Observation; stored == nil || stored.Source != apiv1.SourceLive {
		t.Fatalf("stored observation = %+v, want the later live one", stored)
	}
}

// TestAFailedFirstObservationStaysFailed registers a Bucket path whose
// live read stops before it reaches the path; another call removes the
// path while it reads. The answer is the registration the write made, and
// its first observation failed with the read's own error.
func TestAFailedFirstObservationStaysFailed(t *testing.T) {
	record := newTestRecord(t)
	slug, region, live := "archive", "us-east-1", true
	addTestBucket(t, record.backend.Service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Slug: &slug, Options: map[string]string{storage.OptionRegion: region}, LiveListing: &live})
	var client *apiv1.ClientWithResponses
	force := true
	record.readBy(stubReader{
		listed: func(path string) observation.TargetResult { return observation.TargetResult{Path: path} },
		during: func(ctx context.Context, _ storage.InventoryHandleRecord, paths []string) {
			deleted, err := client.UnregisterPathWithResponse(ctx, "archive", &apiv1.UnregisterPathParams{Path: paths[0], Force: &force})
			if err != nil || deleted.StatusCode() != http.StatusOK {
				t.Errorf("delete = %v %v", err, deleted)
			}
		},
	})
	client = localClient(t, record.backend)

	response, err := client.RegisterPathWithResponse(t.Context(), "archive", apiv1.CreatePathRequest{Path: "runs/"})
	if err != nil || response.JSON201 == nil {
		t.Fatalf("createPath = %v %v", err, response)
	}
	if path := response.JSON201.Registration.Path; path != "runs/" {
		t.Fatalf("registration = %s, want runs/", path)
	}
	if refresh := response.JSON201.Refresh; refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != "INCOMPLETE_COVERAGE" {
		t.Fatalf("refresh = %+v, want failed with INCOMPLETE_COVERAGE", refresh)
	}
}
