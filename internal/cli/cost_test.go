// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiv1"
)

func TestFindGroupCostLabels(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {{status: 200, body: `{
			"items":[], "groups":{"team":{
				"storages":[{"pricing":{"rates_as_of":"2026-11-24"}},{"pricing":{"service":"azure-blob","rates_as_of":"2026-11-20"}}],
				"values":[
					{"value":"tiny","estimated_storage_cost":{"monthly_usd":"0.000000","billable_bytes":1}},
					{"value":"empty","estimated_storage_cost":{"monthly_usd":"0.000000"}},
					{"value":"unknown","estimated_storage_cost":null},
					{"value":"large","estimated_storage_cost":{"monthly_usd":"1203.500000"}},
					{"value":"partial","truncated_count":1,"estimated_storage_cost":{"monthly_usd":"1203.500000"}}
				]
			}}
		}`}},
	})
	got := runAgainst(t, server, "find", "--group-by", "team")
	if got.exit != 0 {
		t.Fatalf("find: %+v", got)
	}

	rows := strings.Split(strings.TrimSpace(got.stdout), "\n")
	for i, suffix := range []string{"COST/MO", "<$1", "$0", "—", "$1,204", "≥$1,203"} {
		if i >= len(rows) || !strings.HasSuffix(rows[i], " "+suffix) {
			t.Fatalf("expected row %d to end in %q, got\n%s", i, suffix, got.stdout)
		}
	}
	notes := "note: Estimated at list prices (oldest 2026-11-20), in USD; bills and savings may differ.\n" +
		"note: Azure rates assume a flat namespace.\n" +
		"note: ≥ covers only the priced part at the rates used.\n"
	if !strings.HasPrefix(got.stderr, notes) {
		t.Fatalf("find stderr = %q, want it to begin %q", got.stderr, notes)
	}
}

