// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// pathCursor records the last path, its ordering value and the fingerprint
// of the query that issued it. Value is an attribute sort's number or
// string, or a tag sort's string. A path longer than maxCursorPath is
// carried by Anchor, sealed for the query and storage (anchorBinding),
// and Path is then empty.
type pathCursor struct {
	Fingerprint string  `json:"f"`
	StorageID   string  `json:"s"`
	Path        string  `json:"p"`
	Anchor      string  `json:"r,omitempty"`
	Time        *string `json:"t"`
	Number      *int64  `json:"n"`
	Value       any     `json:"v,omitempty"`
	// Now is the instant the first page's query read as now.
	Now *string `json:"now,omitempty"`
}

// timeSorts are the sorts whose value is a time.
var timeSorts = map[storage.PathQuerySortField]bool{
	storage.PathQuerySortRegisteredAt: true,
	storage.PathQuerySortObservedAt:   true,
	storage.PathQuerySortModifiedAt:   true,
}

func (query pathQuery) nextCursor(storageID, path string, key storage.PathQuerySortKey, registration storage.RegistrationKey) *string {
	cursor := pathCursor{Fingerprint: query.fingerprint, StorageID: storageID, Path: path, Number: key.Number, Value: key.Value}
	if anchor := anchorOf(path, registration); anchor != nil {
		cursor.Path, cursor.Anchor = "", query.anchors.seal(*anchor, anchorBinding(query.fingerprint, storageID))
	}
	if key.Time != nil {
		cursor.Time = instantText(*key.Time)
	}
	if query.readsNow {
		cursor.Now = instantText(query.now)
	}

	return encodeCursor(cursor)
}

// anchorBinding is what a queryPaths cursor's anchor is sealed for: the
// query's fingerprint and the storage of its last path.
func anchorBinding(fingerprint, storageID string) string {
	return fingerprint + " " + storageID
}

func instantText(at time.Time) *string {
	stamp := timestamp(at)
	text, _ := stamp.MarshalText()
	value := string(text)

	return &value
}

// decodePathCursor reads a queryPaths cursor, nil for none, with the
// instant its first page read as now, or now when it carries none. A
// cursor that cannot be read, or whose now is no instant, is refused with
// INVALID_CURSOR.
func decodePathCursor(raw *string, now time.Time) (*pathCursor, time.Time, error) {
	if raw == nil {
		return nil, now, nil
	}
	var cursor pathCursor
	if !decodeCursor(*raw, &cursor) {
		return nil, now, invalidCursor()
	}
	if cursor.Now == nil {
		return &cursor, now, nil
	}
	at, err := time.Parse(time.RFC3339Nano, *cursor.Now)
	if err != nil {
		return nil, now, invalidCursor()
	}

	return &cursor, at, nil
}

// readCursor reads a cursor this query issued, and refuses any other with
// INVALID_CURSOR: one of another request, or one that carries a now when
// the query reads none, or none when it reads one. A cursor's anchor is
// kept for anchorPath to read.
func (query *pathQuery) readCursor(cursor pathCursor) error {
	if cursor.Fingerprint != query.fingerprint || (cursor.Now != nil) != query.readsNow {
		return invalidCursor()
	}
	id, err := extid.ParseStorageID(cursor.StorageID)
	if err != nil || !storagepath.Valid(id, cursor.Path) {
		return invalidCursor()
	}
	if cursor.Anchor != "" {
		anchor, opened := query.anchors.open(cursor.Anchor, anchorBinding(query.fingerprint, cursor.StorageID))
		if !opened || cursor.Path != "" {
			return invalidCursor()
		}
		query.anchor = &anchor
	}

	field := query.request.SortField
	var key storage.PathQuerySortKey
	switch {
	case field == storage.PathQuerySortAttribute || field == storage.PathQuerySortTag:
		// An attribute's value may be a number; a tag's is text.
		switch cursor.Value.(type) {
		case nil, string:
		case float64:
			if field == storage.PathQuerySortTag {
				return invalidCursor()
			}
		default:
			return invalidCursor()
		}
		if cursor.Time != nil || cursor.Number != nil {
			return invalidCursor()
		}
		key.Value = cursor.Value
	case cursor.Value != nil:
		return invalidCursor()
	case cursor.Time != nil && cursor.Number != nil:
		return invalidCursor()
	case cursor.Time != nil:
		at, err := time.Parse(time.RFC3339Nano, *cursor.Time)
		if err != nil || !timeSorts[field] {
			return invalidCursor()
		}
		key.Time = &at
	case cursor.Number != nil:
		if timeSorts[field] || field == storage.PathQuerySortPath {
			return invalidCursor()
		}
		key.Number = cursor.Number
	}

	query.request.AfterStorage = &id
	query.request.AfterPath = cursor.Path
	query.request.AfterKey = key
	return nil
}

