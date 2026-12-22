// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"errors"

	"github.com/varveio/varve/internal/apierr"
)

// HasCode reports whether err is a refusal of code.
func HasCode(err error, code apierr.Code) bool {
	var portable *apierr.Error
	return errors.As(err, &portable) && portable.Code() == code
}
