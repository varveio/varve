// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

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
// nothing, and answers a null registration, not the other call's.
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
