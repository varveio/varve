// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"testing"
)

// TestCommittedSchemaIsCurrent compares what sqlc reads with what the
// migrations make.
func TestCommittedSchemaIsCurrent(t *testing.T) {
	want, err := migratedSchema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../schema.gen.sql")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Error("schema.gen.sql is not what the migrations make; run make generate")
	}
}
