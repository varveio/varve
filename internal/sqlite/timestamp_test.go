// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"
	"time"
)

func TestFormatTimeWritesFixedWidthUTC(t *testing.T) {
	local := time.FixedZone("east", 2*60*60)
	at := time.Date(2026, 11, 26, 14, 30, 1, 230000000, local)
	if got, want := formatTime(at), "2026-11-26T12:30:01.230000000Z"; got != want {
		t.Fatalf("stored timestamp = %q, want %q", got, want)
	}
}