// anchorPath reads the path of the cursor's anchor from store, when it
// carries one, as the path the page continues after. A registration the
// query's scope cannot hold, by its storages, path, ancestor or automatic
// registrations, is INVALID_CURSOR, as one that is gone is: the seal
// already binds the cursor to the query, and this keeps a cursor from
// telling of any registration the query could not list. The members of
// the filter that a write can change, the path's tags and figures, are
// left to the seek, as for any cursor.
func (query *pathQuery) anchorPath(ctx context.Context, store Store) error {
	if query.anchor == nil {
		return nil
	}
	id := *query.request.AfterStorage
	path, method, err := query.anchor.path(ctx, store, id)
	if err != nil {
		return err
	}
	filter := query.request.Filter
	switch {
	case filter.MatchNoStorage,
		len(filter.StorageIDs) > 0 && !slices.Contains(filter.StorageIDs, id),
		filter.Path != nil && path != *filter.Path,
		filter.Ancestor != nil && (!storage.AtOrUnder(id, *filter.Ancestor, path) || (filter.StrictlyUnder && path == *filter.Ancestor)),
		filter.LeaveOutAutomatic && method.Automatic():
		return invalidCursor()
	}
	query.request.AfterPath = path

	return nil
}

// tagListCursor is where a page of tag keys or values ended: the last
// item, and the fingerprint of the request that issued it.
type tagListCursor struct {
	Fingerprint string `json:"f"`
	After       string `json:"a"`
}

// tagListQuery checks a listTagKeys or listTagValues request, key "" for
// the keys, and returns it as the record reads it with the fingerprint
// its cursors carry. The effective basis of a key's values is part of the
// fingerprint, so a cursor continues only the basis that issued it.
func tagListQuery(key string, basis apiv1.ListTagValuesParamsBasis, includeVarve *bool, limit *int, cursor *string) (storage.TagListQuery, string, error) {
	query := storage.TagListQuery{LeaveOutOwn: includeVarve == nil || !*includeVarve}
	page, err := pageLimit("limit", limit)
	if err != nil {
		return storage.TagListQuery{}, "", err
	}
	query.Limit = page

	effective := basis == apiv1.ListTagValuesParamsBasisEffective
	data, _ := json.Marshal(struct {
		Key          string `json:"key"`
		IncludeVarve bool   `json:"include_varve"`
		Limit        int    `json:"limit"`
		Effective    bool   `json:"effective,omitempty"`
	}{key, !query.LeaveOutOwn, query.Limit, effective})
	sum := sha256.Sum256(data)
	fingerprint := base64.RawURLEncoding.EncodeToString(sum[:])
	if cursor != nil {
		var decoded tagListCursor
		if !decodeCursor(*cursor, &decoded) || decoded.Fingerprint != fingerprint || decoded.After == "" {
			return storage.TagListQuery{}, "", invalidCursor()
		}
		query.After = &decoded.After
	}

	return query, fingerprint, nil
}

func nextTagListCursor(fingerprint, after string) *string {
	return encodeCursor(tagListCursor{Fingerprint: fingerprint, After: after})
}

// maxCursorLength is the longest cursor the encoder can emit. Every path
// and tag value the record holds arrived in a request body, so none is
// longer than maxBodyBytes; JSON escapes a byte to at most six characters,
// and the other members take less than cursorMembersLength.
var maxCursorLength = base64.RawURLEncoding.EncodedLen(6*maxBodyBytes + cursorMembersLength)

const cursorMembersLength = 256
