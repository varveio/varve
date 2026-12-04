// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/url"
	"strings"
	"testing"
)

func TestShowCostLookupForBucketObjectsAndPrefixes(t *testing.T) {
	const storage = "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg"
	const usage = "GET " + storage + "/usage"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET " + storage + "/path":    {ok(`{"path":"README"}`), ok(`{"path":"atlas/"}`), ok(`{"path":"disks/os.vhd"}`)},
		usage:                         {ok(`{"observed_at":"2026-11-24T03:10:00.000000000Z","estimated_storage_cost":{"monthly_usd":"2.000000"}}`)},
	})

	for index, path := range []string{"README", "atlas/", "disks/os.vhd"} {
		got := runAgainst(t, server, "show", "archive:"+path)
		const want = "$2 a month, storage only. Inventory as of 2026-11-24 03:10 UTC"
		found := false
		for line := range strings.SplitSeq(got.stdout, "\n") {
			label, value, _ := strings.Cut(line, ":")
			if label == "Cost" && strings.TrimSpace(value) == want {
				found = true
			}
		}
		if got.exit != 0 || got.stderr != "" || !found {
			t.Fatalf("show %s: want Cost value %q and empty stderr, got %+v", path, want, got)
		}

		queries := stand.queries(usage)
		if len(queries) != index+1 {
			t.Fatalf("after show %s, usage report queries = %v, want %d requests", path, queries, index+1)
		}
		query, err := url.ParseQuery(queries[index])
		if err != nil || len(query) != 2 || query.Get("path") != path || query.Get("depth") != "0" {
			t.Fatalf("show %s usage report query = %q, want this path and depth 0", path, queries[index])
		}
	}
}

func TestShowLeavesCostOutOutsideListingPrefix(t *testing.T) {
	const storage = "/api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg"
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET " + storage + "/path":    {ok(`{"path":"lab-old/"}`)},
		"GET " + storage + "/usage": {
			refusal(409, "INVENTORY_NOT_USABLE", `{"reason":"outside_prefix","scope_prefix":"lab/","path":"lab-old/"}`),
		},
	})

	got := runAgainst(t, server, "show", "archive:lab-old/")
	if got.exit != 0 || got.stderr != "" || strings.Contains(got.stdout, "Cost:") || !strings.Contains(got.stdout, "archive:lab-old/\n") {
		t.Fatalf("show outside the prefix: want the path, no Cost line and empty stderr, got %+v", got)
	}
}
