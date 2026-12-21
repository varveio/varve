// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/responsecheck"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
	"github.com/varveio/varve/internal/wire"
)

func TestMain(m *testing.M) {
	// A test's temporary folder is never the top of a mount: each one is
	// taken as the top of its own, so it can be added as a Filesystem.
	localfs.UseMountLocator(func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	})
	testtemp.Resolve()

	os.Exit(responsecheck.Main(m, false))
}

// testRecord is a real record in a temporary folder with one Filesystem,
// work, whose folder holds atlas/README.md and atlas/runs/42/result.txt.
type testRecord struct {
	backend Backend
	// store is the record's store, which backend reads, for writes the
	// API does not make.
	store    *sqlite.Store
	id       extid.StorageID
	root     string
	volumeID *storage.VolumeID
}

func newTestRecord(t *testing.T) testRecord {
	t.Helper()
	return newTestRecordWithClock(t, nil)
}

func newTestRecordWithClock(t *testing.T, now func() time.Time) testRecord {
	t.Helper()
	ctx := t.Context()

	store, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db", "varve.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	service := teststorage.New(store, storage.Machine{
		Files:     localfs.Inspector{},
		Children:  localfs.NewSource("test"),
		Locate:    localfs.CurrentMountLocator(),
		Markers:   localfs.MarkerDisk{Locate: localfs.OpenedMountLocator()},
		MountTops: localfs.CurrentMountTops(),
	}, storage.Readers{}, now, nil)

	refresher := storage.NewRefresher(store, liveFilesystem{localfs.NewSource("test")}, service, nil)

	root := t.TempDir()
	for name, content := range map[string]string{
		"atlas/README.md":          "Atlas experiments.\n",
		"atlas/runs/42/result.txt": "recall 0.71\n",
	} {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	slug := "work"
	created, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: root, Slug: &slug})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Resource.ID()

	return testRecord{
		backend:  Backend{Service: service, Store: store, Observer: refresher},
		store:    store,
		id:       id,
		root:     root,
		volumeID: created.Resource.Filesystem.VolumeID,
	}
}

// liveFilesystem reads a Filesystem live, as the candidate binary does.
type liveFilesystem struct{ source *localfs.Source }

func (resolver liveFilesystem) Resolve(_ context.Context, _ extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	locator, ok := binding.FilesystemLocator()
	if !ok {
		return nil, errors.New("not a Filesystem")
	}
	return resolver.source.Bind(locator)
}

// clients serves handler through the generated client in process and over
// a real HTTP listener.
func clients(t *testing.T, handler http.Handler) map[string]*apiv1.ClientWithResponses {
	t.Helper()

	handler = responsecheck.Handler(t, handler)
	local, err := apiclient.Local(handler)
	if err != nil {
		t.Fatal(err)
	}
	listener := httptest.NewServer(handler)
	t.Cleanup(listener.Close)
	remote, err := apiclient.Remote(listener.URL+"/api/v1", listener.Client())
	if err != nil {
		t.Fatal(err)
	}

	return map[string]*apiv1.ClientWithResponses{"local": local, "http": remote}
}

func wantFailure(t *testing.T, err error, code apierr.Code, status int) *apierr.Error {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != code || failure.HTTPStatus() != status {
		t.Fatalf("want %d %s, got %v", status, code, err)
	}
	return failure
}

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

func sameJSON(t *testing.T, got, want any) bool {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	return string(gotJSON) == string(wantJSON)
}

func TestRepeatRegisterRefreshesWhenRequested(t *testing.T) {
	for _, form := range []string{"single", "batch"} {
		t.Run(form, func(t *testing.T) {
			record := newTestRecord(t)
			reads := 0
			record.readBy(stubReader{liveFilesystem: liveFilesystem{localfs.NewSource("test")}, live: &reads})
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

// tickAfterRegistration delays the live read until the clock has advanced
// past the tick in which the already-persisted registration was made.
type tickAfterRegistration struct{ liveFilesystem }

func (resolver tickAfterRegistration) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	now := time.Now().UTC()
	for !time.Now().After(now) {
		time.Sleep(time.Millisecond)
	}
	return resolver.liveFilesystem.Resolve(ctx, id, binding)
}

// TestUpdatedAtIgnoresRefresh shows that updated_at is the time of what a
// person wrote: a first observation and a refresh leave it, a metadata
// write moves it.
func TestUpdatedAtIgnoresRefresh(t *testing.T) {
	record := newTestRecord(t)
	reader := tickAfterRegistration{liveFilesystem{localfs.NewSource("test")}}
	record.backend.Observer = storage.NewRefresher(record.store, reader, record.backend.Service, nil)
	client := localClient(t, record.backend)
	ctx := t.Context()

	first, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "atlas", Description: wire.Of("Atlas experiments")})
	if err != nil {
		t.Fatal(err)
	}
	registered := first.JSON201.Registration
	if registered.Observation == nil || registered.UpdatedAt != registered.RegisteredAt || !registered.Observation.ObservedAt.After(registered.RegisteredAt.Time) {
		t.Fatalf("registration with its first observation = %s", first.Body)
	}

	if err := os.WriteFile(filepath.Join(record.root, "atlas", "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := record.backend.Observer.RefreshPath(ctx, record.id, "atlas", storage.PathRefreshRequest{}); err != nil {
		t.Fatal(err)
	}
	refreshed := getPath(t, client, "atlas")
	if refreshed.Observation == nil || !refreshed.Observation.ObservedAt.After(registered.Observation.ObservedAt.Time) || refreshed.Observation.Subtree.FileCount != registered.Observation.Subtree.FileCount+1 {
		t.Fatalf("observation after a refresh = %+v, before %+v", refreshed.Observation, registered.Observation)
	}
	if refreshed.UpdatedAt != registered.RegisteredAt || refreshed.RegisteredAt != registered.RegisteredAt {
		t.Fatalf("refresh moved the times: %+v", refreshed)
	}

	edit, err := client.RegisterPathWithResponse(ctx, "work", apiv1.CreatePathRequest{Path: "atlas", Description: wire.Of("Atlas: retrieval experiments")})
	if err != nil {
		t.Fatal(err)
	}
	if edit.JSON200 == nil || edit.JSON200.Created || !edit.JSON200.Changed {
		t.Fatalf("metadata write = %s", edit.Body)
	}
	edited := getPath(t, client, "atlas")
	if !edited.UpdatedAt.After(registered.RegisteredAt.Time) || edited.RegisteredAt != registered.RegisteredAt || !sameJSON(t, edited.Observation, refreshed.Observation) {
		t.Fatalf("after a metadata write = %+v", edited)
	}
}

func getPath(t *testing.T, client *apiv1.ClientWithResponses, path string) apiv1.Path {
	t.Helper()
	shown, err := client.GetPathWithResponse(t.Context(), "work", &apiv1.GetPathParams{Path: path})
	if err != nil {
		t.Fatal(err)
	}
	return *shown.JSON200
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
