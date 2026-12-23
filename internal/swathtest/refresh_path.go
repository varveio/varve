// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathtest

import (
	"encoding/json"
	"strings"
	"testing"
)

// Decoded is the JSON object body holds; the test fails on any other.
func Decoded(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	return value
}

// At is the member a dotted name reaches in value, nil when there is none.
func At(value any, name string) any {
	for _, member := range strings.Split(name, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil
		}
		value = object[member]
	}
	return value
}
