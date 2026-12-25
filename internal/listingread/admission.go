// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"sync"

	"github.com/varveio/varve/internal/apierr"
)

// admit waits for the admission to admit one read of a saved listing
// (Options.Admit) and returns the context the read runs under and the
// release of the read's turn, which gives it back the first time it is
// called. A wait that ends because ctx ended is the context's error, as
// the caller's end of any read is; an admission that fails while ctx is
// live is an internal failure of the server, with a fixed message that
// names nothing of the listing or of the host's error. Without an
// admission every read is admitted at once under ctx.
func (limits *settings) admit(ctx context.Context) (context.Context, func(), error) {
	if limits == nil || limits.admission == nil {
		return ctx, func() {}, nil
	}
	readCtx, release, err := limits.admission.AdmitRead(ctx)
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, nil, context.Cause(ctx)
	case err != nil:
		// No answer carries the host's error: the host reports it itself.
		return nil, nil, apierr.New(apierr.CodeInternal, "the read of the listing could not be admitted", nil)
	}
	if readCtx == nil {
		readCtx = ctx
	}
	if release == nil {
		return readCtx, func() {}, nil
	}
	return readCtx, sync.OnceFunc(release), nil
}

// admittedCause is err, or readCtx's cause when readCtx ended at the
// server's limit of a read while ctx remained live.
func admittedCause(ctx, readCtx context.Context, err error) error {
	if err != nil && readCtx.Err() != nil && ctx.Err() == nil {
		return context.Cause(readCtx)
	}
	return err
}

// admitted is read, admitted by limits (settings.admit), whose turn it
// gives back when read returns or panics.
func admitted[T any](ctx context.Context, limits *settings, read func(context.Context) (T, error)) (T, error) {
	readCtx, release, err := limits.admit(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	defer release()
	result, err := read(readCtx)
	return result, admittedCause(ctx, readCtx, err)
}

// admittedSource is resolve, admitted as admitted admits a read, which
// returns a source that holds the admission until it is closed: resolve
// is given the admitted context and the release, which the source calls
// once closed. Until resolve returns a source, the turn is given back on
// a failure or a panic.
func admittedSource[T any](ctx context.Context, limits *settings, resolve func(ctx context.Context, release func()) (T, error)) (T, error) {
	readCtx, release, err := limits.admit(ctx)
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
	source, err := resolve(readCtx, release)
	if err != nil {
		return source, admittedCause(ctx, readCtx, err)
	}
	held = true
	return source, nil
}
