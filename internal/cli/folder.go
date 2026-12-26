// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storagepath"
)

// A path of a recorded Bucket typed without its final slash is sent as
// typed to a read, which answers for the key prefix PATH/ where nothing is
// at the key and the prefix exists, and names the path it answered for
// (api/v1/spec/api/wire-rules.md#a-bucket-path-without-its-final-slash).
// A write takes its path exactly. A command that adds learns the path with
// one read first (writeTarget); one that removes sends the key as typed,
// and names the folder in a step (folderStep). The command then names
// PATH/ as if it had been typed
// (api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash).

// folder is the key prefix PATH/ that the target may name in place of the
// key PATH. ok is false for a target that is always as typed: the root, a
// path that ends in "/", a Filesystem's path and an unrecorded Bucket.
func (r resolved) folder() (resolved, bool) {
	if r.public != nil || r.storage.Kind != apiv1.StorageKindBucket || storagepath.IsKeyPrefix(r.path) {
		return resolved{}, false
	}
	r.path += "/"

	return r, true
}

// answeredFor is at as the operation answered for it, which named path:
// its folder, with word, the target as typed, given the final slash too,
// when the operation read at as its key prefix; otherwise at and word.
func (s *session) answeredFor(at resolved, word, path string) (resolved, string) {
	folder, ok := at.folder()
	if !ok || path != folder.path {
		return at, word
	}

	return s.useFolder(folder), word + "/"
}

// refusedFor is answeredFor with the path a refusal names (refusalPath).
func (s *session) refusedFor(at resolved, word string, err error) (resolved, string) {
	return s.answeredFor(at, word, refusalPath(err))
}

// refusalPath is the path an operation's refusal names in its details,
// empty when it names none.
func refusalPath(err error) string {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return ""
	}
	path, _ := failure.Details()["path"].(string)

	return path
}

// useFolder makes folder the target the session names in a failure. A
// command that prints steps with the target as typed adds the final slash
// to that word too.
func (s *session) useFolder(folder resolved) resolved {
	s.target = &folder
	return folder
}

// meantFolder learns, before a command that needs a key prefix, which path
// a read answers for when given at (learnPath): its folder, when the read
// names it.
func (s *session) meantFolder(ctx context.Context, at resolved) (resolved, bool) {
	folder, ok := at.folder()
	if !ok {
		return resolved{}, false
	}
	path, _ := s.learnPath(ctx, at)

	return folder, path == folder.path
}

// learnPath is the one read that learns which path a read answers for when
// given at, a Bucket key: with an inventory in use, one entry of the key's
// listing (listEntries with limit 1), whose refusal as not_a_folder also
// says the object is there (held); without one, getPath. Its answer or its
// refusal names the path; a refusal that names none, such as a failure of
// the read, gives "".
func (s *session) learnPath(ctx context.Context, at resolved) (path string, held bool) {
	if at.storage.InventoryID != nil {
		response, err := s.readEntries(ctx, at, apiv1.ListEntriesParams{Path: &at.path, Limit: new(1)})
		if err == nil && response.JSON200 != nil {
			return response.JSON200.Path, false
		}
		return refusalPath(err), isReason(err, "not_a_folder")
	}

	response, err := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &apiv1.GetPathParams{Path: at.path})
	if err == nil && response.JSON200 != nil {
		return response.JSON200.Path, false
	}
	return refusalPath(err), false
}

func isReason(err error, reason string) bool {
	var failure *apierr.Error
	return errors.As(err, &failure) && failure.Details()["reason"] == reason
}

// writeTarget is the path a write that adds sends for at, which the
// operation takes exactly (api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash):
// at as typed with exact, and otherwise the path a read answers for, which
// one read learns (learnPath). A read that names no path leaves at as
// typed.
func (s *session) writeTarget(ctx context.Context, at resolved, exact bool) resolved {
	s.exact = exact
	folder, ok := at.folder()
	if exact || !ok {
		return at
	}

	var path string
	path, s.keyHeld = s.learnPath(ctx, at)
	if path != folder.path {
		return at
	}

	return s.useFolder(folder)
}

// folderStep is the step that retypes the command for path+"/", where path
// is a Bucket key of storage typed without its final slash: a write that
// removes takes the key as typed, and names its folder this way when the
// folder is what exists.
func (s *session) folderStep(storage, path string) (step, bool) {
	word, ok := s.keyWords[[2]string{storage, path}]
	if !ok {
		return step{}, false
	}
	command, ok := retyped(s.app.host, s.command, word, word+"/")
	if !ok {
		return step{}, false
	}

	return step{"to name the folder", command}, true
}

// removedFromFolder learns, after a patch of removals alone found at not
// registered, whether a read given at answers for its folder (learnPath),
// and then names the folder in a step of the receipt's note
// (writeReceipt).
func (s *session) removedFromFolder(ctx context.Context, at resolved) {
	folder, ok := at.folder()
	if !ok {
		return
	}
	if path, _ := s.learnPath(ctx, at); path != folder.path {
		return
	}
	if named, ok := s.folderStep(string(at.storage.ID), at.path); ok {
		s.folderAfter = &named
	}
}

// noteFolder writes, after a write that registered at as typed, the note
// that a folder of a Bucket ends in /: at is a Bucket key, typed without
// --exact, that neither the registration's first reading nor the read
// before the write (writeTarget) found an object at.
func (s *session) noteFolder(at resolved, registration *apiv1.Path) {
	folder, ok := at.folder()
	if s.exact || s.keyHeld || !ok || registration == nil || registration.Path != at.path {
		return
	}
	if observed := registration.Observation; observed != nil && observed.Kind == apiv1.ObservedKindObject {
		return
	}
	s.app.note(s.command, "a folder of a Bucket ends in /: "+printableTarget(folder.address()))
}