// TestDuCostNotes is du's cost cells and notes, exactly: a lower bound
// rounded down, TARGET's row and the class row marked for Intelligent-
// Tiering bytes that could be on an object able to move, and not for
// fewer than 128 KiB of them, nor for objects that average less.
func TestDuCostNotes(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	usage := func(files, tiered string) standInAnswer {
		return ok(`{"storage_id":"` + id + `","path":"","kind":"prefix","observed_at":"2026-11-29T11:00:00.000000000Z","coverage":"full",
			"pricing":{"service":"aws-s3","region":"us-east-1","rates_as_of":"2026-11-24","price_basis":"provider"},
			"subtree":{"file_count":3,"size_bytes":1073741955076},
			"estimated_storage_cost":{"monthly_usd":"3119.760068","billable_bytes":1073741955073,"unpriced_objects":1,"unpriced_bytes":3,"price_basis":"provider"},
			"classes":[
				{"storage_class":"INTELLIGENT_TIERING","subtree":{"file_count":` + files + `,"size_bytes":` + tiered + `},"estimated_storage_cost":{"monthly_usd":"23.000000","billable_bytes":` + tiered + `,"price_basis":"provider"}}
			]}`)
	}
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET /api/v1/storage/" + id + "/usage": {usage("1", "131072"), usage("1", "131072"), usage("1", "131071"), usage("2", "131072")},
		"POST /api/v1/paths/query":             {ok(`{"items":[]}`)},
	})

	got := runAgainst(t, server, "du", "archive:", "-d", "0")
	want := "Inventory as of 2026-11-29 11:00 UTC · @AGE@\n" +
		"PATH      FILES        SIZE   COST/MO\n" +
		"archive:      3  1000.0 GiB  ≥$3,119†\n"
	if got.exit != 0 || !strings.HasPrefix(got.stdout, withInventoryAge(want, got.stdout)) {
		t.Fatalf("du: %+v\nwant stdout to begin %q", got, want)
	}
	wantNotes := "note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
		"note: † Intelligent-Tiering uses Frequent Access. A colder tier costs less.\n" +
		"note: ≥ covers only the priced part at the rates used.\n" +
		"note: this Bucket holds 1 object (128.0 KiB) in S3 Intelligent-Tiering, priced here at the Frequent Access rate, the highest tier; an amount that includes them, and what deleting them saves, can be lower.\n" +
		"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n" +
		"  to see them by row: -o wide\n"
	if got.stderr != wantNotes {
		t.Fatalf("du stderr = %q, want %q", got.stderr, wantNotes)
	}

	got = runAgainst(t, server, "du", "archive:", "--by", "class")
	want = "Inventory as of 2026-11-29 11:00 UTC · @AGE@\n" +
		"CLASS                FILES       SIZE  COST/MO\n" +
		"INTELLIGENT_TIERING      1  128.0 KiB     $23†\n"
	if got.exit != 0 || got.stdout != withInventoryAge(want, got.stdout) {
		t.Fatalf("du --by class: %+v\nwant stdout %q", got, want)
	}

	got = runAgainst(t, server, "du", "archive:", "--by", "class")
	want = "Inventory as of 2026-11-29 11:00 UTC · @AGE@\n" +
		"CLASS                FILES       SIZE  COST/MO\n" +
		"INTELLIGENT_TIERING      1  128.0 KiB      $23\n"
	if got.exit != 0 || got.stdout != withInventoryAge(want, got.stdout) || strings.Contains(got.stderr, "†") {
		t.Fatalf("du --by class, under 128 KiB: %+v\nwant stdout %q", got, want)
	}

	got = runAgainst(t, server, "du", "archive:", "--by", "class")
	want = "Inventory as of 2026-11-29 11:00 UTC · @AGE@\n" +
		"CLASS                FILES       SIZE  COST/MO\n" +
		"INTELLIGENT_TIERING      2  128.0 KiB      $23\n"
	if got.exit != 0 || got.stdout != withInventoryAge(want, got.stdout) || strings.Contains(got.stderr, "†") {
		t.Fatalf("du --by class, two objects of 64 KiB: %+v\nwant stdout %q", got, want)
	}
	unmarked := "note: this Bucket holds 2 objects (128.0 KiB) in S3 Intelligent-Tiering, priced here at the Frequent Access rate, the highest tier; an amount that includes them, and what deleting them saves, can be lower.\n"
	if !strings.Contains(got.stderr, unmarked) {
		t.Fatalf("du --by class, two objects of 64 KiB: stderr = %q, want it to have %q", got.stderr, unmarked)
	}
}

// TestCostLowerBoundNeverAbovePriced: the wire rounds an amount to the
// millionth, up by as much as half of one a cost, so a lower bound is
// rounded down from below that: 1.000000 may have been priced at less
// than a dollar, and so may a fold of three costs that add up to 1.000001.
func TestCostLowerBoundNeverAbovePriced(t *testing.T) {
	for _, tc := range []struct {
		amount  string
		bounded bool
		want    string
	}{
		{"1.000000", true, "≥$0"},
		{"1.000001", true, "≥$1"},
		{"1.000000", false, "$1"},
	} {
		cost := apiv1.EstimatedStorageCost{MonthlyUsd: &tc.amount, BillableBytes: 1}
		if got := costCell(&cost, tc.bounded, false); got != tc.want {
			t.Errorf("costCell(%s, bounded %v) = %q, want %q", tc.amount, tc.bounded, got, tc.want)
		}
	}

	held := []*apiv1.EstimatedStorageCost{
		{MonthlyUsd: new("0.333334"), BillableBytes: 1, UnpricedObjects: 1},
		{MonthlyUsd: new("0.333334"), BillableBytes: 1},
		{MonthlyUsd: new("0.333333"), BillableBytes: 1},
	}
	if got := foldCostCell(held, nil, 4, false); got != "≥$0" {
		t.Errorf("fold of three costs adding up to 1.000001 = %q, want %q", got, "≥$0")
	}
}

