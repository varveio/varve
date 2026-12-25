// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"encoding/json"
	"testing"

	"github.com/varveio/varve/internal/storage"
)

func TestDecodeAttributeValue(t *testing.T) {
	tests := []struct {
		stored string
		want   storage.AttributeValue
	}{
		{`"a b"`, "a b"},
		{`true`, true},
		// A store may rewrite a number: jsonb gives 1e-7 back as 0.0000001.
		{`0.0000001`, json.Number("1e-7")},
		{`1.50`, json.Number("1.5")},
	}
	for _, test := range tests {
		if got, err := storage.DecodeAttributeValue(test.stored); err != nil || got != test.want {
			t.Errorf("DecodeAttributeValue(%s) = %#v, %v; want %#v", test.stored, got, err, test.want)
		}
	}
	for _, stored := range []string{``, `null`, `[1]`, `{"a":1}`, `1 2`, `1e400`, `"\u0000"`, "\"\xff\""} {
		if got, err := storage.DecodeAttributeValue(stored); err == nil {
			t.Errorf("DecodeAttributeValue(%q) = %#v, want an error", stored, got)
		}
	}
}
