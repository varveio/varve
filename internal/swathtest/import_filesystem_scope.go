// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import "github.com/varveio/varve/internal/storagepath"

// FilesystemListingTier selects the Swath tier that includes device and
// link identity on the platform that produces the fixture.
func FilesystemListingTier() string {
	if storagepath.NativeWindows {
		return "links"
	}
	return "stat"
}
