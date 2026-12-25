// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

import "github.com/varveio/varve/internal/apierr"

// ErrorBodyOf is failure as an error object carries it, inside an error
// response or embedded in a successful one.
func ErrorBodyOf(failure *apierr.Error) ErrorBody {
	return ErrorBody{
		Code:      ErrorCode(failure.Code()),
		Message:   failure.Message(),
		Details:   failure.Details(),
		RequestID: failure.RequestID(),
	}
}
