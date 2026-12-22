// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
)

// TestShowObservationExclusions checks that show prints nonzero exclusion counts
// and omits the line for empty or absent counts.
func TestShowObservationExclusions(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	for _, test := range []struct {
		name, kind, facts, exclusions, want, note string
	}{
		{"truncated directory", "directory", `"entry":null,"subtree":{"file_count":1,"size_bytes":2048,"allocated_bytes":null,"last_modified_at":null}`, `{"permission_denied":1,"nested_mount":2,"symlink":3,"over_budget":4,"io_error":5}`,
			"Exclusions:     permission_denied=1, symlink=3, over_budget=4, io_error=5\n",
			"note: 2 folders here are on other disks and are not counted\n"},
		{"absent", "absent", `"entry":null`, "null", "", ""},
		{"known zero", "file", `"entry":{"size_bytes":2048}`, "{}", "", ""},
		{"file with null exclusions", "file", `"entry":{"size_bytes":2048},"subtree":null`, "null", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				"GET /api/v1/storage/" + id + "/path": {ok(`{"storage_id":"` + id + `","path":"exact.txt","registered_at":"2026-08-17T14:33:00Z",
					"observation":{"kind":"` + test.kind + `","coverage":"truncated","observed_at":"2026-08-17T14:33:00Z",` + test.facts + `,"exclusions":` + test.exclusions + `}}`)},
			})
			got := runAgainst(t, server, "show", "work:exact.txt")
			if got.exit != 0 || got.stderr != test.note || !strings.Contains(got.stdout, "2026-08-17 14:33 UTC, live") ||
				(test.kind != "absent" && !strings.Contains(got.stdout, "Size:           at least 2.0 KiB\n")) ||
				(test.kind == "absent" && !strings.Contains(got.stdout, "Kind:           absent\n")) {
				t.Fatalf("show = %+v", got)
			}
			if test.want == "" && strings.Contains(got.stdout, "Exclusions:") ||
				test.want != "" && !strings.Contains(got.stdout, test.want) {
				t.Errorf("show = %q, want exclusion line %q", got.stdout, test.want)
			}
		})
	}
}
