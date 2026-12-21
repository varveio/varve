// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// ListPaths answers one page of the registered paths of one storage in the
// requested order, read from the record alone in one snapshot. Varve's
// own paths are listed as any other: the operation names its storage.
func (ops *operations) ListPaths(ctx context.Context, request apiv1.ListPathsRequestObject) (apiv1.ListPathsResponseObject, error) {
	if ops.backend.Store == nil {
		return nil, errNotImplemented
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	list, cursor, anchor, err := pathList(id, request.Params, ops.anchors)
	if err != nil {
		return nil, err
	}
	if anchor != nil {
		// A registration the list cannot hold is refused as one that is
		// gone, so that a cursor tells of no registration the list could
		// not list.
		path, method, err := anchor.path(ctx, ops.backend.Store, id)
		if err != nil {
			return nil, err
		}
		if !issuedPath(id, list, path) || (!list.IncludeAutomatic && method.Automatic()) {
			return nil, invalidCursor()
		}
		list.After.Path = path
	}

	page, err := ops.backend.Store.ListPaths(ctx, list)
	if err != nil {
		return nil, domainError(err, request.Storage)
	}

	answer := apiv1.PathPage{Items: make([]apiv1.Path, len(page.Records)), Total: page.Total}
	for index, record := range page.Records {
		answer.Items[index], err = pathFromRecord(record, tagsAbove(id, record.Path, page.Tags))
		if err != nil {
			return nil, err
		}
	}
	if page.HasMore {
		if page.LastRegistration == 0 {
			return nil, errNoLastRegistration
		}
		last := pathListCursor{Fingerprint: cursor.fingerprint(), After: page.Last}
		anchor := anchorOf(page.Last.Path, page.LastRegistration)
		switch {
		case anchor != nil:
			last.After.Path, last.Anchor = "", ops.anchors.seal(*anchor, last.Fingerprint)
			answer.NextCursor = encodeCursor(last)
		case list.Sort == storage.PathSortPath:
			answer.NextCursor = cursor.next(page.Last.Path)
		default:
			answer.NextCursor = encodeCursor(last)
		}
	}

	return apiv1.ListPaths200JSONResponse(answer), nil
}

// pathList checks a listPaths request and returns it as the record reads
// it, with what its cursors bind: the storage, the selection and the
// limit. An absent under_path is the root, so nearest_descendants alone gives the
// first registered path on each branch of the whole storage. A cursor
// that carries its path by an anchor is returned with it, for the caller
// to read the path and check it with issuedPath; anchors opens it.
func pathList(id extid.StorageID, params apiv1.ListPathsParams, anchors anchorSealer) (storage.PathList, listRequest, *pathAnchor, error) {
	list := storage.PathList{Storage: id, Sort: storage.PathSortPath}
	if params.Sort != nil {
		sort, err := listSortFromWire(*params.Sort)
		if err != nil {
			return storage.PathList{}, listRequest{}, nil, err
		}
		list.Sort = sort
	}
	if params.Direction != nil {
		if !params.Direction.Valid() {
			return storage.PathList{}, listRequest{}, nil, invalidParameter("direction", "direction must be asc or desc")
		}
		list.Descending = *params.Direction == apiv1.DirectionDesc
	}

	if params.UnderPath != nil {
		list.Ancestor = *params.UnderPath
	}
	if !storagepath.Valid(id, list.Ancestor) {
		return storage.PathList{}, listRequest{}, nil, invalidPath(list.Ancestor)
	}
	list.Nearest = params.NearestDescendants != nil && *params.NearestDescendants
	list.IncludeAutomatic = params.IncludeAutomatic != nil && *params.IncludeAutomatic
	limit, err := storagePageLimit(params.Limit)
	if err != nil {
		return storage.PathList{}, listRequest{}, nil, err
	}
	list.Limit = limit

	// Marshaling a struct of strings and bools cannot fail.
	filter, _ := json.Marshal(struct {
		Storage    string           `json:"storage"`
		Ancestor   string           `json:"under_path"`
		Nearest    bool             `json:"nearest"`
		Sort       storage.PathSort `json:"sort,omitempty"`
		Descending bool             `json:"descending,omitempty"`
		Automatic  bool             `json:"include_automatic,omitempty"`
	}{id.String(), list.Ancestor, list.Nearest, cursorPathSort(list.Sort), list.Descending, list.IncludeAutomatic})
	cursor := listRequest{Operation: "listPaths", Filter: string(filter), Limit: limit}

	if params.Cursor == nil {
		return list, cursor, nil, nil
	}

	// A cursor of the path order carries the path as any list's key,
	// unless it carries an anchor, sealed for the list's fingerprint.
	var sorted pathListCursor
	decoded := decodeCursor(*params.Cursor, &sorted)
	if list.Sort == storage.PathSortPath && (!decoded || sorted.Anchor == "") {
		after, err := cursor.afterKey(params.Cursor, func(path string) bool { return issuedPath(id, list, path) })
		if err != nil {
			return storage.PathList{}, listRequest{}, nil, err
		}
		list.After = &storage.PathPosition{Path: after}
		return list, cursor, nil, nil
	}

	if !decoded || sorted.Fingerprint != cursor.fingerprint() || !list.ValidPosition(sorted.After) {
		return storage.PathList{}, listRequest{}, nil, invalidCursor()
	}
	list.After = &sorted.After
	if sorted.Anchor == "" {
		if !issuedPath(id, list, sorted.After.Path) {
			return storage.PathList{}, listRequest{}, nil, invalidCursor()
		}
		return list, cursor, nil, nil
	}
	anchor, opened := anchors.open(sorted.Anchor, sorted.Fingerprint)
	if !opened || sorted.After.Path != "" {
		return storage.PathList{}, listRequest{}, nil, invalidCursor()
	}

	return list, cursor, &anchor, nil
}

// issuedPath reports whether a page of list can end at path: a valid path
// at or under the ancestor, and never the ancestor itself when nearest
// leaves it out.
func issuedPath(id extid.StorageID, list storage.PathList, path string) bool {
	return storagepath.Valid(id, path) && storage.AtOrUnder(id, list.Ancestor, path) && (!list.Nearest || path != list.Ancestor)
}

// pathListCursor is where a page of listPaths in an order other than the
// path's ended, or a page in any order whose last path is carried by
// Anchor, sealed for Fingerprint, After.Path then being empty.
type pathListCursor struct {
	Fingerprint string               `json:"f"`
	After       storage.PathPosition `json:"a"`
	Anchor      string               `json:"r,omitempty"`
}

// cursorPathSort keeps the original cursor fingerprint for the default order.
func cursorPathSort(field storage.PathSort) storage.PathSort {
	if field == storage.PathSortPath {
		return ""
	}
	return field
}
