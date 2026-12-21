// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apierr

import "errors"

// recordFailure marks a cause that a record's adapter found to be a
// failure of the record itself. It reads and unwraps as the cause.
type recordFailure struct {
	err error
}

func (failure *recordFailure) Error() string {
	return failure.err.Error()
}

func (failure *recordFailure) Unwrap() error {
	return failure.err
}

// RecordFailure marks err as a failure of the record itself: its store
// busy, its disk full or failing, or its folder or file not writable. The
// result reads and unwraps as err; nil marks nothing and returns nil. The
// adapter wraps it in an UNAVAILABLE Error, and the server logs it.
func RecordFailure(err error) error {
	if err == nil {
		return nil
	}
	return &recordFailure{err: err}
}

// IsRecordFailure reports whether err is, or wraps, an error RecordFailure
// marked.
func IsRecordFailure(err error) bool {
	var failure *recordFailure
	return errors.As(err, &failure)
}
