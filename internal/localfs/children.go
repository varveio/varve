// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// ListFilesystemChildren lists one directory through Swath over the root
// held by the caller. It returns entries in key byte order and preserves
// non-UTF-8 names as key bytes. It follows no symbolic link, enters no
// other device, reads no contents and persists nothing. A directory on
// another device than the root is not navigable (nested_mount). The cursor
// is the source's page token. Total is exact when a first page ends the
// directory. Cancellation is reported through ctx.
func (source *Source) ListFilesystemChildren(ctx context.Context, root *os.File, request storage.FilesystemContentsRequest) (storage.FilesystemContentsResult, error) {
	if request.Limit < 1 {
		return storage.FilesystemContentsResult{}, errors.New("localfs: invalid children request")
	}
	if request.Cursor != nil && *request.Cursor == "" {
		return storage.FilesystemContentsResult{}, invalidCursor()
	}
	if err := validateCanonicalPath(request.Scope); err != nil {
		return storage.FilesystemContentsResult{}, err
	}

	facts, err := swathlocal.ReadRootFacts(ctx, root)
	if err != nil {
		return storage.FilesystemContentsResult{}, err
	}
	rootDevice := facts.Device

	lister, err := swathsource.Open(ctx, swathsource.Request{Root: root})
	if err != nil {
		return storage.FilesystemContentsResult{}, childrenError(ctx, err)
	}
	defer func() { _ = lister.Close() }()

	pageRequest := listing.PageRequest{Prefix: []byte(directoryKey(request.Scope)), Limit: request.Limit}
	if request.Cursor != nil {
		pageRequest.Token = *request.Cursor
	}

	page, err := lister.Page(ctx, pageRequest)
	if err != nil {
		// A file ancestor can make the requested path appear absent.
		if (errors.Is(err, listing.ErrNotDirectory) || errors.Is(err, listing.ErrNotFound)) &&
			ctx.Err() == nil && rootDevice != nil && request.Scope != "" {
			blocked, missing := inspectListingPath(ctx, root, request.Scope, *rootDevice)
			switch {
			case missing:
				return storage.FilesystemContentsResult{}, apierr.New(apierr.CodeInvalidPath, ListingMissingPathMessage, nil)
			case blocked == request.Scope:
				return storage.FilesystemContentsResult{}, storage.NotAFolder()
			case blocked != "":
				return storage.FilesystemContentsResult{}, apierr.New(apierr.CodeNotAContainer,
					listingFileAncestorMessage+strconv.Quote(blocked), nil)
			}
		}
		return storage.FilesystemContentsResult{}, childrenError(ctx, err)
	}

	return childrenResult(page, rootDevice, request.Cursor == nil), nil
}

const listingFileAncestorMessage = "selected path is below a file at "

// ListingMissingPathMessage reports absence verified by a live listing
// on the held Filesystem root. Older listings can report apparent absence
// when a file blocks the path.
const ListingMissingPathMessage = "selected path is missing from the Filesystem"

// ListingFileAncestor recovers a verified blocking ancestor from a live
// listing diagnostic. It accepts only a strict component prefix of the
// requested path. Older endpoints may return an error with no such hint.
func ListingFileAncestor(path, message string) string {
	quoted, ok := strings.CutPrefix(message, listingFileAncestorMessage)
	if !ok {
		return ""
	}
	blocked, err := strconv.Unquote(quoted)
	if err != nil || blocked == "" || !strings.HasPrefix(path, blocked+"/") {
		return ""
	}
	return blocked
}

// inspectListingPath identifies the first regular file or confirms absence
// along path. It stays on the held root's device and follows no links.
// An unresolved path returns an empty component and false.
func inspectListingPath(ctx context.Context, root *os.File, path string, device uint64) (blocked string, missing bool) {
	names := strings.Split(path, "/")
	var folder directory = root
	defer func() {
		if folder != directory(root) {
			folder.Close()
		}
	}()

	for i, name := range names {
		if ctx.Err() != nil {
			return "", false
		}
		info, err := (liveLook{}).statAt(folder, name)
		if err != nil || info.Device != device {
			return "", ctx.Err() == nil && errors.Is(err, os.ErrNotExist)
		}
		if info.Mode == modeRegular {
			return strings.Join(names[:i+1], "/"), false
		}
		if info.Mode != modeDirectory || i == len(names)-1 {
			return "", false
		}

		next, err := openOnDevice(liveLook{}, folder, name, device)
		if err != nil {
			return "", false
		}
		if folder != directory(root) {
			folder.Close()
		}
		folder = next
	}

	return "", false
}