// TestFindGroupCostNotesOfShownRows: the Azure value is cut by the group
// limit, and the key has a table of Amazon S3's too, so no row shown is
// surely priced by Azure's and its note is not printed. The S3 Bucket's
// root holds Intelligent-Tiering objects, which one usage report of it tells.
func TestFindGroupCostNotesOfShownRows(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {{status: 200, body: `{
			"items":[], "groups":{"team":{
				"storages":[{"storage_id":"bk_d6jc2u0fctc5g3p2m7hg","pricing":{"service":"aws-s3","rates_as_of":"2026-11-24"}},{"pricing":{"service":"azure-blob","rates_as_of":"2026-11-24"}}],
				"total_values":2,
				"values":[{"value":"s3","estimated_storage_cost":{"monthly_usd":"2.000000"}}]
			}}
		}`}},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg": {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage": {ok(`{"path":"","coverage":"full",
			"classes":[{"storage_class":"INTELLIGENT_TIERING","subtree":{"file_count":1200,"size_bytes":3221225472},"estimated_storage_cost":{"monthly_usd":"70.000000"}}]}`)},
	})

	got := runAgainst(t, server, "find", "--group-by", "team", "--group-limit", "1")
	notes := "note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
		"note: archive: this Bucket holds 1,200 objects (3.0 GiB) in S3 Intelligent-Tiering, priced here at the Frequent Access rate, the highest tier; an amount that includes them, and what deleting them saves, can be lower.\n"
	if got.exit != 0 || !strings.Contains(got.stderr, notes) || strings.Contains(got.stderr, azureLine) {
		t.Fatalf("find: %+v\nwant stderr to have %q, without %q", got, notes, azureLine)
	}
}

// TestTieringNoteOneObjectTruncated: one Intelligent-Tiering object of a
// truncated listing is "≥1 object", in du's note and in grouped find's.
func TestTieringNoteOneObjectTruncated(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	usage := ok(`{"storage_id":"` + id + `","path":"","kind":"prefix","observed_at":"2026-11-29T11:00:00.000000000Z","coverage":"truncated",
		"pricing":{"service":"aws-s3","region":"us-east-1","rates_as_of":"2026-11-24","price_basis":"provider"},
		"subtree":{"file_count":1,"size_bytes":131072},
		"estimated_storage_cost":{"monthly_usd":"23.000000","billable_bytes":131072,"price_basis":"provider"},
		"classes":[
			{"storage_class":"INTELLIGENT_TIERING","subtree":{"file_count":1,"size_bytes":131072},"estimated_storage_cost":{"monthly_usd":"23.000000","billable_bytes":131072,"price_basis":"provider"}}
		]}`)
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET /api/v1/storage/" + id:            {ok(standInArchive)},
		"GET /api/v1/storage/" + id + "/usage": {usage, usage},
		"POST /api/v1/paths/query": {{status: 200, body: `{
			"items":[], "groups":{"team":{
				"storages":[{"storage_id":"` + id + `","pricing":{"service":"aws-s3","rates_as_of":"2026-11-24"}}],
				"total_values":1,
				"values":[{"value":"s3","estimated_storage_cost":{"monthly_usd":"23.000000"}}]
			}}
		}`}},
	})
	note := "this Bucket holds ≥1 object (≥128.0 KiB) in S3 Intelligent-Tiering, priced here at the Frequent Access rate, the highest tier; an amount that includes them, and what deleting them saves, can be lower.\n"

	got := runAgainst(t, server, "du", "archive:", "--by", "class")
	if got.exit != 0 || !strings.Contains(got.stderr, "note: "+note) {
		t.Fatalf("du: %+v\nwant stderr to have %q", got, "note: "+note)
	}

	got = runAgainst(t, server, "find", "--group-by", "team")
	if got.exit != 0 || !strings.Contains(got.stderr, "note: archive: "+note) {
		t.Fatalf("find: %+v\nwant stderr to have %q", got, "note: archive: "+note)
	}
}

