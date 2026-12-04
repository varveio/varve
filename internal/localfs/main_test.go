// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"os"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

func TestMain(m *testing.M) {
	testtemp.Resolve()

	os.Exit(m.Run())
}
