// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// LookForFile looks for one regular file on the Filesystem, from its root down,
// a level at a time (storage.FileLooker). It ends at the first file, at the
// entry or time limit, or once it has read everything. It follows no symbolic
// link, enters no other device, and passes over the folders that systems keep at
// the top of a disk (housekeeping).
func (bound *BoundSource) LookForFile(ctx context.Context, limits observation.Limits) (storage.FileLook, error) {
	lookCtx := ctx
	if limits.MaxDuration > 0 {
		var cancel context.CancelFunc
		lookCtx, cancel = context.WithTimeoutCause(ctx, limits.MaxDuration, errBudgetReached)
		defer cancel()
	}

	look, err := bound.lookForFile(lookCtx, limits.MaxEntries)
	switch {
	case ctx.Err() != nil:
		return storage.FileLook{}, ctx.Err()
	case err != nil && lookCtx.Err() != nil:
		look.Stopped = true
		return look, nil
	}
	return look, err
}

func (bound *BoundSource) lookForFile(ctx context.Context, most int64) (storage.FileLook, error) {
	var look storage.FileLook
	root, err := bound.openRoot(ctx)
	if err != nil {
		return look, err
	}
	defer root.Close()
	if err := bound.checkRoot(ctx, root); err != nil {
		return look, err
	}
	facts, err := swathlocal.ReadRootFacts(ctx, root)
	if err != nil {
		return look, err
	}
	lister, err := swathsource.Open(ctx, swathsource.Request{Root: root})
	if err != nil {
		return look, err
	}
	defer func() { _ = lister.Close() }()

	const pageEntries = 1000
	left := most
	for folders := []string{""}; len(folders) > 0; folders = folders[1:] {
		folder := folders[0]
		for request := (listing.PageRequest{Prefix: []byte(folder), Limit: pageEntries}); ; {
			page, err := lister.Page(ctx, request)
			if ctx.Err() != nil {
				return look, ctx.Err()
			}
			if err != nil {
				if !gone(err) {
					look.NoteUnread(strings.TrimSuffix(folder, "/"))
				}
				break
			}
			for _, entry := range page.Entries {
				key := string(entry.Key)
				if entry.Kind == listing.KindDir && housekeeping(strings.TrimSuffix(key, "/")) {
					continue
				}
				if most > 0 && left == 0 {
					look.Stopped = true
					return look, nil
				}
				left--
				if usersFile(entry) {
					look.Found = true
					return look, nil
				}
				switch entry.Kind {
				case listing.KindUnknown:
					look.NoteUnread(strings.TrimSuffix(key, "/"))
				case listing.KindDir:
					switch {
					case entry.Device == nil || facts.Device == nil:
						look.NoteUnread(strings.TrimSuffix(key, "/"))
					case sameDevice(entry.Device, facts.Device):
						folders = append(folders, key)
					}
				}
			}
			if page.Next == "" {
				break
			}
			request.Token = page.Next
		}
	}
	return look, nil
}

// errFileFound ends the walk of ListsUsersFile at the first file.
var errFileFound = errors.New("localfs: a file of the user's was found")

// ListsUsersFile reports whether the listing of a whole Filesystem that lister
// reads holds a file that LookForFile looks for on the disk itself (usersFile).
// It reads the listing in key order up to the first.
func ListsUsersFile(ctx context.Context, lister swathsource.Lister) (bool, error) {
	_, err := lister.Walk(ctx, listing.WalkRequest{Workers: 1}, func(batch listing.WalkBatch) error {
		if slices.ContainsFunc(batch.Entries, usersFile) {
			return errFileFound
		}
		return nil
	})
	if errors.Is(err, errFileFound) {
		return true, nil
	}
	return false, err
}

// usersFile reports whether entry, of a disk or of a listing of a whole one, is
// a regular file that is not in a folder systems keep at the top of a disk
// (housekeeping): one that says the disk is not empty.
func usersFile(entry listing.Entry) bool {
	if entry.Kind != listing.KindFile {
		return false
	}
	top, _, inFolder := strings.Cut(string(entry.Key), "/")
	return !inFolder || !housekeeping(top)
}

// gone reports that a folder met before is no folder of this disk any more, so
// that it holds no file of it.
func gone(err error) bool {
	return errors.Is(err, listing.ErrNotFound) || errors.Is(err, listing.ErrNotDirectory) || errors.Is(err, listing.ErrOtherDevice)
}

// housekeeping reports whether name is of a folder that a system makes by itself at
// the top of a disk, so that a disk nobody put a file on can have it: when the
// disk is formatted (lost+found, of ext2, ext3 and ext4), mounted or indexed
// (Windows and macOS), or when a file is deleted (the trash folders). A file of
// the same name, and such a folder elsewhere, is the user's.
func housekeeping(name string) bool {
	switch name {
	case "lost+found",
		".fseventsd", ".Spotlight-V100", ".DocumentRevisions-V100", ".TemporaryItems", ".Trashes":
		return true
	}
	if strings.EqualFold(name, "System Volume Information") || strings.EqualFold(name, "$RECYCLE.BIN") {
		return true
	}
	user, trash := strings.CutPrefix(name, ".Trash-")
	return trash && user != "" && strings.Trim(user, "0123456789") == ""
}

var _ storage.FileLooker = (*BoundSource)(nil)
