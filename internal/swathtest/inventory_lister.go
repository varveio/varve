// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import "encoding/json"

// JSONFilesystemPath quotes a native path for a Filesystem request fixture.
func JSONFilesystemPath(path string) string {
	encoded, _ := json.Marshal(path)
	return string(encoded)
}
