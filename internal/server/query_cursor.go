// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// pathCursor records the last path, its ordering value and the fingerprint
// of the query that issued it. Value is an attribute sort's number or
// string, or a tag sort's string.
type pathCursor struct {
	Fingerprint string  `json:"f"`
	StorageID   string  `json:"s"`
	Path        string  `json:"p"`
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

func (query pathQuery) nextCursor(storageID, path string, key storage.PathQuerySortKey) *string {
	cursor := pathCursor{Fingerprint: query.fingerprint, StorageID: storageID, Path: path, Number: key.Number, Value: key.Value}
	if key.Time != nil {
		cursor.Time = instantText(*key.Time)
	}
	if query.readsNow {
		cursor.Now = instantText(query.now)
	}

	return encodeCursor(cursor)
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
// the query reads none, or none when it reads one.
func (query *pathQuery) readCursor(cursor pathCursor) error {
	if cursor.Fingerprint != query.fingerprint || (cursor.Now != nil) != query.readsNow {
		return invalidCursor()
	}
	id, err := extid.ParseStorageID(cursor.StorageID)
	if err != nil || !storagepath.Valid(id, cursor.Path) {
		return invalidCursor()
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
