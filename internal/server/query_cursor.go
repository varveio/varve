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
// of the query that issued it. For search ordering, an empty slug represents
// a storage without a slug.
type pathCursor struct {
	Fingerprint string  `json:"f"`
	StorageID   string  `json:"s"`
	Path        string  `json:"p"`
	Time        *string `json:"t"`
	Number      *int64  `json:"n"`
	Slug        *string `json:"slug,omitempty"`
}

// timeSorts are the sorts whose value is a time.
var timeSorts = map[storage.PathQuerySortField]bool{
	storage.PathQuerySortRegisteredAt: true,
	storage.PathQuerySortObservedAt:   true,
	storage.PathQuerySortModifiedAt:   true,
}

func (query pathQuery) nextCursor(storageID, path string, key storage.PathQuerySortKey) *string {
	cursor := pathCursor{Fingerprint: query.fingerprint, StorageID: storageID, Path: path, Number: key.Number, Slug: key.Slug}
	if key.Time != nil {
		stamp := timestamp(*key.Time)
		text, _ := stamp.MarshalText()
		value := string(text)
		cursor.Time = &value
	}

	return encodeCursor(cursor)
}

// readCursor reads a cursor this query issued, and refuses any other with
// INVALID_CURSOR.
func (query *pathQuery) readCursor(raw string) error {
	var cursor pathCursor
	if !decodeCursor(raw, &cursor) || cursor.Fingerprint != query.fingerprint {
		return invalidCursor()
	}
	id, err := extid.ParseStorageID(cursor.StorageID)
	if err != nil || !storagepath.Valid(id, cursor.Path) {
		return invalidCursor()
	}

	field := query.request.SortField
	var key storage.PathQuerySortKey
	switch {
	case field == storage.PathQuerySortStorageSlug:
		if cursor.Slug == nil || cursor.Time != nil || cursor.Number != nil {
			return invalidCursor()
		}
		key.Slug = cursor.Slug
	case cursor.Slug != nil || (cursor.Time != nil && cursor.Number != nil):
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
