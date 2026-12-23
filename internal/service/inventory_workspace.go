// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/localfs"
)

// rootCheck checks the recorded Filesystem root before a listing starts.
type rootCheck struct {
	roots *localfs.Source
}

// CheckFilesystemSource opens the Filesystem root at the file: locator as
// a live refresh opens it, without following a symbolic link, and returns
// that refresh's INVALID_PATH for a root that is, or is reached through, a
// link. A root that cannot be opened for another reason, as one that is
// gone, refuses nothing: the listing is started and ends as its child
// finds the root.
//
// The swath child opens the root by its path again, one component at a
// time without following a symbolic link, as this check does
// (localfs.OpenDirectory), and lists the folder it holds open: a root or a
// folder above it replaced by a link between this check and that open
// fails the listing.
//
// A root whose path is not valid UTF-8 is refused with INVALID_REQUEST: a
// manifest records its source as JSON text, which cannot carry the path, so
// the listing could never be shown to be of this Filesystem.
func (check rootCheck) CheckFilesystemSource(ctx context.Context, locator string) error {
	root, err := listingread.FilesystemRoot(locator)
	if err != nil {
		return err
	}
	if !utf8.ValidString(root) {
		return notUTF8Root()
	}

	err = check.roots.CheckFilesystemRoot(ctx, locator)
	var refused *apierr.Error
	if errors.As(err, &refused) && refused.Code() == apierr.CodeInvalidPath {
		return err
	}
	return ctx.Err()
}

// notUTF8Root refuses a listing of a Filesystem whose path is not valid
// UTF-8: INVALID_REQUEST of the storage named, when its spelling cannot be recorded.
func notUTF8Root() error {
	const message = "the Filesystem's path is not valid UTF-8, which an inventory cannot record"
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": "storage"})
}
