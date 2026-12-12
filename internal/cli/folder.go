// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// A path of a recorded Bucket typed without its final slash is the key as
// typed, unless the key is absent and the key prefix PATH/ holds
// something: then the target is PATH/, and the command runs as if it had
// been typed (api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash).
// Each command learns which from what it reads
// (api/v1/spec/cli/one-command-one-operation.md#reads-that-learn-which-path-was-meant).

// folderProbeSeconds bounds a live read that learns which path was meant.
const folderProbeSeconds = 5

// folder is the key prefix PATH/ that the target may name in place of the
// key PATH. ok is false for a target that is always as typed: the root, a
// path that ends in "/", a Filesystem's path and an unrecorded Bucket.
func (r resolved) folder() (resolved, bool) {
	if r.public != nil || r.storage.Kind != apiv1.StorageKindBucket || r.path == "" || strings.HasSuffix(r.path, "/") {
		return resolved{}, false
	}
	r.path += "/"

	return r, true
}

// heldFolder learns whether the key at names is absent and the key prefix
// PATH/ lists an entry, both read from source (nil for the inventory in
// use). keyAbsent says that the command's own answer showed the key
// absent already, so it is not read again. held is true with the folder
// to use; found is true when the key was there. A read that fails leaves
// both false.
func (s *session) heldFolder(ctx context.Context, at resolved, source *apiv1.Source, anonymous, keyAbsent bool) (folder resolved, held, found bool) {
	folder, ok := at.folder()
	if !ok {
		return resolved{}, false, false
	}

	params := apiv1.ListEntriesParams{Source: source, Limit: new(1)}
	live := source != nil && *source == apiv1.SourceLive
	if live {
		params.MaxDurationSeconds = new(folderProbeSeconds)
		defer s.noteCredentialedUse(at.storage)
	}
	if anonymous {
		params.Anonymous = new(true)
	}

	if !keyAbsent {
		params.Path = &at.path
		_, err := s.readEntries(ctx, at, params)
		if !absentKey(err) {
			return resolved{}, false, isReason(err, "not_a_folder")
		}
	}

	params.Path = &folder.path
	response, err := s.readEntries(ctx, folder, params)
	if err != nil || response.JSON200 == nil || len(response.JSON200.Items) == 0 {
		return resolved{}, false, false
	}

	return folder, true, false
}

// absentKey reports whether err is listEntries refusing a Bucket key as
// absent from the source it read: INVALID_PATH with no reason, or with
// not_in_inventory. A key that is there is refused as not_a_folder.
func absentKey(err error) bool {
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
		return false
	}
	reason, given := failure.Details()["reason"]

	return !given || reason == "not_in_inventory"
}

func isReason(err error, reason string) bool {
	var failure *apierr.Error
	return errors.As(err, &failure) && failure.Details()["reason"] == reason
}

// useFolder makes folder the target the session names in a failure.
func (s *session) useFolder(folder resolved) resolved {
	s.target = &folder
	return folder
}

// writeTarget is the path a write that registers sends for at: at, or
// its folder when the key is absent, the folder lists an entry and at is
// not registered. It reads the inventory in use, or live where none is in
// use, the live listing is on and the write may read the storage. Where
// it registers at without having found the key, the receipt says how a
// folder is written (noteFolder).
func (s *session) writeTarget(ctx context.Context, at resolved, exact, noRefresh, anonymous bool) resolved {
	candidate, ok := at.folder()
	if exact || !ok {
		return at
	}

	var source *apiv1.Source
	switch {
	case at.storage.InventoryID != nil:
	case at.storage.LiveListing && !noRefresh:
		source = new(apiv1.SourceLive)
	default:
		s.folderNote = candidate.address()
		return at
	}

	folder, held, found := s.heldFolder(ctx, at, source, anonymous, false)
	if found {
		return at
	}
	if held && isCode(s.getPath(ctx, at), apierr.CodePathNotRegistered) {
		return s.useFolder(folder)
	}
	s.folderNote = candidate.address()

	return at
}

// getPath is the error of getPath for at, nil when at is registered.
func (s *session) getPath(ctx context.Context, at resolved) error {
	_, err := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &apiv1.GetPathParams{Path: at.path})
	return err
}

// noteFolder writes the note of a key a write registered as typed without
// having found it: a folder of a Bucket ends in /. A first reading that
// found the object leaves it out.
func (s *session) noteFolder(registration *apiv1.Path) {
	if s.folderNote == "" || registration != nil && registration.Observation != nil && registration.Observation.Kind == apiv1.ObservedKindObject {
		return
	}
	s.app.note(s.command, "a folder of a Bucket ends in /: "+printableTarget(s.folderNote))
}

// unregisteredFolder is the folder to ask a command that acts on a
// registration again for, when its operation refused at with
// PATH_NOT_REGISTERED. The command reports that refusal when the folder is
// not registered either.
func unregisteredFolder(at resolved, err error) (resolved, bool) {
	if !isCode(err, apierr.CodePathNotRegistered) {
		return resolved{}, false
	}

	return at.folder()
}
