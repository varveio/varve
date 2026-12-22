// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import "context"

// paceMarkKey keys, in a read's context, what ReadPaced calls.
type paceMarkKey struct{}

// WithPaceMark returns ctx with mark, which ReadPaced calls for a read
// under it: a server that keeps answers marks with it the answers it does
// not keep.
func WithPaceMark(ctx context.Context, mark func()) context.Context {
	return context.WithValue(ctx, paceMarkKey{}, mark)
}

// ReadPaced says that the answer of the read under ctx depends on how fast
// it read, as a page whose time to size its prefixes ended does, not on
// the request and the record alone. It calls the mark ctx carries
// (WithPaceMark), if any.
func ReadPaced(ctx context.Context) {
	if mark, ok := ctx.Value(paceMarkKey{}).(func()); ok {
		mark()
	}
}

// LiveProgress reports current counts to an in-process caller during a live read.
type LiveProgress struct {
	Phase          string
	Entries, Bytes int64
	APICalls       *int64
}

type liveProgressKey struct{}

// WithLiveProgress installs an optional in-process progress observer.
func WithLiveProgress(ctx context.Context, observe func(LiveProgress)) context.Context {
	return context.WithValue(ctx, liveProgressKey{}, observe)
}

// ReportLiveProgress publishes a progress update to a local observer, if any.
func ReportLiveProgress(ctx context.Context, progress LiveProgress) {
	if observe, ok := ctx.Value(liveProgressKey{}).(func(LiveProgress)); ok {
		observe(progress)
	}
}
