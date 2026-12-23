// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"os"
	"testing"

	"github.com/varveio/varve/internal/swathtest"
)

// TestMain prepares the process as the tests of the listing readers need it
// (swathtest.Setup). Each API answer a test asks for is checked against the
// contract where it is served (responsecheck.Handler); which operations the
// tests answer is internal/service's and internal/server's to require
// (responsecheck.Main).
func TestMain(m *testing.M) {
	swathtest.Setup()
	os.Exit(m.Run())
}
