// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// TestReservedKeysAreRefusedOnEveryWrite refuses a varve. tag or attribute
// key, after trimming, on each write a request reaches, and writes
// nothing.
func TestReservedKeysAreRefusedOnEveryWrite(t *testing.T) {
	ctx := context.Background()
	service := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()

	reserved := map[string]*string{" varve.inventory ": tagValue("in-use")}
	attributes := map[string]storage.AttributeValue{"varve.inventory_id": "inv_x"}
	for name, write := range map[string]func() error{
		"root tag patch": func() error {
			_, err := service.UpdatePath(ctx, id, "", storage.PathPatch{Tags: reserved})
			return err
		},
		"path tag patch": func() error {
			_, err := service.UpdatePath(ctx, id, "runs", storage.PathPatch{Tags: reserved})
			return err
		},
		"root tag delete": func() error {
			_, err := service.UpdatePath(ctx, id, "", storage.PathPatch{Tags: map[string]*string{" varve.inventory": nil}})
			return err
		},
		"path tag delete": func() error {
			_, err := service.UpdatePath(ctx, id, "runs", storage.PathPatch{Tags: map[string]*string{"varve.inventory": nil}})
			return err
		},
		"registration tags": func() error {
			_, err := service.CreatePath(ctx, id, "runs", storage.PathPatch{Tags: reserved})
			return err
		},
		"registration attributes": func() error {
			_, err := service.CreatePath(ctx, id, "runs", storage.PathPatch{Attributes: attributes})
			return err
		},
		"attribute removal": func() error {
			_, err := service.UpdatePath(ctx, id, "runs", storage.PathPatch{Attributes: map[string]storage.AttributeValue{"varve.inventory_id": nil}})
			return err
		},
	} {
		if err := write(); !refusedKey(err) {
			t.Fatalf("%s with a reserved key = %v, want it refused", name, err)
		}
	}

	for _, dryRun := range []bool{true, false} {
		batch, err := service.ApplyPathBatch(ctx, id, storage.PathBatch{
			DryRun: dryRun,
			Items: []storage.PathBatchItem{
				{Path: "tagged", Patch: storage.PathPatch{Tags: reserved}},
				{Path: "attributed", Patch: storage.PathPatch{Attributes: attributes}},
			},
		})
		if err != nil || batch[0].Status != storage.PathBatchInvalid || batch[1].Status != storage.PathBatchInvalid {
			t.Fatalf("batch (dry run %t) = (%+v, %v), want both refused", dryRun, batch, err)
		}
	}
	for _, path := range []string{"runs", "tagged", "attributed"} {
		read, err := service.UpdatePath(ctx, id, path, storage.PathPatch{})
		if err != nil || read.Created || read.State.Registration != nil {
			t.Fatalf("a refused write registered %s: (%+v, %v)", path, read, err)
		}
	}
}

// refusedKey reports whether err refuses a request for a key it states.
func refusedKey(err error) bool {
	var portable *apierr.Error
	return errors.As(err, &portable) && (portable.Code() == apierr.CodeInvalidKey || portable.Code() == apierr.CodeInvalidRequest)
}

// TestRemovingEveryStorageTagKeepsVarveKeys removes every tag of a
// Filesystem's root that also carries a tag Varve wrote: Varve's stays,
// and removing it by name is refused as reserved.
func TestRemovingEveryStorageTagKeepsVarveKeys(t *testing.T) {
	ctx := context.Background()
	service := testServiceWith(t, storage.Machine{Locate: everyFolderIsATop, Markers: &aliasDisk{}}, storage.Readers{})
	added, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	id := added.Resource.ID()
	if _, err := storeOf(t, service).ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "", Input: storage.RegisterPathInput{Tags: map[string]string{"varve.inventory": "kept", "site": "lab-2"}}}}, time.Now()); err != nil {
		t.Fatal(err)
	}

	cleared, err := service.UpdateStorage(ctx, storage.StorageRef{ID: &id}, storage.StorageUpdate{ClearTags: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cleared.Tags, map[string]string{"varve.inventory": "kept"}) {
		t.Errorf("tags after removing every tag = %v, want Varve's alone", cleared.Tags)
	}

	_, err = service.UpdateStorage(ctx, storage.StorageRef{ID: &id}, storage.StorageUpdate{Tags: map[string]*string{"varve.inventory": nil}})
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidKey || !reflect.DeepEqual(failure.Details(), map[string]any{"key": "varve.inventory", "reason": "reserved"}) {
		t.Fatalf("removing varve.inventory = %v, want INVALID_KEY reserved", err)
	}
}
