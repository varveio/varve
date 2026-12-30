// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// The stand-in storage du reads: the Filesystem work mounted at /mnt/work
// and the Bucket archive, each with an inventory in use, listed at
// duListed.
const (
	duWorkID    = "fs_d6jc2s8fctc5g3p2m7g0"
	duArchiveID = "bk_d6jc2u0fctc5g3p2m7hg"
	duListed    = "2026-11-29T09:06:00.000000000Z"
	duWorkUsage = "GET /api/v1/storage/" + duWorkID + "/usage"
	duUsageOf   = "GET /api/v1/storage/" + duArchiveID + "/usage"
)

var duWork = strings.TrimSuffix(standInWork, "}") + `, "inventory_id": "` + standInInventoryID + `"}`

// duRoutes answer du of work and of archive: each getUsage with usage, in
// order, and the paths measured after the inventory with none.
func duRoutes(usage ...standInAnswer) map[string][]standInAnswer {
	return map[string][]standInAnswer{
		"GET /api/v1/record":                 {ok(`{"own_machine": null, "server": {"read_only": false, "features": []}}`)},
		"GET /api/v1/storage/work":           {ok(duWork)},
		"GET /api/v1/storage/" + duWorkID:    {ok(duWork)},
		"GET /api/v1/storage/archive":        {ok(standInInventoried)},
		"GET /api/v1/storage/" + duArchiveID: {ok(standInInventoried)},
		duWorkUsage:                          usage,
		duUsageOf:                            usage,
		"POST /api/v1/paths/query":           {ok(`{"items": [], "next_cursor": null, "total": 0, "groups": {}}`)},
	}
}

// duUsage is a getUsage answer of path in the storage id from the
// inventory in use, with members.
func duUsage(id, path, members string) standInAnswer {
	return ok(`{"storage_id": "` + id + `", "path": "` + path + `", "inventory_id": "` + standInInventoryID + `", "observed_at": "` + duListed + `", "current_through": "` + duListed + `", ` + members + `}`)
}

// duArchiveRoot is getUsage of archive: at depth 1 from the inventory of
// internal/swathtest/testdata/s3-classes, as the record answers it.
var duArchiveRoot = duUsage(duArchiveID, "", `"kind": "prefix", "coverage": "full", "folder_markers": 1,
	"pricing": {"currency": "USD", "dimensions": {}, "price_basis": "provider", "rates_as_of": "2026-11-24", "region": "us-east-1", "service": "aws-s3"},
	"subtree": {"file_count": 12, "size_bytes": 335650, "unmeasured_entries": 0, "unsized_files": 0},
	"estimated_storage_cost": {"billable_bytes": 1030902, "monthly_usd": "0.000012", "objects_at_minimum": 5, "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1},
	"children": [
		{"path": "ia/", "display_name": "ia/", "kind": "prefix", "children": [], "subtree": {"file_count": 5, "size_bytes": 332582}, "estimated_storage_cost": {"billable_bytes": 593716, "monthly_usd": "0.000007", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}},
		{"path": "mixed/", "display_name": "mixed/", "kind": "prefix", "children": [], "subtree": {"file_count": 3, "size_bytes": 1053}, "estimated_storage_cost": {"billable_bytes": 173032, "monthly_usd": "0.000002", "price_basis": "provider", "unpriced_bytes": 3, "unpriced_objects": 1}},
		{"path": "keep/", "display_name": "keep/", "kind": "object_and_prefix", "children": [], "subtree": {"file_count": 2, "size_bytes": 10}, "estimated_storage_cost": {"billable_bytes": 131082, "monthly_usd": "0.000002", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}}
	],
	"classes": [
		{"storage_class": "STANDARD_IA", "subtree": {"file_count": 6, "size_bytes": 332087}, "estimated_storage_cost": {"billable_bytes": 855360, "monthly_usd": "0.000010", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}},
		{"storage_class": "STANDARD", "subtree": {"file_count": 3, "size_bytes": 2510}, "estimated_storage_cost": {"billable_bytes": 2510, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}},
		{"storage_class": "GLACIER", "subtree": {"file_count": 1, "size_bytes": 1000}, "estimated_storage_cost": {"billable_bytes": 41960, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}},
		{"storage_class": "ONEZONE_IA", "subtree": {"file_count": 1, "size_bytes": 50}, "estimated_storage_cost": {"billable_bytes": 131072, "monthly_usd": "0.000001", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}},
		{"subtree": {"file_count": 1, "size_bytes": 3}, "estimated_storage_cost": {"billable_bytes": 0, "unpriced_bytes": 3, "unpriced_objects": 1}}
	]`)

