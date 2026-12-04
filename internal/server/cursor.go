// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// listRequest is what a cursor of a list ordered by one key is valid with: the
// operation that issued it, the request's filter, "" for none, and its
// effective limit. A cursor carries their fingerprint, so a cursor of
// another list, filter or limit is refused.
type listRequest struct {
	Operation string `json:"operation"`
	Filter    string `json:"filter"`
	Limit     int    `json:"limit"`
}

// listCursor is where a page of a list ended, its last key, and the
// fingerprint of the request that issued it.
type listCursor struct {
	Fingerprint string `json:"f"`
	After       string `json:"a"`
}

func (request listRequest) fingerprint() string {
	// Marshalling a struct of strings and an int cannot fail.
	data, _ := json.Marshal(request)
	sum := sha256.Sum256(data)

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// after is the slug a cursor of a list keyed by slug ends at, "" without a
// cursor. A cursor that does not decode, that another request issued, or
// that ends at what is not a slug is INVALID_CURSOR.
func (request listRequest) after(cursor *string) (string, error) {
	return request.afterKey(cursor, storage.ValidSlug)
}

// afterKey is the last key a cursor ends at, "" when there is no cursor.
// issued says which keys the list issues; a cursor that does not
// decode, that another request issued, or that ends at a key the list
// never issues is INVALID_CURSOR.
func (request listRequest) afterKey(cursor *string, issued func(string) bool) (string, error) {
	if cursor == nil {
		return "", nil
	}

	var decoded listCursor
	if !decodeCursor(*cursor, &decoded) || decoded.Fingerprint != request.fingerprint() || !issued(decoded.After) {
		return "", invalidCursor()
	}

	return decoded.After, nil
}

// next is the cursor of a page of this request that ends at the key
// after.
func (request listRequest) next(after string) *string {
	return encodeCursor(listCursor{Fingerprint: request.fingerprint(), After: after})
}

func encodeCursor(cursor any) *string {
	data, _ := json.Marshal(cursor)
	encoded := base64.RawURLEncoding.EncodeToString(data)
	return &encoded
}

// decodeCursor reads a cursor the encoder emitted into cursor. It accepts
// only the encoder's own spelling, so a member left out or added, which
// would re-encode differently, refuses the cursor, and so does a line break,
// which the base64 decoder would skip.
func decodeCursor(raw string, cursor any) bool {
	if len(raw) > maxCursorLength {
		return false
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != raw || json.Unmarshal(data, cursor) != nil {
		return false
	}

	again, err := json.Marshal(cursor)
	return err == nil && bytes.Equal(again, data)
}

func invalidCursor() error {
	return apierr.New(apierr.CodeInvalidCursor, "the cursor is not one this request issued", nil)
}
