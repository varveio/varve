// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"sync"

	"github.com/varveio/varve/internal/apierr"
)

// admit waits for the hook to admit one read of a saved listing
// (Options.Admit) and returns the release of the read's turn, which gives
// it back the first time it is called. A wait that ends because ctx ended
// is the context's error, as the caller's end of any read is; a hook that
// fails while ctx is live is an internal failure of the server, with a fixed
// message that names nothing of the listing or of the hook's error. Without
// a hook every read is admitted at once.
func (limits *settings) admit(ctx context.Context) (func(), error) {
	if limits == nil || limits.admission == nil {
		return func() {}, nil
	}
	release, err := limits.admission(ctx)
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, context.Cause(ctx)
	case err != nil:
		// No answer carries the hook's error: the hook reports it itself.
		return nil, apierr.New(apierr.CodeInternal, "the read of the listing could not be admitted", nil)
	case release == nil:
		return func() {}, nil
	}
	return sync.OnceFunc(release), nil
}

// admitted is read, admitted by limits (settings.admit), whose turn it
// gives back when read returns or panics.
func admitted[T any](ctx context.Context, limits *settings, read func() (T, error)) (T, error) {
	release, err := limits.admit(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	defer release()
	return read()
}

// admittedSource is resolve, admitted as admitted admits a read, which
// returns a source that holds the admission until it is closed: resolve
// is given the release, which the source calls once closed. Until resolve
// returns a source, the turn is given back on a failure or a panic.
func admittedSource[T any](ctx context.Context, limits *settings, resolve func(release func()) (T, error)) (T, error) {
	release, err := limits.admit(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	held := false
	defer func() {
		if !held {
			release()
		}
	}()
	source, err := resolve(release)
	if err != nil {
		return source, err
	}
	held = true
	return source, nil
}