// TestTieringNoteUnreadEntries keeps the measured class figures bare.
func TestTieringNoteUnreadEntries(t *testing.T) {
	usage := apiv1.PathUsage{
		Coverage: apiv1.CoverageTruncated, UnreadEntriesOnly: new(int64(1)),
		Classes: []apiv1.UsageClass{{
			StorageClass:         new("INTELLIGENT_TIERING"),
			Subtree:              apiv1.Measure{FileCount: new(int64(1)), SizeBytes: new(int64(131072))},
			EstimatedStorageCost: apiv1.EstimatedStorageCost{MonthlyUsd: new("23.000000")},
		}},
	}

	if got := tieringNote(usage); !strings.Contains(got, "holds 1 object (128.0 KiB)") {
		t.Fatalf("class note = %q, want bare count and size", got)
	}
}

// TestShowCost is show's Cost line for a path of a Bucket with an
// inventory in use, read from one getUsage of the path at depth 0: an
// amount with the notes of its rates, a lower bound where something has
// no price or the listing is incomplete, a bare amount where only unread
// entries fall short, with the unread note once; not known where the
// inventory lists nothing at a path measured or registered after it, or
// a path has no stored totals, with the step that stores them but on a
// read-only server; and no line where the path is outside the
// inventory's prefix, with -o json, or where getUsage fails, which a
// warning says. It reads the storage, the path and the usage alone, and
// the record where a step may write.
func TestShowCost(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const route = "GET /api/v1/storage/" + id
	registered := func(at, observation string) string {
		return `{"path": "mix/", "registered_at": "` + at + `"` + observation + `}`
	}
	unread := func(members string) standInAnswer {
		return ok(`{"path": "mix/", "kind": "directory", "observed_at": "2026-11-24T03:10:00.000000000Z", "current_through": "2026-11-24T03:10:00.000000000Z", "coverage": "truncated", ` + members + `
			"pricing": {"service": "aws-s3", "rates_as_of": "2026-11-23"},
			"estimated_storage_cost": {"monthly_usd": "171.600000", "billable_bytes": 7516192768}}`)
	}
	const observedUnread = `, "observation": {"kind": "directory", "coverage": "truncated", "unread_entries_only": 1, "source": "inventory",
		"observed_at": "2026-11-24T03:10:00.000000000Z", "current_through": "2026-11-24T03:10:00.000000000Z", "subtree": {"file_count": 18, "size_bytes": 40960}}`
	measured := func(at, kind string) string {
		return registered("2026-11-29T09:07:00.000000000Z", `, "observation": {"observed_at": "`+at+`", "current_through": "`+at+`", "kind": "`+kind+`", "coverage": "full", "subtree": {"file_count": 1, "size_bytes": 3145728}}`)
	}
	nothing := ok(`{"observed_at": "2026-11-29T09:06:00.000000000Z", "current_through": "2026-11-29T09:06:00.000000000Z", "kind": null, "coverage": "full", "estimated_storage_cost": {"monthly_usd": "0.000000", "billable_bytes": 0}}`)
	two := ok(`{"observed_at": "2026-11-24T03:10:00.000000000Z", "current_through": "2026-11-24T03:10:00.000000000Z", "estimated_storage_cost": {"monthly_usd": "2.000000"}}`)
	uncounted := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"path": "mix/", "reason": "not_analyzed", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)

	for _, tc := range []struct {
		name, path string
		usage      standInAnswer
		readOnly   string
		args       []string
		want       commandRun
	}{
		{"priced in part, with tiering", registered("2026-11-24T03:10:00.000000000Z", ""), ok(`{"observed_at": "2026-11-24T03:10:00.000000000Z", "current_through": "2026-11-24T03:10:00.000000000Z", "pricing": {"service": "aws-s3", "rates_as_of": "2026-11-23"},
			"estimated_storage_cost": {"monthly_usd": "2.700000", "unpriced_objects": 1, "unpriced_bytes": 3221225472},
			"classes": [{"storage_class": "INTELLIGENT_TIERING", "subtree": {"file_count": 1}, "estimated_storage_cost": {"monthly_usd": "2.700000", "billable_bytes": 131072}}]}`), "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-24 03:10 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           at least $2 a month, storage only. Inventory as of 2026-11-24 03:10 UTC; 1 file, 3.0 GiB have no price\n" +
				"                Estimated at 2026-11-23 list prices, in USD; bills and savings may differ.\n" +
				"                Intelligent-Tiering uses Frequent Access. A colder tier costs less.\n",
		}},
		{"json", registered("2026-11-24T03:10:00.000000000Z", ""), two, "", []string{"-o", "json"}, commandRun{}},
		{"getUsage failed", registered("2026-11-24T03:10:00.000000000Z", ""), refusal(http.StatusConflict, "INVENTORY_NOT_USABLE", `{}`), "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-24 03:10 UTC\n" +
				"Path measured:  never\n",
			stderr: "warning: the cost of archive:mix/ could not be read: the server's own words\n",
		}},
		{"unread entries only, never refreshed", registered("2026-11-24T03:10:00.000000000Z", ""), unread(`"unread_entries": 1, "unread_entries_only": 1,`), "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-24 03:10 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           $172 a month, storage only. Inventory as of 2026-11-24 03:10 UTC\n" +
				"                Estimated at 2026-11-23 list prices, in USD; bills and savings may differ.\n",
			stderr: "note: 1 entry could not be read in this inventory\n",
		}},
		{"unread entries only, observed", registered("2026-11-24T03:10:00.000000000Z", observedUnread), unread(`"unread_entries": 1, "unread_entries_only": 1,`), "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-24 03:10 UTC\n" +
				"Path measured:  2026-11-24 03:10 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       truncated\n" +
				"Files:          18\n" +
				"Size:           40.0 KiB\n" +
				"Cost:           $172 a month, storage only. Inventory as of 2026-11-24 03:10 UTC\n" +
				"                Estimated at 2026-11-23 list prices, in USD; bills and savings may differ.\n",
			stderr: "note: 1 entry could not be read in this inventory\n",
		}},
		{"truncated", registered("2026-11-24T03:10:00.000000000Z", ""), unread(`"unread_entries": 1,`), "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-24 03:10 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           at least $171 a month, storage only. Inventory as of 2026-11-24 03:10 UTC\n" +
				"                Estimated at 2026-11-23 list prices, in USD; bills and savings may differ.\n",
		}},
		{"an object", `{"path": "README"}`, two, "", nil, commandRun{
			stdout: "Path:           archive:README\n" +
				"Registered:     0001-01-01 00:00 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           $2 a month, storage only. Inventory as of 2026-11-24 03:10 UTC\n" +
				"                Deleting these objects may save less.\n",
		}},
		{"a prefix", `{"path": "atlas/"}`, two, "", nil, commandRun{
			stdout: "Path:           archive:atlas/\n" +
				"Registered:     0001-01-01 00:00 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           $2 a month, storage only. Inventory as of 2026-11-24 03:10 UTC\n" +
				"                Deleting these objects may save less.\n",
		}},
		{"an object in a prefix", `{"path": "disks/os.vhd"}`, two, "", nil, commandRun{
			stdout: "Path:           archive:disks/os.vhd\n" +
				"Registered:     0001-01-01 00:00 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           $2 a month, storage only. Inventory as of 2026-11-24 03:10 UTC\n" +
				"                Deleting these objects may save less.\n",
		}},
		{"outside the inventory's prefix", `{"path": "lab-old/"}`, refusal(http.StatusConflict, "INVENTORY_NOT_USABLE", `{"reason": "outside_prefix", "scope_prefix": "lab/", "path": "lab-old/"}`), "", nil, commandRun{
			stdout: "Path:           archive:lab-old/\n" +
				"Registered:     0001-01-01 00:00 UTC\n" +
				"Path measured:  never\n",
		}},
		{"measured after the inventory", measured("2026-11-29T09:07:00.000000000Z", "prefix"), nothing, "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:07 UTC\n" +
				"Path measured:  2026-11-29 09:07 UTC, live\n" +
				"Kind:           prefix\n" +
				"Coverage:       full\n" +
				"Files:          1\n" +
				"Size:           3.0 MiB\n" +
				"Cost:           not known: the inventory current through 2026-11-29 09:06 UTC lists nothing here, and the path was measured after it\n",
		}},
		{"measured absent after the inventory", measured("2026-11-29T09:07:00.000000000Z", "absent"), nothing, "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:07 UTC\n" +
				"Path measured:  2026-11-29 09:07 UTC, live\n" +
				"Kind:           absent\n" +
				"Files:          1\n" +
				"Size:           3.0 MiB\n" +
				"Cost:           $0 a month, storage only. Inventory as of 2026-11-29 09:06 UTC\n" +
				"                Deleting these objects may save less.\n",
		}},
		{"measured before the inventory", measured("2026-11-29T09:05:00.000000000Z", "prefix"), nothing, "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:07 UTC\n" +
				"Path measured:  2026-11-29 09:05 UTC, live\n" +
				"Kind:           prefix\n" +
				"Coverage:       full\n" +
				"Files:          1\n" +
				"Size:           3.0 MiB\n" +
				"Cost:           $0 a month, storage only. Inventory as of 2026-11-29 09:06 UTC\n" +
				"                Deleting these objects may save less.\n",
		}},
		{"registered after the inventory, never refreshed", registered("2026-11-29T09:07:00.000000000Z", ""), nothing, "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:07 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           not known: the inventory current through 2026-11-29 09:06 UTC lists nothing here, and the path was registered after it\n",
		}},
		{"registered before the inventory, never refreshed", registered("2026-11-29T09:05:00.000000000Z", ""), nothing, "", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:05 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           $0 a month, storage only. Inventory as of 2026-11-29 09:06 UTC\n" +
				"                Deleting these objects may save less.\n",
		}},
		{"no stored totals", registered("2026-11-29T09:05:00.000000000Z", ""), uncounted, "false", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:05 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           not known: it has no stored totals for the inventory in use and the paths registered now; run varve inventory analyze archive\n",
		}},
		{"no stored totals on a read-only server", registered("2026-11-29T09:05:00.000000000Z", ""), uncounted, "true", nil, commandRun{
			stdout: "Path:           archive:mix/\n" +
				"Registered:     2026-11-29 09:05 UTC\n" +
				"Path measured:  never\n" +
				"Cost:           not known: it has no stored totals for the inventory in use and the paths registered now\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var path struct{ Path string }
			if err := json.Unmarshal([]byte(tc.path), &path); err != nil {
				t.Fatal(err)
			}
			routes := map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(strings.TrimSuffix(standInInventoried, "}") + `, "live_listing": true}`)},
				route + "/path":               {ok(tc.path)},
				route + "/usage":              {tc.usage},
			}
			if tc.readOnly != "" {
				routes["GET /api/v1/record"] = []standInAnswer{ok(`{"server": {"read_only": ` + tc.readOnly + `, "features": []}}`)}
			}
			server, stand := serveRoutes(t, routes)

			got := runAgainst(t, server, append([]string{"show", "archive:" + path.Path}, tc.args...)...)
			if slices.Contains(tc.args, "json") {
				if !sameJSON(t, got.stdout, tc.path) {
					t.Errorf("stdout = %s, want the path as answered", got.stdout)
				}
				got.stdout = ""
			}
			got.check(t, tc.want)

			var asked []string
			for _, sent := range stand.sent {
				switch {
				case sent.route == route+"/usage":
					asked = append(asked, sent.query)
				case !strings.HasPrefix(sent.route, "GET /api/v1/storage/") && sent.route != "GET /api/v1/record":
					t.Errorf("asks %s", sent.route)
				}
			}
			if slices.Contains(tc.args, "json") {
				if len(asked) != 0 {
					t.Errorf("-o json asked for the usage: %q", asked)
				}
				return
			}
			query, err := url.ParseQuery(strings.Join(asked, "&"))
			if err != nil || len(asked) != 1 || len(query) != 2 || query.Get("path") != path.Path || query.Get("depth") != "0" {
				t.Errorf("usage queries = %q, want one, of this path at depth 0", asked)
			}
		})
	}
}