// TestDuAsks is the getUsage du sends for its flags: the depth, --by
// class as depth 0, --sort, --tag and --query as one query, every child
// folder for -o tsv, and, on a terminal without --depth, --by or --sort,
// in table or wide, the largest items at depth 0.
func TestDuAsks(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, tc := range []struct {
		args     []string
		terminal bool
		want     string
	}{
		{[]string{"du", "archive:"}, false, "path=&depth=1"},
		{[]string{"du", "archive:", "-d", "2"}, false, "path=&depth=2"},
		{[]string{"du", "archive:", "--by", "class"}, false, "path=&depth=0"},
		{[]string{"du", "archive:", "--sort", "size"}, false, "path=&depth=1&sort=size"},
		{[]string{"du", "archive:", "--sort", "cost"}, false, "path=&depth=1&sort=cost"},
		{[]string{"du", "archive:", "-t", "owner=ana", "-t", "ext=b o", "-t", "owner=bo", "-q", "ext:csv"}, false,
			"path=&depth=1&query=owner%3A%22ana%22%2C%22bo%22+%22ext%22%3A%22b+o%22+ext%3Acsv"},
		{[]string{"du", "archive:", "-o", "tsv"}, false, "path=&depth=1&all_children=true"},
		{[]string{"du", "archive:", "-o", "json"}, false, "path=&depth=1"},
		{[]string{"du", "archive:"}, true, "path=&depth=0&view=largest"},
		{[]string{"du", "archive:", "-o", "wide"}, true, "path=&depth=0&view=largest"},
		{[]string{"du", "archive:", "--no-header"}, true, "path=&depth=0&view=largest"},
		{[]string{"du", "archive:", "-d", "1"}, true, "path=&depth=1"},
		{[]string{"du", "archive:", "--by", "class"}, true, "path=&depth=0"},
		{[]string{"du", "archive:", "--sort", "size"}, true, "path=&depth=1&sort=size"},
		{[]string{"du", "archive:", "-o", "tsv"}, true, "path=&depth=1&all_children=true"},
		{[]string{"du", "archive:", "-o", "json"}, true, "path=&depth=1"},
	} {
		t.Run(fmt.Sprintf("%v terminal %t", tc.args[2:], tc.terminal), func(t *testing.T) {
			h := thisHost()
			if tc.terminal {
				h = terminalHost(120, 40)
			}
			server, stand := serveRoutes(t, duRoutes(duArchiveRoot))
			runAgainstOn(t, h, server, tc.args...).succeeds(t, tc.args...)
			if got := stand.queries(duUsageOf); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("getUsage queries = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestDuRefusesBeforeAsking refuses, before any getUsage, a query or a tag
// the server would not read, and a filter of a Bucket that is not
// recorded, whose read takes none: the refusal names every flag given.
func TestDuRefusesBeforeAsking(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want commandRun
	}{
		{[]string{"du", "archive:", "-q", "ext:csv path:x"},
			commandRun{exit: 1, stderr: "error: query: path: is not read for files; the request's path says where to look (at character 9)\n"}},
		{[]string{"du", "archive:", "-t", "owner="},
			commandRun{exit: 2, stderr: "error: --tag: a value of \"owner\" is empty\n  see: varve du --help\n"}},
		{[]string{"du", "archive:", "-t", "owner=a\x00b"},
			commandRun{exit: 2, stderr: "error: --tag: a value of \"owner\" holds U+0000\n  see: varve du --help\n"}},
		{[]string{"du", "archive:", "-t", "owner=a\xffb"},
			commandRun{exit: 2, stderr: "error: --tag needs KEY=VALUE, got \"owner=a\\xffb\"\n  see: varve du --help\n"}},
		{[]string{"du", "s3://example-nowhere/", "--anonymous", "--tag", "owner=ana"},
			commandRun{exit: 2, stderr: "error: --tag needs recorded storage\n  see: varve du --help\n"}},
		{[]string{"du", "s3://example-nowhere/", "--anonymous", "--query", "ext:bam"},
			commandRun{exit: 2, stderr: "error: --query needs recorded storage\n  see: varve du --help\n"}},
		{[]string{"du", "s3://example-nowhere/", "--anonymous", "--tag", "owner=ana", "--query", "ext:bam"},
			commandRun{exit: 2, stderr: "error: --tag and --query need recorded storage\n  see: varve du --help\n"}},
	} {
		routes := duRoutes()
		routes["GET /api/v1/storage"] = []standInAnswer{ok(`{"items": [], "next_cursor": null, "total": 0}`)}
		server, stand := serveRoutes(t, routes)
		runAgainst(t, server, tc.args...).check(t, tc.want)
		for _, sent := range stand.sent {
			if strings.Contains(sent.route, "usage") {
				t.Errorf("%q sent %s", tc.args, sent.route)
			}
		}
	}
}

// TestDuPrints is du's rows and notes for each kind of answer, and its
// refusal of a TARGET that is no folder to add up
// (api/v1/spec/cli/commands/du.md, the note of `kind`): a file and a
// symbolic link whatever the coverage, and a path that a complete listing
// lacks; an incomplete listing gives a missing path a row with a warning.
func TestDuPrints(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	zero := `"subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 0}, "children": [], "classes": []`
	workFile := func(path string) standInAnswer {
		return duUsage(duWorkID, path, `"kind": "file", "coverage": "full", "entry": {"size_bytes": 7, "allocated_bytes": 4096}, `+zero)
	}
	workMissing := func(path string) standInAnswer {
		return duUsage(duWorkID, path, `"coverage": "full", `+zero)
	}
	workUnread := duUsage(duWorkID, "closed/b.txt", `"coverage": "truncated", "unread_entries": 1, "unread_entries_only": 1, `+zero)
	archiveObject := func(path string, size int) standInAnswer {
		return duUsage(duArchiveID, path, fmt.Sprintf(`"kind": "object", "coverage": "full", "entry": {"size_bytes": %d}, "subtree": {"file_count": 0, "size_bytes": 0}, "children": [],
			"classes": [{"storage_class": "STANDARD", "subtree": {"file_count": 1, "size_bytes": %d}, "estimated_storage_cost": {"billable_bytes": %d, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}}]`, size, size, size))
	}
	archiveMissing := func(path, coverage string) standInAnswer {
		return duUsage(duArchiveID, path, `"coverage": "`+coverage+`", "subtree": {"file_count": 0, "size_bytes": 0}, "children": [], "classes": [],
			"pricing": {"currency": "USD", "dimensions": {}, "price_basis": "provider", "rates_as_of": "2026-11-24", "region": "us-east-1", "service": "aws-s3"},
			"estimated_storage_cost": {"billable_bytes": 0, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}`)
	}
	archiveIA := duUsage(duArchiveID, "ia/", `"kind": "prefix", "coverage": "full", "subtree": {"file_count": 5, "size_bytes": 332582}, "children": [],
		"pricing": {"currency": "USD", "dimensions": {}, "price_basis": "provider", "rates_as_of": "2026-11-24", "region": "us-east-1", "service": "aws-s3"},
		"estimated_storage_cost": {"billable_bytes": 593716, "monthly_usd": "0.000007", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0},
		"classes": [
			{"storage_class": "STANDARD_IA", "subtree": {"file_count": 4, "size_bytes": 332082}, "estimated_storage_cost": {"billable_bytes": 593216, "monthly_usd": "0.000007", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}},
			{"storage_class": "STANDARD", "subtree": {"file_count": 1, "size_bytes": 500}, "estimated_storage_cost": {"billable_bytes": 500, "monthly_usd": "0.000000", "price_basis": "provider", "unpriced_bytes": 0, "unpriced_objects": 0}}
		]`)
	const usageHeader = "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n"
	const classHeader = "storage_class\tfile_count\tsize_bytes\tmonthly_usd\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\n"

	for _, tc := range []struct {
		name  string
		usage standInAnswer
		args  []string
		want  commandRun
	}{
		{"default depth", duArchiveRoot, []string{"du", "archive:"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH      FILES       SIZE  COST/MO\n" +
				"archive:     12  327.8 KiB      ≥$0\n" +
				"ia/           5  324.8 KiB      <$1\n" +
				"mixed/        3    1.0 KiB      ≥$0\n" +
				"keep/         2       10 B      <$1\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n" +
				"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n" +
				"  to see them by row: -o wide\n",
		}},
		{"by class", duArchiveRoot, []string{"du", "archive:", "--by", "class"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"CLASS        FILES       SIZE  COST/MO\n" +
				"STANDARD_IA      6  324.3 KiB      <$1\n" +
				"STANDARD         3    2.5 KiB      <$1\n" +
				"GLACIER          1     1000 B      <$1\n" +
				"ONEZONE_IA       1       50 B      <$1\n" +
				"—                1        3 B        —\n",
			stderr: "note: 1 folder marker under archive: is counted in FILES\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: 1 file, 3 B under archive: have no price and are not in COST/MO\n" +
				"  to see them by row: -o wide\n",
		}},
		{"tsv", duArchiveRoot, []string{"du", "archive:", "-o", "tsv"}, commandRun{
			stdout: "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\t\t12\t335650\t0.000012\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t1\t3\tprovider\t0\t0\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\tia/\t5\t332582\t0.000007\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t0\t0\tprovider\t0\t0\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\tmixed/\t3\t1053\t0.000002\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t1\t3\tprovider\t0\t0\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\tkeep/\t2\t10\t0.000002\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t0\t0\tprovider\t0\t0\n",
		}},
		{"json", duArchiveRoot, []string{"du", "archive:", "-o", "json"}, commandRun{}},

		{"a file", workFile("data/a.txt"), []string{"du", "work:data/a.txt"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: work:data/a.txt is a file (4.0 KiB on disk), not a folder\n" +
				"  to see it in its folder: varve ls work:data\n",
		}},
		{"a file by class", workFile("top.txt"), []string{"du", "work:top.txt", "--by", "class"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: work:top.txt is a file (4.0 KiB on disk), not a folder\n" +
				"  to see it in its folder: varve ls work:\n",
		}},
		{"a file in tsv", workFile("data/a.txt"), []string{"du", "work:data/a.txt", "-o", "tsv"}, commandRun{
			exit:   1,
			stdout: "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n",
			stderr: "error: work:data/a.txt is a file (4.0 KiB on disk), not a folder\n" +
				"  to see it in its folder: varve ls work:data\n",
		}},
		{"a file in json", workFile("data/a.txt"), []string{"du", "work:data/a.txt", "-o", "json"}, commandRun{exit: 1}},
		{"a symbolic link", duUsage(duWorkID, "link", `"kind": "symlink", "coverage": "full", `+zero), []string{"du", "work:link"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: work:link is a symbolic link, and Varve does not follow links\n" +
				"  to see it in its folder: varve ls work:\n",
		}},
		{"a path not in the listing", workMissing("data/nothing"), []string{"du", "work:data/nothing"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: no such path in this inventory: work:data/nothing\n" +
				"  to see what is there: varve ls work:data\n",
		}},
		{"a path below one not in the listing", workMissing("nothing/below"), []string{"du", "work:nothing/below"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: no such path in this inventory: work:nothing/below\n" +
				"  to see what is there: varve ls work:nothing\n",
		}},
		{"an empty folder", duUsage(duWorkID, "hollow", `"kind": "directory", "coverage": "full", "subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 4096}, "children": [], "classes": []`), []string{"du", "work:hollow", "-d", "0"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH         FILES  ON DISK\n" +
				"work:hollow      0  4.0 KiB\n",
		}},
		{"an empty folder in tsv", duUsage(duWorkID, "hollow", `"kind": "directory", "coverage": "full", "subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 4096}, "children": [], "classes": []`), []string{"du", "work:hollow", "-d", "0", "-o", "tsv"}, commandRun{
			stdout: "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n" +
				"fs_d6jc2s8fctc5g3p2m7g0\thollow\t0\t0\t\\N\t2026-11-29T09:06:00.000000000Z\t4096\tfull\t\\N\t\\N\t\\N\t0\t0\n",
		}},
		{"a path not in an incomplete listing", workUnread, []string{"du", "work:closed/b.txt", "-d", "0"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH               FILES  ON DISK\n" +
				"work:closed/b.txt      0      0 B\n",
			stderr: "note: 1 entry could not be read in this inventory\n" +
				"warning: work:closed/b.txt is not in this inventory, which is incomplete: it may be missing, or in what the listing left out\n",
		}},
		{"a path not in an incomplete listing by class", workUnread, []string{"du", "work:closed/b.txt", "--by", "class"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "note: 1 entry could not be read in this inventory\n" +
				"warning: work:closed/b.txt is not in this inventory, which is incomplete: it may be missing, or in what the listing left out\n",
		}},
		{"a path not in an incomplete listing by class in tsv", workUnread, []string{"du", "work:closed/b.txt", "--by", "class", "-o", "tsv"}, commandRun{
			stdout: "storage_class\tfile_count\tsize_bytes\tmonthly_usd\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\n",
		}},
		{"a path not in an incomplete listing by class in tsv without a header", workUnread, []string{"du", "work:closed/b.txt", "--by", "class", "-o", "tsv", "--no-header"}, commandRun{}},

		{"a key prefix", archiveIA, []string{"du", "archive:ia/", "-d", "0"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH         FILES       SIZE  COST/MO\n" +
				"archive:ia/      5  324.8 KiB      <$1\n",
			stderr: "note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n",
		}},
		{"a key that names a prefix", archiveIA, []string{"du", "archive:ia", "-d", "0"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH         FILES       SIZE  COST/MO\n" +
				"archive:ia/      5  324.8 KiB      <$1\n",
			stderr: "note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n",
		}},
		{"a key prefix no key begins with", archiveMissing("nothing/", "full"), []string{"du", "archive:nothing/"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: no such path in this inventory: archive:nothing/\n" +
				"  to see what is there: varve ls archive:\n",
		}},
		{"a key prefix below one no key begins with", archiveMissing("ia/nothing/", "full"), []string{"du", "archive:ia/nothing/"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: no such path in this inventory: archive:ia/nothing/\n" +
				"  to see what is there: varve ls archive:ia/\n",
		}},
		{"a Bucket object", archiveObject("top.txt", 2000), []string{"du", "archive:top.txt"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: archive:top.txt is a file (2.0 KiB), not a folder\n" +
				"  to see it in its folder: varve ls archive:\n",
		}},
		{"a Bucket object in a folder", archiveObject("ia/exact", 1024), []string{"du", "archive:ia/exact"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: archive:ia/exact is a file (1.0 KiB), not a folder\n" +
				"  to see it in its folder: varve ls archive:ia/\n",
		}},
		{"a Bucket object by class", archiveObject("top.txt", 2000), []string{"du", "archive:top.txt", "--by", "class"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: archive:top.txt is a file (2.0 KiB), not a folder\n" +
				"  to see it in its folder: varve ls archive:\n",
		}},
		{"a Bucket object of an incomplete listing", duUsage(duArchiveID, "top.txt", `"kind": "object", "coverage": "truncated", "entry": {"size_bytes": 2000}, "subtree": {"file_count": 0, "size_bytes": 0}, "children": [], "classes": []`), []string{"du", "archive:top.txt", "-d", "0"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: archive:top.txt is a file (2.0 KiB), not a folder\n" +
				"  to see it in its folder: varve ls archive:\n",
		}},
		{"a Bucket object in tsv", archiveObject("top.txt", 2000), []string{"du", "archive:top.txt", "-o", "tsv"}, commandRun{
			exit:   1,
			stdout: "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n",
			stderr: "error: archive:top.txt is a file (2.0 KiB), not a folder\n" +
				"  to see it in its folder: varve ls archive:\n",
		}},
		{"a Bucket object in json", archiveObject("top.txt", 2000), []string{"du", "archive:top.txt", "-o", "json"}, commandRun{exit: 1}},
		{"a folder the answer leaves out in tsv", duUsage(duArchiveID, "", `"kind": "prefix", "coverage": "full", "classes": [],
			"subtree": {"file_count": 10, "size_bytes": 100},
			"children": [
				{"path": "a/", "display_name": "a/", "kind": "prefix", "subtree": {"file_count": 6, "size_bytes": 60}, "children": []},
				{"path": "b/", "display_name": "b/", "kind": "prefix", "subtree": {"file_count": 3, "size_bytes": 30}, "children": []}
			],
			"children_left_out": {"folder_count": 1, "subtree": {"file_count": 1, "size_bytes": 10}}`), []string{"du", "archive:", "-d", "1", "-o", "tsv"}, commandRun{
			exit: 1,
			stdout: "storage_id\tpath\tfile_count\tsize_bytes\tmonthly_usd\tobserved_at\tallocated_bytes\tcoverage\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\t\t10\t100\t\\N\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t\\N\t\\N\t\\N\t0\t0\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\ta/\t6\t60\t\\N\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t\\N\t\\N\t\\N\t0\t0\n" +
				"bk_d6jc2u0fctc5g3p2m7hg\tb/\t3\t30\t\\N\t2026-11-29T09:06:00.000000000Z\t\\N\tfull\t\\N\t\\N\t\\N\t0\t0\n",
			stderr: "error: archive: has 1 more folder that this answer does not list: its stored totals name the largest\n" +
				"  to list every folder by name: varve ls --all -o tsv archive:\n",
		}},
		{"a path counted whole", duUsage(duArchiveID, "big/", `"kind": "prefix", "coverage": "full", "totals_only": true, "classes": [], "children": [],
			"subtree": {"file_count": 10, "size_bytes": 100}`), []string{"du", "archive:big/"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH          FILES   SIZE\n" +
				"archive:big/     10  100 B\n",
			stderr: "note: archive:big/ is counted whole, from the stored totals of the registered path above it: its folders and the files directly in it are not listed\n" +
				"  to list them: varve inventory analyze archive\n",
		}},
		{"a Bucket key not in the listing", archiveMissing("missing", "full"), []string{"du", "archive:missing"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: no such path in this inventory: archive:missing\n" +
				"  to see what is there: varve ls archive:\n",
		}},
		{"a Bucket key in a folder not in the listing", archiveMissing("ia/missing", "full"), []string{"du", "archive:ia/missing"}, commandRun{
			exit:   1,
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n",
			stderr: "error: no such path in this inventory: archive:ia/missing\n" +
				"  to see what is there: varve ls archive:ia/\n",
		}},
		{"a Bucket key not in an incomplete listing", archiveMissing("missing", "truncated"), []string{"du", "archive:missing", "-d", "0"}, commandRun{
			stdout: "Inventory as of 2026-11-29 09:06 UTC · @AGE@\n" +
				"PATH             FILES  SIZE  COST/MO\n" +
				"archive:missing     ≥0  ≥0 B      ≥$0\n",
			stderr: "warning: the listing is not complete\n" +
				"warning: archive:missing is not in this inventory, which is incomplete: it may be missing, or in what the listing left out\n" +
				"note: Estimated at 2026-11-24 list prices, in USD; bills and savings may differ.\n" +
				"note: ≥ covers only the priced part at the rates used.\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, duRoutes(tc.usage))
			got := runAgainst(t, server, tc.args...)
			if slices.Contains(tc.args, "json") {
				// -o json prints the answer as it is.
				if !sameJSON(t, got.stdout, tc.usage.body) {
					t.Errorf("stdout = %s, want the answer %s", got.stdout, tc.usage.body)
				}
				got.stdout = ""
			}
			tc.want.stdout = withInventoryAge(tc.want.stdout, got.stdout)
			got.check(t, tc.want)
		})
	}
}

// TestDuReadsLiveWithoutAnInventory reads a Bucket that has no inventory
// in use live, and says how to allow it where live reads are off.
func TestDuReadsLiveWithoutAnInventory(t *testing.T) {
	routes := duRoutes(refusal(http.StatusConflict, "INVENTORY_REQUIRED", `{"reason": "live_listing_off", "storage_id": "`+duArchiveID+`"}`))
	routes["GET /api/v1/storage/archive"] = []standInAnswer{ok(standInArchive)}
	server, stand := serveRoutes(t, routes)

	runAgainst(t, server, "du", "archive:").check(t, commandRun{
		exit:   1,
		stderr: "error: archive is not read live\n  to allow live reads: varve storage edit archive --live-listing\n",
	})
	if asked := stand.queries(duUsageOf); !slices.Equal(asked, []string{"path=&source=live&depth=1"}) {
		t.Errorf("du asked %q, want a live read", asked)
	}
}

// TestLiveReadOfAMissingKey says that a Bucket has nothing at the key a live
// read took as typed, and gives the same read of the key prefix and the
// folder above, each with the flags that reach a Bucket read without
// credentials.
func TestLiveReadOfAMissingKey(t *testing.T) {
	const missing = `"kind":null,"path":"runs/42","coverage":"full","subtree":{"file_count":0,"size_bytes":0},"children":[]`
	notAPrefix := refusal(http.StatusBadRequest, "INVALID_PATH", `{"path":"runs/42"}`)
	routes := map[string][]standInAnswer{
		"GET /api/v1/storage":                             {ok(`{"items":[],"next_cursor":null,"total":0}`)},
		"GET /api/v1/storage/archive":                     {ok(standInArchive)},
		"GET /api/v1/storage/" + duArchiveID:              {ok(standInArchive)},
		"GET /api/v1/storage/" + duArchiveID + "/usage":   {ok(`{"storage_id":"` + duArchiveID + `","inventory_id":null,"observed_at":"` + duListed + `",` + missing + `}`)},
		"GET /api/v1/storage/" + duArchiveID + "/entries": {notAPrefix},
		"GET /api/v1/public-bucket/usage":                 {ok(`{"uri":"s3://pub","options":{"region":"eu-west-1"},"observed_at":"` + duListed + `",` + missing + `}`)},
		"GET /api/v1/public-bucket/entries":               {notAPrefix},
	}
	server, _ := serveRoutes(t, routes)

	for _, tc := range []struct{ line, stderr string }{
		{"du archive:runs/42 --live", "error: no such path in this Bucket: archive:runs/42\n" +
			"  to read it as a key prefix: varve du --live archive:runs/42/\n" +
			"  to see what is there: varve ls --live archive:runs/\n"},
		{"ls archive:runs/42 --live", "error: the server's own words\n" +
			"  to read it as a key prefix: varve ls --live archive:runs/42/\n"},
		{"du s3://pub/runs/42 --anonymous", "error: no such path in this Bucket: s3://pub/runs/42\n" +
			"  to read it as a key prefix: varve du --anonymous s3://pub/runs/42/\n" +
			"  to see what is there: varve ls --anonymous s3://pub/runs/\n"},
		{"du s3://pub/runs/42 --anonymous --s3-region eu-west-1", "error: no such path in this Bucket: s3://pub/runs/42\n" +
			"  to read it as a key prefix: varve du --anonymous --s3-region eu-west-1 s3://pub/runs/42/\n" +
			"  to see what is there: varve ls --anonymous --s3-region eu-west-1 s3://pub/runs/\n"},
		{"ls s3://pub/runs/42 --anonymous --s3-region eu-west-1", "error: the server's own words\n" +
			"  to read it as a key prefix: varve ls --anonymous --s3-region eu-west-1 s3://pub/runs/42/\n"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			got := runAgainst(t, server, strings.Fields(tc.line)...)
			if got.exit != 1 || got.stderr != tc.stderr {
				t.Errorf("exit %d, stderr:\n%swant exit 1:\n%s", got.exit, got.stderr, tc.stderr)
			}
		})
	}
}

// TestDuDatesNewerRows says once, on the source line of the fixed table,
// that some rows shown draw on a read newer than the listing, and dates
// every row in OBSERVED, a pipe and a terminal alike; rows two levels
// down print their path relative to TARGET. Rows that are not shown, or
// rows of classes, date nothing. TSV dates each row.
func TestDuDatesNewerRows(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	const refreshed = "2026-11-29T10:00:00.000000000Z"
	const note = " (some rows are newer)"
	workRoot := duUsage(duWorkID, "", `"kind": "directory", "coverage": "full", "row_observed_at": "`+duListed+`", "classes": [],
		"subtree": {"file_count": 3, "size_bytes": 22, "allocated_bytes": 28672},
		"children": [
			{"path": "data", "display_name": "data", "kind": "directory", "observed_at": "`+refreshed+`", "subtree": {"file_count": 2, "size_bytes": 15, "allocated_bytes": 16384},
				"children": [{"path": "data/new", "display_name": "new", "kind": "directory", "observed_at": "`+refreshed+`", "subtree": {"file_count": 1, "size_bytes": 8, "allocated_bytes": 8192}, "children": []}]},
			{"path": "hollow", "display_name": "hollow", "kind": "directory", "observed_at": "`+duListed+`", "subtree": {"file_count": 0, "size_bytes": 0, "allocated_bytes": 4096}, "children": []}
		]`)
	workTop := duUsage(duWorkID, "", `"kind": "directory", "coverage": "full", "row_observed_at": "`+duListed+`", "classes": [], "children": [],
		"subtree": {"file_count": 3, "size_bytes": 22, "allocated_bytes": 28672}`)
	workNew := duUsage(duWorkID, "data/new", `"kind": "directory", "coverage": "full", "row_observed_at": "`+refreshed+`", "classes": [], "children": [],
		"subtree": {"file_count": 1, "size_bytes": 8, "allocated_bytes": 8192}`)
	archiveRoot := duUsage(duArchiveID, "", `"kind": "prefix", "coverage": "full", "row_observed_at": "`+duListed+`",
		"subtree": {"file_count": 4, "size_bytes": 5121},
		"classes": [{"storage_class": "STANDARD", "subtree": {"file_count": 4, "size_bytes": 5121}, "estimated_storage_cost": {"billable_bytes": 5121, "unpriced_bytes": 0, "unpriced_objects": 0}}],
		"children": [
			{"path": "fresh/", "display_name": "fresh/", "kind": "prefix", "observed_at": "`+refreshed+`", "subtree": {"file_count": 2, "size_bytes": 4096}, "children": []},
			{"path": "older/", "display_name": "older/", "kind": "prefix", "observed_at": "`+duListed+`", "subtree": {"file_count": 1, "size_bytes": 1024}, "children": []},
			{"path": "tiny/", "display_name": "tiny/", "kind": "prefix", "observed_at": "`+duListed+`", "subtree": {"file_count": 1, "size_bytes": 1}, "children": []}
		]`)
	archiveFresh := duUsage(duArchiveID, "fresh/", `"kind": "prefix", "coverage": "full", "row_observed_at": "`+refreshed+`", "children": [],
		"subtree": {"file_count": 2, "size_bytes": 4096},
		"classes": [{"storage_class": "STANDARD", "subtree": {"file_count": 2, "size_bytes": 4096}, "estimated_storage_cost": {"billable_bytes": 4096, "unpriced_bytes": 0, "unpriced_objects": 0}}]`)
	ages := regexp.MustCompile(`[0-9]+[smhd] ago`)

	for _, tc := range []struct {
		usage standInAnswer
		args  []string
		newer bool
		row   string
	}{
		{workRoot, []string{"du", "work:", "-d", "2"}, true, `(?m)^data/new +1 `},
		{workNew, []string{"du", "work:data/new", "-d", "2"}, true, `(?m)^work:data/new +1 `},
		{workTop, []string{"du", "work:", "-d", "0"}, false, `(?m)^work: +3 `},
		{archiveRoot, []string{"du", "archive:", "-d", "1"}, true, `(?m)^fresh/ +2 `},
		{archiveFresh, []string{"du", "archive:fresh/", "--by", "class"}, false, `(?m)^STANDARD +2 `},
	} {
		server, _ := serveRoutes(t, duRoutes(tc.usage))
		piped := runAgainst(t, server, tc.args...).succeeds(t, tc.args...)
		shown := runAgainstOn(t, terminalHost(120, 40), server, tc.args...).succeeds(t, tc.args...)

		lines := strings.Split(piped, "\n")
		dated := strings.HasSuffix(lines[0], note) && strings.Count(piped, note) == 1 && strings.Contains(lines[1], "OBSERVED")
		undated := !strings.Contains(piped, note) && !strings.Contains(piped, "OBSERVED")
		if !strings.HasPrefix(lines[0], "Inventory as of ") || tc.newer && !dated || !tc.newer && !undated || !regexp.MustCompile(tc.row).MatchString(piped) {
			t.Errorf("%q: newer rows %t, want the row %s:\n%s", tc.args, tc.newer, tc.row, piped)
		}
		if ages.ReplaceAllString(shown, "AGE") != ages.ReplaceAllString(piped, "AGE") {
			t.Errorf("%q: a terminal shows:\n%s\na pipe receives:\n%s", tc.args, shown, piped)
		}
	}

	server, _ := serveRoutes(t, duRoutes(workNew))
	tsv := runAgainst(t, server, "du", "work:data/new", "-d", "0", "-o", "tsv").succeeds(t)
	if !strings.Contains(tsv, "\tdata/new\t1\t8\t\\N\t"+refreshed+"\t") {
		t.Errorf("tsv = %q, want the row dated %s", tsv, refreshed)
	}
}

// TestDuReadsTheFoldersWhenTheViewIsRefused asks du on a terminal of a
// server that refuses the largest view: as a read-only server does, or as
// needing every file, or more folders than a read holds. du asks again for
// the folders, depth 1 with no view, prints them and, after them, says
// why, of the path the answer is for.
func TestDuReadsTheFoldersWhenTheViewIsRefused(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	ia := duUsage(duArchiveID, "ia/", `"kind": "prefix", "coverage": "full", "classes": [], "subtree": {"file_count": 9, "size_bytes": 90},
		"children": [{"path": "ia/a/", "display_name": "ia/a/", "kind": "prefix", "subtree": {"file_count": 6, "size_bytes": 60}, "children": []}]`)
	for _, tc := range []struct {
		refusal standInAnswer
		note    string
	}{
		{refusal(http.StatusBadRequest, "INVALID_REQUEST", `{"field": "view"}`),
			"note: this server does not give the largest items under archive:ia/; these are its folders\n"},
		{refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"reason": "detail_not_stored", "limit_files": 1000000}`),
			"note: the largest items under archive:ia/ need each file, and it holds more than 1,000,000; these are its folders\n"},
		{refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"reason": "many_folders", "limit_files": 100000000, "limit_folders": 1000000}`),
			"note: the largest items under archive:ia/ need more folders than a read holds, 1,000,000; these are its folders\n"},
	} {
		server, stand := serveRoutes(t, duRoutes(tc.refusal, ia))
		got := runAgainstOn(t, terminalHost(100, 40), server, "du", "archive:ia")
		if got.exit != 0 || !strings.Contains(got.stdout, "\na/ ") || got.stderr != tc.note {
			t.Errorf("du = %+v, want the folders and the note %q", got, tc.note)
		}
		if asked := stand.queries(duUsageOf); !slices.Equal(asked, []string{"path=ia&depth=0&view=largest", "path=ia&depth=1"}) {
			t.Errorf("du asked %q, want the largest view and then depth 1 with no view", asked)
		}

		// On one terminal the note follows the folders it explains.
		var screen bytes.Buffer
		server, _ = serveRoutes(t, duRoutes(tc.refusal, ia))
		t.Setenv("VARVE_ENDPOINT", server.URL)
		if exit := Run(t.Context(), newRoot(terminalHost(100, 40), nil, nil, &screen, &screen, BuildInfo{}, Runners{}), []string{"du", "archive:ia"}); exit != 0 {
			t.Fatalf("du exited %d: %s", exit, &screen)
		}
		if note, folders := strings.Index(screen.String(), tc.note), strings.Index(screen.String(), "archive:ia/"); folders < 0 || note < folders {
			t.Errorf("terminal = %q, want the note after the folders", &screen)
		}
	}
}

// TestDuFolderLimitSteps prints USAGE_READ_LIMIT of many folders with the
// steps that answer whatever the folders hold, from the refusal alone,
// with no second getUsage; a TARGET that begins with a dash follows every
// flag, after "--", so the line can be pasted as it is.
func TestDuFolderLimitSteps(t *testing.T) {
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_PATH_MAP", filepath.Join(working, "-data")+"=archive:data/")
	limit := refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"storage_id": "`+duArchiveID+`", "path": "data/", "limit_folders": 300000, "reason": "many_folders"}`)
	for _, tc := range []struct {
		args   []string
		stderr string
	}{
		{[]string{"du", "--", "-data/"}, "error: archive:data/ has more folders than a read holds, 300,000 at once\n" +
			"  to list its folders by name: varve ls -- -data/\n" +
			"  to see its totals alone: varve du --depth 0 -- -data/\n"},
		{[]string{"du", "--depth", "2", "archive:data/"}, "error: archive:data/ has more folders within 2 levels than a read holds, 300,000 at once\n" +
			"  to list its folders by name: varve ls archive:data/\n" +
			"  to see its totals alone: varve du archive:data/ --depth 0\n"},
	} {
		server, stand := serveRoutes(t, duRoutes(limit))
		runAgainst(t, server, tc.args...).check(t, commandRun{stderr: tc.stderr, exit: 1})
		if asked := stand.queries(duUsageOf); len(asked) != 1 {
			t.Errorf("%q asked for usage %d times, want once", tc.args, len(asked))
		}
	}
}

// TestDuMarksAnUnreadableFolder reads live a folder that holds a child the
// user cannot read: its row says it is unreadable, never 0 B, and one note
// counts it.
func TestDuMarksAnUnreadableFolder(t *testing.T) {
	work := filesystemFixture("/mnt/work", new("work"))
	work.LiveListing = true
	routes := filesystemRoutes(t, work)
	routes["GET /api/v1/storage/work"] = []standInAnswer{fixtureAnswer(t, http.StatusOK, work)}
	routes["GET /api/v1/storage/"+work.ID+"/usage"] = []standInAnswer{ok(`{"storage_id": "` + work.ID + `", "path": "data", "kind": "directory", "observed_at": "2026-11-29T09:06:00.000000000Z",
		"coverage": "truncated", "unread_entries": 1, "unread_entries_only": 1, "classes": [],
		"subtree": {"allocated_bytes": 16384, "file_count": 1, "size_bytes": 6},
		"children": [
			{"path": "data/open", "display_name": "open", "kind": "directory", "subtree": {"allocated_bytes": 8192, "file_count": 1, "size_bytes": 6}, "children": []},
			{"path": "data/locked", "display_name": "locked", "kind": "directory", "issue": "permission_denied", "subtree": {"allocated_bytes": 4096, "file_count": 0, "size_bytes": 0}, "children": []}
		]}`)}
	server, stand := serveRoutes(t, routes)

	runAgainst(t, server, "du", "work:data", "--live", "-o", "wide").check(t, commandRun{
		stdout: "Listed live at 09:06 UTC\n" +
			"PATH       FILES     ON DISK        SIZE  COVERAGE   UNPRICED\n" +
			"work:data      1    16.0 KiB         6 B  truncated  \n" +
			"open           1     8.0 KiB         6 B  truncated  \n" +
			"locked         0  unreadable  unreadable  truncated  \n",
		stderr: "note: 1 entry could not be read\n",
	})
	if asked := stand.queries("GET /api/v1/storage/" + work.ID + "/usage"); !slices.Equal(asked, []string{"path=data&source=live&depth=1"}) {
		t.Errorf("du asked %q, want a live read", asked)
	}
}

// TestDuAnswersFromTheRecord checks the server's answers to du through the
// local client, where no test of internal/service holds the rule: what
// getUsage answers for a Filesystem path that is no folder, an empty
// folder, a path an incomplete listing lacks, the totals of a Bucket's
// inventory, the largest items of an object, and the times of rows read
// after the listing. It belongs in internal/service and is kept here until
// it moves.
func TestDuAnswersFromTheRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Filesystem on Windows waits for its lister")
	}
	t.Setenv("VARVE_ENDPOINT", "")
	t.Setenv("VARVE_OUTPUT", "")
	t.Setenv("VARVE_PATH_MAP", "")
	// Each temporary folder is the top of its own mount, so that it is
	// added as a Filesystem of its own and its listing is of it alone.
	record := newTestRecord(t)
	record.locateMount = func(_ context.Context, directory string) (mounts.Location, error) {
		return mounts.Location{Point: directory}, nil
	}
	usage := func(t *testing.T, args ...string) (int, apiv1.PathUsage) {
		t.Helper()
		got := record.run(t, append([]string{"du", "-o", "json"}, args...)...)
		var answer apiv1.PathUsage
		if err := json.Unmarshal([]byte(got.stdout), &answer); err != nil || got.stderr != "" {
			t.Fatalf("du %v -o json: %+v: %v", args, got, err)
		}
		return got.exit, answer
	}
	largest := func(t *testing.T, storage, path string) apiv1.GetUsageResponse {
		t.Helper()
		client, closeRecord, err := record.connect(record.openReadBackend)(t.Context(), func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = closeRecord() }()
		params := apiv1.GetUsageParams{View: new(apiv1.UsageViewLargest)}
		if path != "" {
			params.Path, params.Depth = &path, new(0)
		}
		response, err := client.GetUsageWithResponse(t.Context(), storage, &params)
		if err != nil || response.JSON200 == nil || response.JSON200.Largest == nil {
			t.Fatalf("%s:%s view=largest: %v %s", storage, path, err, response.Body)
		}
		return *response
	}

	work := testtemp.ResolvedDir(t)
	writeDuFile(t, filepath.Join(work, "top.txt"), "direct\n")
	writeDuFile(t, filepath.Join(work, "data", "a.txt"), "seven b")
	if err := os.Mkdir(filepath.Join(work, "hollow"), 0o755); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, "top.txt", filepath.Join(work, "link"))
	record.must(t, "storage", "add", work, "--slug", "work")
	record.must(t, "inventory", "create", "work")

	t.Run("a Filesystem path that is no folder", func(t *testing.T) {
		exit, file := usage(t, "work:data/a.txt")
		if exit != 1 || file.Kind == nil || *file.Kind != apiv1.EntryKindFile || file.Entry == nil || file.Entry.SizeBytes == nil || *file.Entry.SizeBytes != 7 ||
			file.Entry.AllocatedBytes == nil || file.Subtree.FileCount == nil || *file.Subtree.FileCount != 0 {
			t.Errorf("a file: exit %d, answer %+v", exit, file)
		}
		if exit, link := usage(t, "work:link"); exit != 1 || link.Kind == nil || *link.Kind != apiv1.EntryKindSymlink {
			t.Errorf("a symbolic link: exit %d, answer %+v", exit, link)
		}
		if exit, missing := usage(t, "work:data/nothing"); exit != 1 || missing.Kind != nil || missing.Coverage != apiv1.CoverageFull {
			t.Errorf("a path not in the listing: exit %d, answer %+v", exit, missing)
		}
	})

	t.Run("an empty folder", func(t *testing.T) {
		exit, hollow := usage(t, "work:hollow", "-d", "0")
		if exit != 0 || hollow.Kind == nil || *hollow.Kind != apiv1.EntryKindDirectory || hollow.Subtree.FileCount == nil || *hollow.Subtree.FileCount != 0 || hollow.Subtree.AllocatedBytes == nil {
			t.Errorf("an empty folder must report zero files and its directory allocation: exit %d, answer %+v", exit, hollow)
		}
	})

	t.Run("row times in a refreshed range", func(t *testing.T) {
		record.must(t, "register", "work:data", "--no-refresh")
		writeDuFile(t, filepath.Join(work, "data", "new", "b.txt"), "new file")
		var refresh apiv1.RefreshResult
		if err := json.Unmarshal([]byte(record.must(t, "refresh", "work:data", "-o", "json")), &refresh); err != nil {
			t.Fatal(err)
		}

		_, root := usage(t, "work:", "-d", "2")
		_, selected := usage(t, "work:data/new", "-d", "2")
		check := func(label string, got *apiv1.Timestamp, want time.Time) {
			t.Helper()
			if got == nil || !got.Equal(want) {
				t.Errorf("%s observed at %v, want %v", label, got, want)
			}
		}
		listed, refreshed := root.ObservedAt.Time, refresh.ObservedAt.Time
		if !refreshed.After(listed) {
			t.Fatalf("refreshed at %v, want later than the listing at %v", refreshed, listed)
		}
		check("selected row", selected.RowObservedAt, refreshed)
		check("root", root.RowObservedAt, listed)
		check("selected listing", &selected.ObservedAt, listed)
		if len(root.Children) != 2 {
			t.Fatalf("root children = %+v", root.Children)
		}
		for _, child := range root.Children {
			switch child.DisplayName {
			case "data":
				check("refreshed child", child.ObservedAt, refreshed)
				if len(child.Children) != 1 || child.Children[0].DisplayName != "new" {
					t.Fatalf("refreshed subtree = %+v", child.Children)
				}
				check("nested child", child.Children[0].ObservedAt, refreshed)
			case "hollow":
				check("sibling", child.ObservedAt, listed)
			default:
				t.Fatalf("unexpected root child %+v", child)
			}
		}

		var foundFile bool
		for _, entry := range *largest(t, "work", "").JSON200.Largest {
			if entry.Kind == apiv1.EntryKindFile {
				foundFile = true
				if entry.ObservedAt != nil {
					t.Errorf("largest file %q has observed_at %v, want it absent", entry.Path, entry.ObservedAt)
				}
			}
		}
		if !foundFile {
			t.Error("Filesystem largest view contains no file entries")
		}
	})

	t.Run("a path not in an incomplete listing", func(t *testing.T) {
		partial := testtemp.ResolvedDir(t)
		writeDuFile(t, filepath.Join(partial, "a.txt"), "a")
		closed := filepath.Join(partial, "closed")
		writeDuFile(t, filepath.Join(closed, "b.txt"), "b")
		testtemp.Unreadable(t, closed)
		record.must(t, "storage", "add", partial, "--slug", "partial")
		record.must(t, "inventory", "create", "partial")

		exit, missing := usage(t, "partial:closed/b.txt", "-d", "0")
		if exit != 0 || missing.Kind != nil || missing.Coverage != apiv1.CoverageTruncated || missing.UnreadEntriesOnly == nil || *missing.UnreadEntriesOnly != 1 {
			t.Errorf("exit %d, answer %+v; want no kind, coverage truncated by 1 unread entry", exit, missing)
		}
		if exit, file := usage(t, "partial:a.txt"); exit != 1 || file.Kind == nil || *file.Kind != apiv1.EntryKindFile {
			t.Errorf("a file of an incomplete listing: exit %d, answer %+v", exit, file)
		}
	})

	var added apiv1.CreateStorageResult
	if err := json.Unmarshal([]byte(record.must(t, "storage", "add", "s3://fixture-bucket", "--slug", "archive", "--s3-region", "us-east-1", "-o", "json")), &added); err != nil {
		t.Fatal(err)
	}
	bucketID, err := extid.Parse(added.Storage.ID)
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: bucketID}
	// The production import's fixture, with a classless object.
	fixture, err := filepath.Abs("../swathtest/testdata/s3-classes")
	if err != nil {
		t.Fatal(err)
	}
	if err := useFixture(t.Context(), record.home, bucket, fixture); err != nil {
		t.Fatal(err)
	}

	t.Run("the totals of a Bucket's inventory", func(t *testing.T) {
		exit, root := usage(t, "archive:", "-d", "0")
		cost := root.EstimatedStorageCost
		if exit != 0 || root.Subtree.FileCount == nil || *root.Subtree.FileCount != 12 || root.Subtree.SizeBytes == nil || *root.Subtree.SizeBytes != 335650 ||
			len(root.Children) != 0 || len(root.Classes) != 5 || cost == nil || cost.UnpricedObjects != 1 || cost.PriceBasis == nil || *cost.PriceBasis != apiv1.PriceBasisProvider {
			t.Errorf("exit %d, answer %+v", exit, root)
		}
	})

	t.Run("the largest items of an object", func(t *testing.T) {
		answer := largest(t, bucket.String(), "top.txt").JSON200
		if len(*answer.Largest) != 0 || answer.Kind == nil || *answer.Kind != apiv1.EntryKindObject {
			t.Errorf("view=largest of an object = %+v, want no items", answer)
		}
	})

	t.Run("a Bucket key not in an incomplete listing", func(t *testing.T) {
		// The record keeps one inventory of a location and a manifest: the
		// truncated one is of a copy.
		copied := testtemp.ResolvedDir(t)
		if err := os.CopyFS(copied, os.DirFS(fixture)); err != nil {
			t.Fatal(err)
		}
		if err := useFixtureCoverage(t.Context(), record.home, bucket, copied, storage.InventoryCoverageTruncated); err != nil {
			t.Fatal(err)
		}
		if exit, missing := usage(t, "archive:missing", "-d", "0"); exit != 0 || missing.Kind != nil || missing.Coverage != apiv1.CoverageTruncated {
			t.Errorf("exit %d, answer %+v; want no kind and coverage truncated", exit, missing)
		}
		if exit, object := usage(t, "archive:top.txt"); exit != 1 || object.Kind == nil || *object.Kind != apiv1.EntryKindObject || object.Coverage != apiv1.CoverageTruncated {
			t.Errorf("an object of an incomplete listing: exit %d, answer %+v", exit, object)
		}
	})
}

func TestDuUnknownFileCount(t *testing.T) {
	usage := apiv1.PathUsage{Coverage: apiv1.CoverageTruncated}
	columns := duColumns(usage, apiv1.Storage{Kind: apiv1.StorageKindBucket}, false, false, false, formatTable, time.Time{})
	if got := columns[1].text(duRow{}); got != "—" {
		t.Fatalf("FILES = %q, want — for an unknown count", got)
	}
	if got := columns[1].tsv(duRow{}); !slices.Equal(got, []string{tsvNull}) {
		t.Fatalf("file_count TSV = %q, want null", got)
	}
}

// TestDuRowOfAChildWithoutAPath gives du a child whose bytes are not valid
// UTF-8: the answer has no path for it and its bytes in raw_key. Its row
// shows the bytes with one U+FFFD for each byte that is not text, two
// adjacent ones as two, and its tsv path is the null, because what is shown
// is not its path. A child with a path prints it in both.
func TestDuRowOfAChildWithoutAPath(t *testing.T) {
	const id = "bk_d6jc2u0fctc5g3p2m7hg"
	at := resolved{storage: apiv1.Storage{ID: id, Slug: new("archive"), Kind: apiv1.StorageKindBucket}}
	usage := apiv1.PathUsage{StorageID: id, Children: []apiv1.UsageChild{
		{Path: new("a/"), DisplayName: "a/"},
		{RawKey: new([]byte("a/\xff/")), DisplayName: "�/"},
		{RawKey: new([]byte("a/\xff\xfe/")), DisplayName: "�/"},
	}}

	rows := duRows(at, usage, false)
	if len(rows) != 4 {
		t.Fatalf("rows = %+v, want TARGET and three children", rows)
	}
	path := duColumns(usage, apiv1.Storage{Kind: apiv1.StorageKindBucket}, false, false, false, formatTSV, time.Time{})[0]

	if rows[1].label != "a/" || !slices.Equal(path.tsv(rows[1]), []string{id, "a/"}) {
		t.Errorf("child with a path: label %q, tsv %q", rows[1].label, path.tsv(rows[1]))
	}
	if rows[2].label != "a/�/" || !slices.Equal(path.tsv(rows[2]), []string{id, `\N`}) {
		t.Errorf("child without a path: label %q, tsv %q, want the bytes shown and a null path", rows[2].label, path.tsv(rows[2]))
	}
	if rows[3].label != "a/��/" || !slices.Equal(path.tsv(rows[3]), []string{id, `\N`}) {
		t.Errorf("child with two adjacent bytes that are not text: label %q, tsv %q, want one U+FFFD for each and a null path", rows[3].label, path.tsv(rows[3]))
	}
}

// TestDuUnreadableFolderSizes checks the human size columns for each folder issue.
func TestDuUnreadableFolderSizes(t *testing.T) {
	at := resolved{storage: apiv1.Storage{Slug: new("work"), Kind: apiv1.StorageKindFilesystem}}
	for _, issue := range []apiv1.EntryIssue{apiv1.EntryIssuePermissionDenied, apiv1.EntryIssueIoError} {
		usage := apiv1.PathUsage{Coverage: apiv1.CoverageTruncated, Children: []apiv1.UsageChild{
			{Path: new("closed"), Kind: apiv1.EntryKindDirectory, Issue: &issue,
				Subtree: apiv1.Measure{SizeBytes: new(int64), AllocatedBytes: new(int64)}},
		}}

		row := duRows(at, usage, false)[1]
		for _, column := range duColumns(usage, at.storage, false, false, false, formatWide, time.Time{}) {
			if column.header == "ON DISK" || column.header == "SIZE" {
				if got := column.text(row); got != "unreadable" {
					t.Errorf("%s %s = %q, want unreadable", issue, column.header, got)
				}
			}
		}
	}
}

// TestDuFilesystemFigures prints a Filesystem's sizes as the answer has
// them, each a sum of what is known, and one note, from the subtree, of the
// entries ON DISK leaves out and, with wide, of the files SIZE leaves out;
// the row of a folder with no known space on disk keeps its dash.
func TestDuFilesystemFigures(t *testing.T) {
	slug := "work"
	at := resolved{storage: apiv1.Storage{Slug: &slug, Kind: apiv1.StorageKindFilesystem}}
	listed := apiv1.Timestamp{Time: time.Date(2026, 12, 1, 15, 2, 0, 0, time.UTC)}
	path := "unknown"
	usage := apiv1.PathUsage{
		ObservedAt: listed,
		Coverage:   apiv1.CoverageFull,
		Subtree: apiv1.Measure{FileCount: new(int64(4)), SizeBytes: new(int64(1048583)), AllocatedBytes: new(int64(4096)),
			UnsizedFiles: 2, UnmeasuredEntries: 1},
		Children: []apiv1.UsageChild{{
			Path:    &path,
			Subtree: apiv1.Measure{FileCount: new(int64(1)), SizeBytes: new(int64(7))},
		}},
	}

	for _, tc := range []struct {
		name   string
		format outputFormat
		want   []string
		note   string
	}{
		{"table", formatTable, []string{"UTC · 1m ago PATH FILES ON DISK work: 4 4.0 KiB unknown 1 —"},
			"note: 1 entry under work: has no recorded space on disk and is not in ON DISK"},
		{"wide", formatWide, []string{"UTC · 1m ago PATH FILES ON DISK SIZE COVERAGE UNPRICED work: 4 4.0 KiB 1.0 MiB full unknown 1 — 7 B full"},
			"note: 1 entry under work: has no recorded space on disk and is not in ON DISK, and 2 files have no recorded length and are not in SIZE"},
		{"tsv", formatTSV, []string{"\t4\t1048583\t\\N\t2026-12-01T15:02:00.000000000Z\t4096\t", "\t\\N\t2\t1\n", "\t1\t7\t\\N\t2026-12-01T15:02:00.000000000Z\t\\N\t"}, ""},
	} {
		for _, to := range []string{"terminal", "redirected"} {
			t.Run(tc.name+"/"+to, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				command := &cobra.Command{}
				command.SetOut(&stdout)
				command.SetErr(&stderr)
				a := &app{host: thisHost(), format: tc.format}
				a.now = func() time.Time { return listed.Add(time.Minute) }
				if to == "terminal" {
					a.screen.width, a.screen.height, a.screen.outTerminal = 100, 40, true
				}
				s := &session{app: a, command: command}
				if err := s.writeDu(t.Context(), a.now(), at, usage, false, nil, func() error { return nil }); err != nil {
					t.Fatal(err)
				}

				out := stdout.String()
				if tc.format != formatTSV {
					out = strings.Join(strings.Fields(out), " ")
				}
				for _, want := range tc.want {
					if !strings.Contains(out, want) {
						t.Errorf("du output missing %q:\n%s", want, &stdout)
					}
				}
				if right := "PATH     FILES  ON DISK\nwork:        4  4.0 KiB\nunknown      1        —\n"; tc.format == formatTable && !strings.HasSuffix(stdout.String(), right) {
					t.Errorf("du table = %q, want ON DISK right-aligned, ending %q", &stdout, right)
				}
				if strings.TrimSpace(stderr.String()) != tc.note {
					t.Errorf("stderr = %q, want %q", &stderr, tc.note)
				}
			})
		}
	}
}

// TestDuNotesFolderMarkers says once, from the answer, how many folder
// markers FILES counts, under the fixed table and the adaptive view alike,
// with is for one; TSV has no note, and an answer with none has none.
func TestDuNotesFolderMarkers(t *testing.T) {
	slug := "lake"
	at := resolved{storage: apiv1.Storage{ID: "bk_d6jc2u0fctc5g3p2m7hg", Slug: &slug, Kind: apiv1.StorageKindBucket}, path: "runs/"}
	total := largestItem("runs/", apiv1.EntryKindPrefix, 3000, 3, 2, "", 0)
	part := largestItem("runs/a/part-0", apiv1.EntryKindObject, 3000, 1, 0, "", 0)

	for _, tc := range []struct {
		name    string
		format  outputFormat
		largest bool
		markers int64
		note    string
	}{
		{"table", formatTable, false, 2, "note: 2 folder markers under lake:runs/ are counted in FILES"},
		{"one", formatWide, false, 1, "note: 1 folder marker under lake:runs/ is counted in FILES"},
		{"view", formatTable, true, 2, "note: 2 folder markers under lake:runs/ are counted in FILES"},
		{"tsv", formatTSV, false, 2, ""},
		{"none", formatTable, false, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			command := &cobra.Command{}
			command.SetOut(&stdout)
			command.SetErr(&stderr)
			s := &session{app: &app{host: thisHost(), format: tc.format, flags: globals{noColor: true}, screen: screen{width: 100, outTerminal: true}}, command: command}
			usage := apiv1.PathUsage{
				Path: "runs/", Coverage: apiv1.CoverageFull, FolderMarkers: tc.markers,
				Subtree: apiv1.Measure{FileCount: new(int64(3)), SizeBytes: new(int64(3000))},
			}
			if tc.largest {
				usage.Largest = &[]apiv1.UsageLargestEntry{total, part}
			}
			if err := s.writeDu(t.Context(), time.Time{}, at, usage, false, nil, func() error { return nil }); err != nil {
				t.Fatal(err)
			}

			if got := strings.TrimSpace(stderr.String()); got != tc.note {
				t.Errorf("stderr = %q, want %q", got, tc.note)
			}
		})
	}
}

func TestDuWideEscapesRunOnChild(t *testing.T) {
	const typed = "s3://fixture-bucket/key"
	usage := `{"storage_id": "bk_d6jc2u0fctc5g3p2m7hg", "path": "key", "kind": "prefix", "inventory_id": "` + standInInventoryID + `", "observed_at": "2999-01-01T00:00:00Z", "coverage": "full", "subtree": {"file_count": 2, "size_bytes": 2048}, "children": [` +
		`{"path": "keyabc/", "kind": "prefix", "subtree": {"file_count": 1, "size_bytes": 1024}, "children": []}, ` +
		`{"path": "key\u0007/", "kind": "prefix", "subtree": {"file_count": 1, "size_bytes": 1024}, "children": []}], "classes": [], "registered": []}`
	routes := lsRedactRoutes(nil, []standInAnswer{ok(`{"items": [], "next_cursor": null, "total": 0}`)})
	routes["GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage"] = []standInAnswer{ok(usage)}
	server, _ := serveRoutes(t, routes)

	got := runAgainst(t, server, "du", typed, "-o", "wide")
	if got.exit != 0 || (thisHost().formsToType() && !strings.Contains(got.stdout, "TYPE AS")) {
		t.Fatalf("du wide = %+v, want exit 0 and TYPE AS", got)
	}
	for _, row := range strings.Split(got.stdout, "\n") {
		if strings.HasPrefix(row, `key\u{7}/ `) && (!thisHost().formsToType() || strings.HasSuffix(row, `$'sample:key\007/'`)) {
			return
		}
	}
	t.Errorf("du wide stdout = %q, want escaped PATH and TYPE AS on the BEL child row", got.stdout)
}

func writeDuFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
