// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingrun

import (
	"os"
	"testing"

	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathtest"
)

// TestMain is the listing child when started as one (swathlist.RunChild),
// and otherwise sets up the fixtures' hosts and mounts (swathtest.Setup).
func TestMain(m *testing.M) {
	if swathlist.IsChild(os.Args[1:]) {
		os.Exit(swathlist.RunChild(os.Stdin, os.Stdout, os.Stderr))
	}

	swathtest.Setup()
	os.Exit(m.Run())
}
