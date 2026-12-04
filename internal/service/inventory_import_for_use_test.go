// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"testing"
)

func inventoryImportForUse(t *testing.T, path string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"location": path, "use": true})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
