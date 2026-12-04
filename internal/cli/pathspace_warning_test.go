// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// TestCostWarningTellsAnEndSpace checks the warning of show when the cost
// of a Bucket's prefix cannot be read: the TARGET prints the space that
// ends a component as \u{20}.
func TestCostWarningTellsAnEndSpace(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":         {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET /api/v1/storage/" + id + "/path": {ok(`{"path":"mix /","registered_at":"2026-11-24T03:10:00.000000000Z"}`)},
		"GET /api/v1/storage/" + id + "/usage": {
			refusal(409, "INVENTORY_NOT_USABLE", `{}`),
		},
	})

	got := runAgainst(t, server, "show", "archive:mix /")
	want := `warning: the cost of archive:mix\u{20}/ could not be read: the server's own words`
	if got.exit != 0 || !strings.Contains(got.stderr, want) {
		t.Fatalf("show: %+v, want stderr to have %q", got, want)
	}
}

// TestFirstReadingWarningTellsAnEndSpace checks the warning of a register
// whose first reading failed: it prints the TARGET as the receipt above it
// does, the space that ends a component as \u{20}.
func TestFirstReadingWarningTellsAnEndSpace(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(standInArchive)},
		"POST /api/v1/storage/" + id + "/paths": {ok(`{"created": true, "changed": true,
			"registration": {"path": "x ", "registered_at": "2026-11-24T03:10:00.000000000Z"},
			"refresh": {"outcome": "failed", "source": "live",
				"error": {"code": "STORAGE_UNREACHABLE", "message": "no route", "details": {}, "request_id": null}}}`)},
	})

	got := runAgainst(t, server, "register", "archive:x ")
	want := `warning: the first reading of archive:x\u{20} failed: no route`
	if got.exit != 0 || !strings.HasPrefix(got.stdout, `Registered archive:x\u{20}`) || !strings.Contains(got.stderr, want) {
		t.Fatalf("register: %+v, want stderr to have %q", got, want)
	}
}
