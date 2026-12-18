// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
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

func TestShowBucketCostFromInventory(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const path = "/api/v1/storage/" + id
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive": {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
		"GET " + path + "/path":       {ok(`{"path":"mix/","registered_at":"2026-11-24T03:10:00.000000000Z"}`)},
		"GET " + path + "/usage": {
			ok(`{"observed_at":"2026-11-24T03:10:00.000000000Z","pricing":{"service":"aws-s3","rates_as_of":"2026-11-23"},
				"estimated_storage_cost":{"monthly_usd":"2.700000","unpriced_objects":1,"unpriced_bytes":3221225472},
				"classes":[{"storage_class":"INTELLIGENT_TIERING","subtree":{"file_count":1},"estimated_storage_cost":{"monthly_usd":"2.700000","billable_bytes":131072}}]}`),
			refusal(409, "INVENTORY_NOT_USABLE", `{}`),
		},
	})

	got := runAgainst(t, server, "show", "archive:mix/")
	want := "Cost:           at least $2 a month, storage only. Inventory as of 2026-11-24 03:10 UTC; 1 file, 3.0 GiB have no price\n" +
		"                Estimated at 2026-11-23 list prices, in USD; bills and savings may differ.\n" +
		"                Intelligent-Tiering uses Frequent Access. A colder tier costs less.\n"
	if got.exit != 0 || got.stderr != "" || !strings.Contains(got.stdout, "Path measured:  never\n") || !strings.HasSuffix(got.stdout, want) {
		t.Fatalf("show: %+v", got)
	}

	got = runAgainst(t, server, "show", "archive:mix/", "-o", "json")
	if got.exit != 0 || got.stderr != "" || strings.Contains(got.stdout, "estimated_storage_cost") {
		t.Fatalf("show json: %+v", got)
	}
	got = runAgainst(t, server, "show", "archive:mix/")
	if got.exit != 0 || strings.Contains(got.stdout, "Cost:") ||
		!strings.Contains(got.stderr, "the cost of archive:mix/ could not be read: the server's own words") {
		t.Fatalf("show with failed usage report: %+v", got)
	}

	var queries []string
	stand.mu.Lock()
	for _, request := range stand.sent {
		if request.route == "GET "+path+"/usage" {
			queries = append(queries, request.query)
		}
	}
	stand.mu.Unlock()
	if len(queries) != 2 {
		t.Fatalf("usage report queries = %v", queries)
	}
	for _, query := range queries {
		params, err := url.ParseQuery(query)
		if err != nil || params.Get("depth") != "0" || params.Get("path") != "mix/" {
			t.Fatalf("usage report query = %q", query)
		}
	}
}

// TestShowCostOfUnreadEntriesOnly prints bare, rounded once, the cost of
// an answer whose only shortfall is entries it could not read, as du does,
// with the unread note once for the command whether or not the path's
// observation also has one, and as a lower bound without the note only
// where the coverage is truncated without unread_entries_only.
func TestShowCostOfUnreadEntriesOnly(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	const path = "/api/v1/storage/" + id
	const usage = `{"path":"mix/","kind":"directory","observed_at":"2026-11-24T03:10:00.000000000Z","coverage":"truncated",%s
		"pricing":{"service":"aws-s3","rates_as_of":"2026-11-23"},
		"estimated_storage_cost":{"monthly_usd":"171.600000","billable_bytes":7516192768}}`
	const observed = `,"observation":{"kind":"directory","coverage":"truncated","unread_entries_only":1,"source":"inventory",
		"observed_at":"2026-11-24T03:10:00.000000000Z","subtree":{"file_count":18,"size_bytes":40960}}`
	const note = "note: 1 entry could not be read in this inventory\n"
	for _, c := range []struct {
		name, member, observation, want string
		notes                           int
	}{
		{"unread entries only, never refreshed", `"unread_entries":1,"unread_entries_only":1,`, "", "Cost:           $172 a month", 1},
		{"unread entries only, observed", `"unread_entries":1,"unread_entries_only":1,`, observed, "Cost:           $172 a month", 1},
		{"truncated", `"unread_entries":1,`, "", "Cost:           at least $171 a month", 0},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive": {ok(strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`)},
			"GET " + path + "/path":       {ok(`{"path":"mix/","registered_at":"2026-11-24T03:10:00.000000000Z"` + c.observation + `}`)},
			"GET " + path + "/usage":      {ok(fmt.Sprintf(usage, c.member))},
		})
		got := runAgainst(t, server, "show", "archive:mix/")
		if got.exit != 0 || !strings.Contains(got.stdout, c.want+", storage only.") {
			t.Errorf("%s: show = %+v; want %q", c.name, got, c.want)
		}
		if n := strings.Count(got.stderr, note); n != c.notes || strings.Count(got.stderr, "could not be read") != c.notes {
			t.Errorf("%s: stderr = %q; want %d of %q", c.name, got.stderr, c.notes, note)
		}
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

// TestDuOnAServerWithoutTheLargestView asks du on a terminal of a server
// that refuses the largest view, as a read-only server does: du asks
// again for the folders, depth 1 with no view, prints them and says why.
func TestDuOnAServerWithoutTheLargestView(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	bucket := strings.TrimSuffix(standInArchive, "}") + `,"inventory_id":"` + standInInventoryID + `"}`
	usage := `{"storage_id":"` + id + `","path":"","inventory_id":"` + standInInventoryID + `","observed_at":"2026-11-29T09:06:00.000000000Z","kind":"prefix","coverage":"full",` +
		`"subtree":{"file_count":9,"size_bytes":90},"direct":{"file_count":0,"size_bytes":0},"unregistered":{"file_count":9,"size_bytes":90},"registered":[],"classes":[],"folder_markers":0,"unread_entries":0,` +
		`"children":[{"path":"a/","display_name":"a/","kind":"prefix","subtree":{"file_count":6,"size_bytes":60},"children":[]},{"path":"b/","display_name":"b/","kind":"prefix","subtree":{"file_count":3,"size_bytes":30},"children":[]}]}`
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":          {ok(bucket)},
		"GET /api/v1/storage/" + id + "/usage": {refusal(http.StatusBadRequest, "INVALID_REQUEST", `{"field":"view"}`), ok(usage)},
		"POST /api/v1/paths/query":             {ok(`{"items":[]}`)},
	})
	previous := readScreen
	readScreen = func(io.Writer, io.Writer) screen { return screen{width: 100, height: 40, outTerminal: true} }
	t.Cleanup(func() { readScreen = previous })

	got := runAgainst(t, server, "du", "archive:")
	if got.exit != 0 || !strings.Contains(got.stdout, "a/") || !strings.Contains(got.stderr, "note: this server does not give the largest items under archive:; these are its folders\n") {
		t.Fatalf("du: %+v", got)
	}
	var queries []string
	for _, sent := range stand.sent {
		if strings.HasSuffix(sent.route, "/usage") {
			queries = append(queries, sent.query)
		}
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "view=largest") || strings.Contains(queries[1], "view=") || !strings.Contains(queries[1], "depth=1") {
		t.Errorf("du asked %q, want the largest view and then depth 1 with no view", queries)
	}
}