// openFilesystemRoot opens the root of the Filesystem locator names, one
// component at a time from "/" and following no symbolic link. A root that
// opens but cannot be stat'ed fails as unavailable.
func (source *Source) openFilesystemRoot(ctx context.Context, locator string) (*os.File, error) {
	rootPath, err := locatorPath(locator)
	if err != nil {
		return nil, err
	}

	opened, err := source.ops.openRoot(ctx, rootPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, classifyRootError(err)
	}
	// Every directory nativeOperations opens is an *os.File.
	root, ok := opened.(*os.File)
	if !ok {
		opened.Close()
		return nil, errors.New("localfs: filesystem root is not an open file")
	}
	if _, err := source.ops.stat(root); err != nil {
		root.Close()
		return nil, apierr.Wrap(apierr.CodeUnavailable, "inspect filesystem root", nil, err)
	}

	return root, nil
}

// CheckFilesystemRoot opens the root of the Filesystem locator names as a
// live listing and a refresh open it, one component at a time and following
// no symbolic link, and closes it. Its error is theirs: INVALID_PATH for a
// root that is, or is reached through, a symbolic link.
func (source *Source) CheckFilesystemRoot(ctx context.Context, locator string) error {
	root, err := source.openFilesystemRoot(ctx, locator)
	if err != nil {
		return err
	}
	return root.Close()
}

// childrenResult is a live page as a contents page.
func childrenResult(page listing.Page, rootDevice *uint64, first bool) storage.FilesystemContentsResult {
	result := storage.FilesystemContentsResult{Items: make([]storage.FilesystemEntry, 0, len(page.Entries)), ObservedAt: time.Now().UTC()}
	if page.Evidence.Finished != nil {
		result.ObservedAt = page.Evidence.Finished.UTC()
	}

	for _, entry := range page.Entries {
		result.Items = append(result.Items, liveEntry(entry, rootDevice))
	}
	switch {
	case page.Next != "":
		next := page.Next
		result.NextCursor = &next
	case first:
		total := int64(len(result.Items))
		result.Total = &total
	}
	return result
}

// liveEntry is a live entry as a contents row: its size is its space on
// disk, and a directory has an issue if it is on another device or if
// either its device or the root device is unknown.
func liveEntry(entry listing.Entry, rootDevice *uint64) storage.FilesystemEntry {
	row := storage.FilesystemEntry{Key: entry.Key, Kind: entry.Kind.String(), Size: entry.AllocatedBytes, Length: entry.Size, LastModified: entry.LastModified}
	var issue storage.EntryIssue
	switch {
	case entry.Kind == listing.KindUnknown:
		issue = storage.EntryIssueError
	case entry.Kind != listing.KindDir:
		return row
	case rootDevice == nil || entry.Device == nil:
		issue = storage.EntryIssueError
	case *entry.Device != *rootDevice:
		issue = storage.EntryIssueNestedMount
	default:
		return row
	}

	row.Issue = &issue
	return row
}

// childrenError maps a failed live page: the caller's cancellation, a
// cursor of another directory, a path that is not there, one that is no
// directory or lies past a symbolic link, one on another device, one the
// process may not open, else unavailable. It keeps no cause: swath's
// messages name the prefix.
func childrenError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	switch {
	case errors.Is(err, listing.ErrInvalidToken):
		return invalidCursor()
	case errors.Is(err, listing.ErrNotFound):
		return apierr.New(apierr.CodeInvalidPath, "selected path does not exist", nil)
	case errors.Is(err, listing.ErrNotDirectory):
		return apierr.New(apierr.CodeNotAContainer, "selected path is not a container", nil)
	case errors.Is(err, listing.ErrOtherDevice):
		return apierr.New(apierr.CodeNoMeaningfulResult, "selected path crosses a nested mount", nil)
	case errors.Is(err, listing.ErrAuth):
		return apierr.New(apierr.CodeInvalidPath, "selected path is inaccessible", nil)
	}
	return apierr.New(apierr.CodeUnavailable, "read selected directory", nil)
}

func invalidCursor() error {
	return apierr.New(apierr.CodeInvalidCursor, "invalid children cursor", nil)
}

// directoryKey is the key of the directory a Filesystem path names: "" for
// the root.
func directoryKey(path string) string {
	if path == "" {
		return ""
	}
	return path + "/"
}
