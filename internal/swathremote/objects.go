// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package swathremote opens swath dataset roots in S3, Cloud Storage and Azure
// Blob Storage as
// SeekParquet's Source, which the swath reader opens, through objfile: the provider's default
// credentials (objfile/remote), varve's bound on requests in flight, and
// pins that hold every opened file to its stored version, across opens and,
// through a snapshot, across restarts.
package swathremote

import (
	"context"
	"errors"
	"io/fs"
	"sync/atomic"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/objfile"
	"github.com/varveio/swath/objfile/remote"
	"github.com/varveio/swath/objfile/spsource"
)

// maxConcurrentReads bounds the requests one ObjectSource has in flight. In
// region a ranged read costs about one round trip almost regardless of size,
// so the reader's concurrent page fetches finish in fewer rounds with more
// permits; 64 stays below the usual 100-stream HTTP/2 limit of one
// connection.
const maxConcurrentReads = 64

// ValidateLocation checks a dataset root URI of a scheme swath reads
// datasets from (objfile.ParseLocation) without configuring credentials or
// contacting the provider. The prefix is literal.
func ValidateLocation(location string) error {
	_, err := objfile.ParseLocation(location)
	return err
}

// ObjectSource is a swath dataset root in S3, Cloud Storage or Azure Blob
// Storage, SeekParquet's Source. Every file it opens is pinned
// (objfile.Pinned): a later open of
// the name, here or in a source restored from its Snapshot, fails with
// objfile.ErrObjectChanged unless it finds the same stored version. Reads
// go through objfile's SeekParquet adapter (spsource), which gives the
// reader one-request manifest reads, part opens at their manifest sizes and
// batched range reads; without it every part costs a metadata request and
// every range its own GET. The reader's Dataset over the source is closed
// before the source.
type ObjectSource struct {
	pinned     *objfile.Pinned
	files      *spsource.Source
	closeStore func() error
	closed     atomic.Bool
}

var _ seekparquet.Source = (*ObjectSource)(nil)

// OpenObjects opens the dataset root location with the provider's default
// credentials. A nil recorded pins each file at its first open; a non-nil
// one, from Snapshot, restores the source sealed to its files, and fails
// with objfile.ErrInvalidSnapshot when it is malformed, of another version
// or of another location. cache, which may be nil, keeps validated bytes of
// the pinned versions it reads (objfile.Cache, keyed by the store's scope,
// the name and the version's identity, so a replaced file is never served
// from it); a caller that reopens the same dataset passes the same cache to
// keep its reads warm.
func OpenObjects(ctx context.Context, location string, recorded []byte, cache *objfile.ByteCache) (*ObjectSource, error) {
	return openObjects(ctx, location, remote.Options{}, recorded, cache)
}

// OpenAnonymousObjects is OpenObjects without credentials, for a dataset in a
// public bucket. Each restores the other's Snapshot.
func OpenAnonymousObjects(ctx context.Context, location string, recorded []byte, cache *objfile.ByteCache) (*ObjectSource, error) {
	return openObjects(ctx, location, remote.Options{Anonymous: true}, recorded, cache)
}

// OpenObjectsFrom is OpenObjects of the dataset root that store opens, a
// caller's own. scope must identify that root: the provider, its endpoint when
// it is not the usual one, the bucket or container, the prefix, and whose
// access reads it where that decides what is read. It keys the bytes kept in
// cache and is recorded in the pins, so two roots given one scope can be served
// each other's bytes, and a root given another scope later refuses the
// Snapshot it gave. It is recorded, so it must hold no credentials.
//
// closeStore, which may be nil, closes store. It is called once: when the
// returned source is closed, or before OpenObjectsFrom returns an error because
// recorded is refused. It is not called when store is nil.
func OpenObjectsFrom(store objfile.Opener, scope string, closeStore func() error, recorded []byte, cache *objfile.ByteCache) (*ObjectSource, error) {
	if store == nil {
		return nil, errors.New("swathremote: opener is required")
	}
	opener := objfile.Limit(objfile.Cache(store, scope, cache), maxConcurrentReads)
	if recorded == nil {
		pinned := objfile.Pin(opener, scope)
		return &ObjectSource{pinned: pinned, files: spsource.New(pinned), closeStore: closeStore}, nil
	}
	pinned, err := objfile.Restore(opener, scope, recorded)
	if err != nil {
		if closeStore != nil {
			return nil, errors.Join(err, closeStore())
		}
		return nil, err
	}
	return &ObjectSource{pinned: pinned, files: spsource.New(pinned), closeStore: closeStore}, nil
}

func openObjects(ctx context.Context, location string, options remote.Options, recorded []byte, cache *objfile.ByteCache) (*ObjectSource, error) {
	store, err := remote.OpenWith(ctx, location, options)
	if err != nil {
		return nil, err
	}
	return OpenObjectsFrom(store, store.Scope(), store.Close, recorded, cache)
}

// Open opens name through the pins; after Close it fails with fs.ErrClosed.
func (source *ObjectSource) Open(ctx context.Context, name string) (seekparquet.SourceFile, error) {
	if source.closed.Load() {
		return nil, fs.ErrClosed
	}
	return source.files.Open(ctx, name)
}

// OpenSized opens name at the size its manifest entry gives, so the first
// read proves the size instead of a metadata request.
func (source *ObjectSource) OpenSized(ctx context.Context, name string, size int64) (seekparquet.SourceFile, error) {
	if source.closed.Load() {
		return nil, fs.ErrClosed
	}
	return source.files.OpenSized(ctx, name, size)
}

// ReadManifest reads the manifest whole, in one request.
func (source *ObjectSource) ReadManifest(ctx context.Context, maxBytes int64) ([]byte, string, error) {
	if source.closed.Load() {
		return nil, "", fs.ErrClosed
	}
	return source.files.ReadManifest(ctx, maxBytes)
}

// Snapshot returns the pins, without credentials, for OpenObjects to
// restore in another process.
func (source *ObjectSource) Snapshot() ([]byte, error) {
	return source.pinned.Snapshot()
}

// Close releases the provider clients; later opens fail. It is idempotent.
func (source *ObjectSource) Close() error {
	if source.closed.Swap(true) {
		return nil
	}
	if source.closeStore == nil {
		return nil
	}
	return source.closeStore()
}
