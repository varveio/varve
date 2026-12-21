// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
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
	// Marshaling a struct of strings and an int cannot fail.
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

// maxCursorPath is the longest path a cursor carries itself. A longer one,
// which may be nearly as long as a request body, is carried by its
// registration's key and digest (pathAnchor), so that every path cursor
// can be sent back in a body or a query string.
const maxCursorPath = 1024

// pathAnchor names the last path of a page by its registration's key and
// the digest of the path, in place of the path. The key finds the path;
// the digest makes the cursor continue after that exact path and nothing
// else. A cursor carries it sealed (anchorSealer), so that neither member
// can be read, and only the server that issued it can make one, for the
// request it was issued for.
type pathAnchor struct {
	Key    storage.RegistrationKey `json:"k"`
	Digest string                  `json:"d"`
}

// errNoLastRegistration is a page that has more without the key of its
// last registration, which the store must give (Store.RegistrationPath).
var errNoLastRegistration = errors.New("the store gave no registration key for the last path of a page that has more")

// anchorOf is the anchor a cursor ending at path carries in its place, nil
// when the path is short enough to carry itself.
func anchorOf(path string, key storage.RegistrationKey) *pathAnchor {
	if len(path) <= maxCursorPath {
		return nil
	}

	return &pathAnchor{Key: key, Digest: pathDigest(path)}
}

func pathDigest(path string) string {
	sum := sha256.Sum256([]byte(path))

	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// path reads the path anchor names in storage id from store, with how it
// was registered. A registration that is gone when the cursor is sent
// back, or whose path is not the one the cursor was issued at, is
// INVALID_CURSOR: the query starts again.
func (anchor pathAnchor) path(ctx context.Context, store Store, id extid.StorageID) (string, storage.RegistrationMethod, error) {
	path, method, err := store.RegistrationPath(ctx, id, anchor.Key)
	if errors.Is(err, storage.ErrPathRecordNotFound) || errors.Is(err, storage.ErrStorageNotFound) {
		return "", "", invalidCursor()
	}
	if err != nil {
		return "", "", domainErrorWithContext(ctx, err, "")
	}
	if len(path) <= maxCursorPath || pathDigest(path) != anchor.Digest {
		return "", "", invalidCursor()
	}

	return path, method, nil
}

// anchorKeyLabel derives the key that seals anchors from the cursor key,
// so that the cursor key is used raw for nothing.
const anchorKeyLabel = "varve path cursor anchor v1"

// anchorSealer encrypts and authenticates a cursor's anchor with
// AES-256-GCM, under a key derived from the handler's cursor key
// (Backend.CursorKey) with HKDF-SHA256, and a random nonce. The
// additional data is the binding of the request the cursor was issued
// for, so the anchor opens only with that request.
type anchorSealer struct {
	aead cipher.AEAD
}

func newAnchorSealer(cursorKey []byte) anchorSealer {
	key, err := hkdf.Key(sha256.New, cursorKey, nil, anchorKeyLabel, 32)
	if err != nil {
		panic(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return anchorSealer{aead: aead}
}

// seal is anchor encrypted for the request binding names: the nonce, then
// the ciphertext and its tag, in base64url.
func (sealer anchorSealer) seal(anchor pathAnchor, binding string) string {
	data, _ := json.Marshal(anchor)
	nonce := make([]byte, sealer.aead.NonceSize())
	rand.Read(nonce)
	return base64.RawURLEncoding.EncodeToString(sealer.aead.Seal(nonce, nonce, data, []byte(binding)))
}

// open is the anchor seal sealed for binding, false when it is not one:
// not the encoder's spelling, sealed under another key or for another
// request, or changed since.
func (sealer anchorSealer) open(sealed, binding string) (pathAnchor, bool) {
	data, err := base64.RawURLEncoding.DecodeString(sealed)
	size := sealer.aead.NonceSize()
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != sealed || len(data) < size+sealer.aead.Overhead() {
		return pathAnchor{}, false
	}
	plain, err := sealer.aead.Open(nil, data[:size], data[size:], []byte(binding))
	var anchor pathAnchor
	if err != nil || json.Unmarshal(plain, &anchor) != nil {
		return pathAnchor{}, false
	}
	again, err := json.Marshal(anchor)
	return anchor, err == nil && bytes.Equal(again, plain)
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
