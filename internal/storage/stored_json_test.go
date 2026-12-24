// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"strings"
	"testing"
)

func TestCheckStoredJSON(t *testing.T) {
	for value, want := range map[string]bool{
		`{}`: true, " {\"a\": 1}\n": true, ``: false, `null`: false, `[]`: false, `{`: false, `{} {}`: false,
		`{"a":"` + strings.Repeat("x", StoredJSONMaxBytes) + `"}`: false,
	} {
		if err := CheckStoredJSON("profile", []byte(value)); (err == nil) != want {
			t.Errorf("%.20q: %v", value, err)
		}
	}
}
