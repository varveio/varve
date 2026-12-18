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
	list, cursor, err := pathList(id, request.Params)
	if err != nil {
		return nil, err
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
		if list.Sort == storage.PathSortPath {
			answer.NextCursor = cursor.next(page.Last.Path)
		} else {
			answer.NextCursor = encodeCursor(pathListCursor{Fingerprint: cursor.fingerprint(), After: page.Last})
		}
	}

	return apiv1.ListPaths200JSONResponse(answer), nil
}

// pathList checks a listPaths request and returns it as the record reads
// it, with what its cursors bind: the storage, the selection and the
// limit. An absent under_path is the root, so nearest_descendants alone gives the
// first registered path on each branch of the whole storage.
func pathList(id extid.StorageID, params apiv1.ListPathsParams) (storage.PathList, listRequest, error) {
	list := storage.PathList{Storage: id, Sort: storage.PathSortPath}
	if params.Sort != nil {
		sort, err := listSortFromWire(*params.Sort)
		if err != nil {
			return storage.PathList{}, listRequest{}, err
		}
		list.Sort = sort
	}
	if params.Direction != nil {
		if !params.Direction.Valid() {
			return storage.PathList{}, listRequest{}, invalidParameter("direction", "direction must be asc or desc")
		}
		list.Descending = *params.Direction == apiv1.DirectionDesc
	}

	if params.UnderPath != nil {
		list.Ancestor = *params.UnderPath
	}
	if !storagepath.Valid(id, list.Ancestor) {
		return storage.PathList{}, listRequest{}, invalidPath(list.Ancestor)
	}
	list.Nearest = params.NearestDescendants != nil && *params.NearestDescendants
	list.IncludeAutomatic = params.IncludeAutomatic != nil && *params.IncludeAutomatic
	limit, err := storagePageLimit(params.Limit)
	if err != nil {
		return storage.PathList{}, listRequest{}, err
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
		return list, cursor, nil
	}

	// A page ends at a valid path at or under the ancestor, and never at
	// the ancestor itself when nearest leaves it out.
	issued := func(path string) bool {
		return storagepath.Valid(id, path) && storage.AtOrUnder(id, list.Ancestor, path) && (!list.Nearest || path != list.Ancestor)
	}
	if list.Sort == storage.PathSortPath {
		after, err := cursor.afterKey(params.Cursor, issued)
		if err != nil {
			return storage.PathList{}, listRequest{}, err
		}
		list.After = &storage.PathPosition{Path: after}
	} else {
		var sorted pathListCursor
		if !decodeCursor(*params.Cursor, &sorted) || sorted.Fingerprint != cursor.fingerprint() ||
			!issued(sorted.After.Path) || !list.ValidPosition(sorted.After) {
			return storage.PathList{}, listRequest{}, invalidCursor()
		}
		list.After = &sorted.After
	}

	return list, cursor, nil
}

type pathListCursor struct {
	Fingerprint string               `json:"f"`
	After       storage.PathPosition `json:"a"`
}

// cursorPathSort keeps the original cursor fingerprint for the default order.
func cursorPathSort(field storage.PathSort) storage.PathSort {
	if field == storage.PathSortPath {
		return ""
	}
	return field
}
