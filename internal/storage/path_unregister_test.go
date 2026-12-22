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

// TestUnregisterPathRefusals unregisters paths of a Filesystem whose root
// carries a tag. A path with a description, tags or attributes of its own
// is refused with PATH_HAS_METADATA unless forced, naming what it holds,
// with empty lists for the keys it does not hold; the root is refused with
// PATH_IS_ROOT, forced or not; and a request that named the storage by a
// slug that is no longer its own, as a rename between a handler's lookup
// and the write leaves it, finds no Filesystem. A refusal deletes nothing
// and builds no answer.
func TestUnregisterPathRefusals(t *testing.T) {
	description := "Atlas experiments"
	for _, test := range []struct {
		name    string
		path    string
		slug    string
		input   storage.RegisterPathInput
		force   bool
		code    apierr.Code
		message string
		details map[string]any
	}{
		{
			name:    "EverythingItHolds",
			path:    "atlas",
			input:   storage.RegisterPathInput{Description: &description, Tags: map[string]string{"retention": "keep", "project": "atlas"}, Attributes: map[string]storage.AttributeValue{"seed": 7.0, "git.commit": "a1b2c3d"}},
			code:    apierr.CodePathHasMetadata,
			message: "atlas has a description, 2 tags and 2 attributes; unregistering it would delete them",
			details: map[string]any{"path": "atlas", "description": true, "tag_keys": []string{"project", "retention"}, "attribute_keys": []string{"git.commit", "seed"}},
		},
		{
			name:    "ADescriptionAlone",
			path:    "atlas",
			input:   storage.RegisterPathInput{Description: &description},
			code:    apierr.CodePathHasMetadata,
			message: "atlas has a description; unregistering it would delete them",
			details: map[string]any{"path": "atlas", "description": true, "tag_keys": []string{}, "attribute_keys": []string{}},
		},
		{
			name:    "ATagAndAnAttribute",
			path:    "atlas",
			input:   storage.RegisterPathInput{Tags: map[string]string{"project": "atlas"}, Attributes: map[string]storage.AttributeValue{"seed": 7.0}},
			code:    apierr.CodePathHasMetadata,
			message: "atlas has 1 tag and 1 attribute; unregistering it would delete them",
			details: map[string]any{"path": "atlas", "description": false, "tag_keys": []string{"project"}, "attribute_keys": []string{"seed"}},
		},
		{
			name:  "ASlugNoLongerItsOwn",
			path:  "atlas",
			slug:  "renamed",
			force: true,
			code:  apierr.CodeFilesystemNotFound,
		},
		{
			name: "TheRoot",
			path: "",
			code: apierr.CodePathIsRoot,
		},
		{
			name:  "TheRootForced",
			path:  "",
			force: true,
			code:  apierr.CodePathIsRoot,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now()
			service, store, id := lookingService(t, &lookDisk{t: t}, &now)
			if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "", Input: storage.RegisterPathInput{Tags: map[string]string{"site": "lab-2"}}}}, time.Now()); err != nil {
				t.Fatal(err)
			}
			if test.path != "" {
				if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: test.path, Input: test.input}}, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			before, err := store.GetMetadataState(ctx, id.Owner(), test.path)
			if err != nil {
				t.Fatal(err)
			}

			answered := false
			err = service.UnregisterPath(ctx, storage.NamedStorage{ID: id, Slug: test.slug}, test.path, test.force, func(storage.MetadataState) error {
				answered = true
				return nil
			})

			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != test.code {
				t.Fatalf("UnregisterPath = %v, want %s", err, test.code)
			}
			details := map[string]any{"storage_id": id.String()}
			for key, value := range test.details {
				details[key] = value
			}
			if !reflect.DeepEqual(failure.Details(), details) {
				t.Errorf("details = %#v, want %#v", failure.Details(), details)
			}
			if test.message != "" && failure.Message() != test.message {
				t.Errorf("message = %q, want %q", failure.Message(), test.message)
			}
			if answered {
				t.Error("a refusal built an answer")
			}
			if after, err := store.GetMetadataState(ctx, id.Owner(), test.path); err != nil || !reflect.DeepEqual(after, before) {
				t.Errorf("%q after the refusal = (%+v, %v), want it as it was, %+v", test.path, after, err, before)
			}
		})
	}
}

// TestUnregisterPathRemovesTheRowAlone unregisters a path whose only tag
// is one it inherits, unforced, and a path with metadata, forced: each row
// goes with what it held, the answer is built from the path's state just
// before, and the path below stays registered.
func TestUnregisterPathRemovesTheRowAlone(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	service, store, id := lookingService(t, &lookDisk{t: t}, &now)
	if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: "", Input: storage.RegisterPathInput{Tags: map[string]string{"site": "lab-2"}}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for path, input := range map[string]storage.RegisterPathInput{
		"bare":           {},
		"tagged":         {Tags: map[string]string{"project": "atlas"}},
		"tagged/runs/42": {},
		"bare/runs/42":   {},
	} {
		if _, err := store.ApplyRegistrationsAtomically(ctx, id, []storage.RegistrationWrite{{Path: path, Input: input}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	for path, force := range map[string]bool{"bare": false, "tagged": true} {
		before, err := store.GetMetadataState(ctx, id.Owner(), path)
		if err != nil {
			t.Fatal(err)
		}
		var answered *storage.MetadataState
		if err := service.UnregisterPath(ctx, storage.NamedStorage{ID: id}, path, force, func(state storage.MetadataState) error {
			answered = &state
			return nil
		}); err != nil {
			t.Fatalf("UnregisterPath(%s, force %t) = %v", path, force, err)
		}
		if answered == nil || !reflect.DeepEqual(*answered, before) {
			t.Errorf("%s answered %+v, want its state before, %+v", path, answered, before)
		}
		if after, err := store.GetMetadataState(ctx, id.Owner(), path); err != nil || after.Registration != nil {
			t.Errorf("%s after UnregisterPath = (%+v, %v), want it unregistered", path, after.Registration, err)
		}
		if below, err := store.GetMetadataState(ctx, id.Owner(), path+"/runs/42"); err != nil || below.Registration == nil {
			t.Errorf("%s/runs/42 after UnregisterPath = (%+v, %v), want it registered", path, below.Registration, err)
		}
	}
}
