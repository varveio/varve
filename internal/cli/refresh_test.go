// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

// refreshAnswer is what the stand-in server answers refreshPath.
type refreshAnswer struct {
	status int
	body   string
}

const (
	standInStorage   = `{"id": "fs_d6jc2s8fctc5g3p2m7g0", "slug": "work", "kind": "filesystem"}`
	standInObserved  = `{"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 18, "size_bytes": 40960}}`
	standInPending   = `{"created": true, "inventory": {"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "pending", "in_use": false, "progress": null}}`
	standInCompleted = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "in_use": true, "use_error": null, "result": {"coverage": "full", "file_count": 48210, "size_bytes": 1318554959872}}`
	standInFailed    = `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "failed", "in_use": false, "error": {"code": "LISTING_FAILED", "message": "the disk went away", "details": {}}}`
)

// kept is a 200 whose path named kept what it had for reason, and count
// paths kept in all.
func kept(reason string, count int) refreshAnswer {
	return refreshAnswer{200, `{"source": "inventory", "registration": {"path": "atlas", "observation": ` + standInObserved + `}, "unchanged": [{"path": "atlas", "reason": "` + reason + `"}], "unchanged_count": ` + strconv.Itoa(count) + `, "updated_count": 0}`}
}

func refused(status int, code, details string) refreshAnswer {
	return refreshAnswer{status, `{"error": {"code": "` + code + `", "message": "the server's own words", "details": ` + details + `, "request_id": null}}`}
}

const folderRefreshBody = `{"source":"live","path":null,"inventory_id":"inv_d6jd41gfctc5g3p2m7j0","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960},"unchanged":[],"unchanged_count":0,"updated_count":1}`

// partialFolderBody is a refresh of a folder that is not registered whose
// read left something out, with the coverage members given.
func partialFolderBody(members string) string {
	return `{"source":"live","registration":null,"inventory_id":"inv_d6jd41gfctc5g3p2m7j0","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960},"unchanged":[],"unchanged_count":0,"updated_count":0,` + members + `}`
}

// indentedJSON is body as -o json prints it.
func indentedJSON(body string) string {
	var out strings.Builder
	if err := writeJSON(&out, []byte(body)); err != nil {
		panic(err)
	}
	return out.String()
}

const atlasReceiptPath = "Path:           work:atlas\nRegistered:     0001-01-01 00:00 UTC\n"

const atlasFullLive = atlasReceiptPath +
	"Path measured:  0001-01-01 00:00 UTC, live\n" +
	"Kind:           directory\n" +
	"Coverage:       full\n" +
	"Files:          18\n" +
	"Size:           40.0 KiB\n"

const atlasPartialLive = atlasReceiptPath +
	"Path measured:  0001-01-01 00:00 UTC, live\n" +
	"Kind:           directory\n" +
	"Coverage:       truncated\n" +
	"Files:          at least 18\n" +
	"Size:           at least 40.0 KiB\n"

// TestRefresh runs refresh against a stand-in server that gives the
// contract's answers of refreshPath and getInventory, and checks what is
// printed on each stream, the exit code, and the body sent.
func TestRefresh(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		answer    refreshAnswer
		inventory string
		sent      string
		stdout    string
		stderr    string
		exit      int
	}{
		{
			name:   "refreshed, and paths under it kept",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas", "observation": ` + standInObserved + `}, "unchanged": [{"path": "atlas/a", "reason": "superseded"}, {"path": "atlas/b", "reason": "registered_later"}], "unchanged_count": 2, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB)\n" + atlasFullLive,
			stderr: "note: 2 registered paths under it kept what they had\n",
		},
		{
			name:   "unregistered folder receipt",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, folderRefreshBody},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\n1 registered path under it updated\n",
		},
		{
			name:   "unregistered folder TSV uses the request target",
			args:   []string{"work:atlas", "-o", "tsv"},
			answer: refreshAnswer{200, folderRefreshBody},
			sent:   `{}`,
			stdout: "storage_id\tpath\tinventory_id\tupdated_count\tunchanged_count\n" +
				"fs_d6jc2s8fctc5g3p2m7g0\tatlas\tinv_d6jd41gfctc5g3p2m7j0\t1\t0\n",
		},
		{
			name:   "unregistered folder read in full",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, partialFolderBody(`"coverage":"full","exclusions":{"permission_denied":0,"nested_mount":0,"symlink":3,"over_budget":0,"io_error":0}`)},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
		},
		{
			name:   "unregistered folder with entries denied",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, partialFolderBody(`"coverage":"truncated","unread_entries_only":58,"exclusions":{"permission_denied":58,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
			stderr: "note: 58 entries could not be read (permission denied)\n",
		},
		{
			name:   "unregistered folder with one entry that failed to read",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, partialFolderBody(`"coverage":"truncated","unread_entries_only":1,"exclusions":{"permission_denied":0,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":1}`)},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
			stderr: "note: 1 entry could not be read (read errors)\n",
		},
		{
			name:   "unregistered folder with both reasons, paths kept and another disk",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source":"live","registration":null,"inventory_id":"inv_d6jd41gfctc5g3p2m7j0","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960},"unchanged":[{"path":"atlas/x","reason":"not_reached"}],"unchanged_count":1,"updated_count":2,"coverage":"truncated","unread_entries_only":1203,"exclusions":{"permission_denied":1200,"nested_mount":1,"symlink":0,"over_budget":0,"io_error":3}}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\n2 registered paths under it updated\n",
			stderr: "note: 1 registered path under it kept what they had\n" +
				"note: 1,203 entries could not be read (1,200 permission denied, 3 read errors)\n" +
				"note: 1 folder here is on another disk and is not counted\n",
		},
		{
			name:   "unregistered folder whose exclusions do not account for the count",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, partialFolderBody(`"coverage":"truncated","unread_entries_only":4,"exclusions":{"permission_denied":2,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
			stderr: "note: 4 entries could not be read\n",
		},
		{
			name:   "unregistered folder truncated for another reason",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, partialFolderBody(`"coverage":"truncated","exclusions":{"permission_denied":1,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":2}`)},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (at least 18 files, 40.0 KiB on disk)\nno registered path under it\n",
		},
		{
			name:   "unregistered folder, -o json prints the answer and no note",
			args:   []string{"work:atlas", "-o", "json"},
			answer: refreshAnswer{200, partialFolderBody(`"coverage":"truncated","unread_entries_only":58,"exclusions":{"permission_denied":58,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)},
			sent:   `{}`,
			stdout: indentedJSON(partialFolderBody(`"coverage":"truncated","unread_entries_only":58,"exclusions":{"permission_denied":58,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)),
		},
		{
			name:   "unread entries only",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source":"live","registration": {"path":"atlas","observation":{"kind":"directory","coverage":"truncated","unread_entries_only":3,"source":"live","subtree":{"file_count":18,"size_bytes":40960}}},"updated_count":1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB)\n" + strings.Replace(atlasFullLive, "Coverage:       full", "Coverage:       truncated", 1),
			stderr: "note: 3 entries could not be read\n",
		},
		{
			name:   "a partial reading replaced a complete one",
			args:   []string{"work:atlas", "--max-entries", "500"},
			answer: refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "live", "subtree": {"file_count": 18, "size_bytes": 40960}}}, "unchanged": [{"path": "atlas/a", "reason": "superseded"}], "unchanged_count": 1, "updated_count": 1, "replaced_full_observed_at": "2026-11-20T08:14:59.500000000Z"}`},
			sent:   `{"max_entry_count": 500}`,
			stdout: "Refreshed work:atlas (at least 18 files, 40.0 KiB)\n" + atlasPartialLive,
			stderr: "note: the earlier complete reading of 2026-11-20 08:14 UTC was replaced by a partial one\n" +
				"note: 1 registered path under it kept what they had\n",
		},
		{
			name:   "a partial reading replaced none complete",
			args:   []string{"work:atlas", "--max-entries", "500"},
			answer: refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "live", "subtree": {"file_count": 18, "size_bytes": 40960}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1, "replaced_full_observed_at": null}`},
			sent:   `{"max_entry_count": 500}`,
			stdout: "Refreshed work:atlas (at least 18 files, 40.0 KiB)\n" + atlasPartialLive,
		},
		{
			name:   "kept: superseded",
			args:   []string{"work:atlas"},
			answer: kept("superseded", 1),
			sent:   `{}`,
			stdout: "Kept work:atlas as it was: a later read has refreshed it\n" + atlasFullLive,
		},
		{
			name:   "kept: registered later, with --require-full",
			args:   []string{"work:atlas", "--require-full"},
			answer: kept("registered_later", 3),
			sent:   `{"require_full": true}`,
			stdout: "Kept work:atlas as it was: nothing was found there, and it was registered after the read began\n" + atlasFullLive,
			stderr: "note: 2 registered paths under it kept what they had\n",
		},
		{
			name:   "kept: not reached, on a 200",
			args:   []string{"work:atlas", "--max-duration", "1m", "--max-entries", "500"},
			answer: kept("not_reached", 1),
			sent:   `{"max_duration_seconds": 60, "max_entry_count": 500}`,
			stdout: "Kept work:atlas as it was: nothing was found there, and the read left something out\n" + atlasFullLive,
		},
		{
			name:   "kept: a reason this build does not know",
			args:   []string{"work:atlas"},
			answer: kept("moved_away", 1),
			sent:   `{}`,
			stdout: "Kept work:atlas as it was: moved_away\n" + atlasFullLive,
		},
		{
			name:   "--require-full refused",
			args:   []string{"work:atlas", "--require-full"},
			answer: refused(422, "INCOMPLETE_COVERAGE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas"}`),
			sent:   `{"require_full": true}`,
			stderr: "error: work:atlas could not be read in full; nothing was written\n  to keep what can be read, as a lower bound: leave out --require-full\n",
			exit:   1,
		},
		{
			name:   "--require-full refused for an unregistered folder",
			args:   []string{"work:atlas", "--require-full"},
			answer: refused(422, "INCOMPLETE_COVERAGE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "reason": "not_registered"}`),
			sent:   `{"require_full": true}`,
			stderr: "error: work:atlas could not be read in full; nothing was written\n  to keep what can be read, as a lower bound: leave out --require-full\n",
			exit:   1,
		},
		{
			name:   "the inventory in use cannot be read",
			args:   []string{"work:atlas"},
			answer: refused(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable"}`),
			sent:   `{}`,
			stderr: "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing is gone, was replaced or cannot be opened\n" +
				"  to list it anew: varve inventory create work\n" +
				"  to use none: varve storage edit work --no-inventory\n" +
				"  to read it again: put its listing back where it was\n",
			exit: 1,
		},
		{
			name:   "the inventory in use has more key indexes than a read keeps",
			args:   []string{"work:atlas"},
			answer: refused(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "index_too_large"}`),
			sent:   `{}`,
			stderr: "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing's key indexes need more memory than a read keeps\n" +
				"  to use none: varve storage edit work --no-inventory\n",
			exit: 1,
		},
		{
			name:   "outside the inventory in use",
			args:   []string{"work:atlas"},
			answer: refused(409, "INVENTORY_NOT_USABLE", `{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","reason":"outside_prefix","scope_prefix":"lab","path":"atlas"}`),
			sent:   `{}`,
			stderr: "error: work:atlas is not covered by the inventory in use (scope: work:lab)\n" +
				"  to see what it covers: varve ls work:lab\n" +
				"  to see the listings of work: varve inventory list work\n",
			exit: 1,
		},
		{
			name:   "from a listing named",
			args:   []string{"work:atlas", "--inventory", "inv_d6jf8q0fctc5g3p2m7k0"},
			answer: refreshAnswer{200, `{"source": "inventory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 18, "size_bytes": 40960}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB, from inventory inv_d6jf8q0fctc5g3p2m7k0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          18\n" +
				"Size:           40.0 KiB\n",
		},
		{
			name:   "absent from an inventory",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"path": "atlas", "observation": {"kind": "absent", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z"}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (absent, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           absent\n",
		},
		{
			name:   "a lower bound from an inventory",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 18, "size_bytes": 5017}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (at least 18 files, 4.9 KiB, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           directory\n" +
				"Coverage:       truncated\n" +
				"Files:          at least 18\n" +
				"Size:           at least 4.9 KiB\n",
		},
		{
			name:   "a size not known, live",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 86, "size_bytes": null}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (86 files, —)\n" + atlasReceiptPath +
				"Path measured:  0001-01-01 00:00 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          86\n" +
				"Size:           —\n",
		},
		{
			name:   "a size not known beside a lower bound, from an inventory",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 18, "size_bytes": null}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (at least 18 files, —, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           directory\n" +
				"Coverage:       truncated\n" +
				"Files:          at least 18\n" +
				"Size:           —\n",
		},
		{
			name:   "an object of no known length, from an inventory",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"path": "atlas", "observation": {"kind": "object", "coverage": "truncated", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "entry": {"size_bytes": null}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (—, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           object\n" +
				"Coverage:       truncated\n" +
				"Size:           —\n",
		},
		{
			name:   "a count in thousands, from an inventory",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 1204, "size_bytes": 52183852646}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (1,204 files, 48.6 GiB, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          1,204\n" +
				"Size:           48.6 GiB\n",
		},
		{
			name:   "one file",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 1, "size_bytes": 3}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`},
			sent:   `{}`,
			stdout: "Refreshed work:atlas (1 file, 3 B)\n" + atlasReceiptPath +
				"Path measured:  0001-01-01 00:00 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          1\n" +
				"Size:           3 B\n",
		},
		{
			name:   "kept, beside an observation whose size is not known",
			args:   []string{"work:atlas"},
			answer: refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 86, "size_bytes": null}}}, "unchanged": [{"path": "atlas", "reason": "superseded"}], "unchanged_count": 1, "updated_count": 0}`},
			sent:   `{}`,
			stdout: "Kept work:atlas as it was: a later read has refreshed it\n" + atlasReceiptPath +
				"Path measured:  0001-01-01 00:00 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          86\n" +
				"Size:           —\n",
		},
		{
			name:   "a listing named that does not list the path",
			args:   []string{"work:atlas", "--inventory", "inv_d6jf8q0fctc5g3p2m7k0"},
			answer: refused(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "outside_prefix", "scope_prefix": "lab/data", "path": "atlas"}`),
			sent:   `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be read here: it lists work:lab/data, and work:atlas is not in that folder\n" +
				"  to see the listings of work: varve inventory list work\n",
			exit: 1,
		},
		{
			name:   "a listing named that cannot be read",
			args:   []string{"work:atlas", "--inventory", "inv_d6jf8q0fctc5g3p2m7k0"},
			answer: refused(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable"}`),
			sent:   `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be read here: its listing cannot be used as it is\n" +
				"  to see the listings of work: varve inventory list work\n",
			exit: 1,
		},
		{
			name:      "a root, waited for and put in use",
			args:      []string{"work:"},
			answer:    refreshAnswer{202, standInPending},
			inventory: standInCompleted,
			sent:      `{}`,
			stdout:    "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, 1.2 TiB), in use\nRefreshed work:\n",
		},
		{
			name:      "a root whose listing failed",
			args:      []string{"work:"},
			answer:    refreshAnswer{202, standInPending},
			inventory: standInFailed,
			sent:      `{}`,
			stdout:    "inv_d6jf8q0fctc5g3p2m7k0 failed\n",
			stderr:    "error: the listing of work failed: the disk went away\n",
			exit:      1,
		},
		{
			name:   "a root with --no-wait",
			args:   []string{"work:", "--no-wait"},
			answer: refreshAnswer{202, standInPending},
			sent:   `{}`,
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 pending\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var seen standInLog
			server := standInServer(t, c.answer, c.inventory, &seen)

			run := runAgainst(t, server, append([]string{"refresh"}, c.args...)...)
			stdout, stderr, exit := run.stdout, run.stderr, run.exit
			if exit != c.exit {
				t.Errorf("exit = %d, want %d", exit, c.exit)
			}
			if stdout != c.stdout {
				t.Errorf("stdout = %q, want %q", stdout, c.stdout)
			}
			if stderr != c.stderr {
				t.Errorf("stderr = %q, want %q", stderr, c.stderr)
			}
			if !sameJSON(t, seen.body, c.sent) {
				t.Errorf("sent %s, want %s", seen.body, c.sent)
			}

			requests := []string{
				"GET /api/v1/storage/work",
				"POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/path/refresh?path=" + strings.TrimPrefix(c.args[0], "work:"),
			}
			if c.inventory != "" {
				requests = append(requests, "GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0")
			}
			if !slices.Equal(seen.requests, requests) {
				t.Errorf("requests %q, want %q", seen.requests, requests)
			}
		})
	}
}

// TestRefreshJSON checks that -o json prints the 200 body, and for a root
// waited for the answer with the inventory as getInventory last gave it.
func TestRefreshJSON(t *testing.T) {
	answer := refreshAnswer{200, `{"source": "live", "registration": {"path": "atlas"}, "unchanged": [], "unchanged_count": 0, "updated_count": 1, "replaced_full_observed_at": "2026-11-20T08:14:59.500000000Z"}`}
	var seen standInLog
	server := standInServer(t, answer, "", &seen)
	stdout, stderr, exit := runCommand(t, []string{"refresh", "--endpoint", server.URL, "work:atlas", "-o", "json"})
	if exit != 0 || stderr != "" || !sameJSON(t, stdout, answer.body) {
		t.Errorf("200: exit %d, stdout %q, stderr %q", exit, stdout, stderr)
	}

	server = standInServer(t, refreshAnswer{202, standInPending}, standInFailed, &seen)
	stdout, stderr, exit = runCommand(t, []string{"refresh", "--endpoint", server.URL, "work:", "-o", "json"})
	var waited struct {
		Inventory struct {
			Status string `json:"status"`
		} `json:"inventory"`
	}
	if err := json.Unmarshal([]byte(stdout), &waited); err != nil || waited.Inventory.Status != "failed" || exit != 1 || stderr != "" {
		t.Errorf("202: exit %d, stdout %q, stderr %q", exit, stdout, stderr)
	}
}

// standInLog is what a stand-in server was asked: the body refreshPath
// was sent, and each request's method and URI in order.
type standInLog struct {
	body     string
	requests []string
}

// standInServer answers getStorage for work, refreshPath with answer, and
// getInventory with inventory, and keeps what it was asked in seen.
func standInServer(t *testing.T, answer refreshAnswer, inventory string, seen *standInLog) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.requests = append(seen.requests, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/work":
			_, _ = io.WriteString(w, standInStorage)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/path/refresh":
			body, _ := io.ReadAll(r.Body)
			seen.body = string(body)
			w.WriteHeader(answer.status)
			_, _ = io.WriteString(w, answer.body)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0" && inventory != "":
			_, _ = io.WriteString(w, inventory)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

// runCommand runs the command line with args and returns what it printed
// on each stream and its exit code.
func runCommand(t *testing.T, args []string) (string, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	root := New(nil, nil, &stdout, &stderr, BuildInfo{}, Runners{})
	exit := Run(context.Background(), root, args)

	return stdout.String(), stderr.String(), exit
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(strings.TrimSpace(got)), &a); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("want is not JSON: %v", err)
	}
	gotJSON, _ := json.Marshal(a)
	wantJSON, _ := json.Marshal(b)

	return bytes.Equal(gotJSON, wantJSON)
}

// TestListingProgress checks the frames a wait draws over themselves on
// a terminal, as swath list draws its progress, and that the last is
// erased before what follows.
func TestListingProgress(t *testing.T) {
	began := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	running := apiv1.Inventory{
		Status:           apiv1.InventoryStatusRunning,
		AttemptStartedAt: &apiv1.Timestamp{Time: began},
		Progress:         &apiv1.InventoryProgress{EntryCount: 31200, SizeBytes: 844102266880, UpdatedAt: apiv1.Timestamp{Time: began.Add(10 * time.Second)}},
	}

	var out bytes.Buffer
	progress := listingProgress{writer: &out, slug: "work", began: began}
	progress.show(apiv1.Inventory{Status: apiv1.InventoryStatusPending}, began.Add(time.Second))
	progress.show(running, began.Add(2*time.Second))
	progress.clear()

	want := "\r\x1b[2K  starting work · 0 entries · 1.0s elapsed · 0 entries/s (avg 0)" +
		"\r\x1b[2K  listing work · 31,200 entries · 786 GiB · 2.0s elapsed · 3,120 entries/s (avg 3,120)" +
		"\r\x1b[2K"
	if out.String() != want {
		t.Errorf("progress wrote %q, want %q", out.String(), want)
	}

	var none listingProgress
	none.show(apiv1.Inventory{Status: apiv1.InventoryStatusPending}, began)
	none.clear()
}

// TestListingProgressRateIsBetweenReports checks that the rate a frame
// shows is that of the listing's last two progress reports, over their
// own times: a frame drawn before the next report repeats it, where the
// rate since the last frame would be 0 and then, at the report, many times
// too high. It is the average instead when the attempt has no two reports
// to measure between: at its first, after another attempt begins, after a
// report whose time does not follow the last one's, and with no progress.
func TestListingProgressRateIsBetweenReports(t *testing.T) {
	began := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	report := func(attempt int, startedAfter time.Duration, entries int64, after time.Duration) apiv1.Inventory {
		return apiv1.Inventory{
			Status:           apiv1.InventoryStatusRunning,
			Attempt:          &attempt,
			AttemptStartedAt: &apiv1.Timestamp{Time: began.Add(startedAfter)},
			Progress:         &apiv1.InventoryProgress{EntryCount: entries, UpdatedAt: apiv1.Timestamp{Time: began.Add(after)}},
		}
	}
	silent := report(1, 0, 0, 0)
	silent.Progress = nil
	rate := func(fields []string) string { return fields[len(fields)-1] }

	progress := listingProgress{slug: "work", began: began}
	second := time.Second
	frames := []struct {
		name      string
		inventory apiv1.Inventory
		want      string
	}{
		{"first report", report(1, 0, 10000, 5*second), "2,000 entries/s (avg 2,000)"},
		{"same report", report(1, 0, 10000, 5*second), "2,000 entries/s (avg 2,000)"},
		{"second report", report(1, 0, 40000, 10*second), "6,000 entries/s (avg 4,000)"},
		{"same report", report(1, 0, 40000, 10*second), "6,000 entries/s (avg 4,000)"},
		{"no progress", silent, "0 entries/s (avg 0)"},
		{"same report", report(1, 0, 40000, 10*second), "6,000 entries/s (avg 4,000)"},
		{"third report", report(1, 0, 45000, 15*second), "1,000 entries/s (avg 3,000)"},
		{"earlier time", report(1, 0, 48000, 12*second), "4,000 entries/s (avg 4,000)"},
		{"after earlier time", report(1, 0, 54000, 14*second), "3,000 entries/s (avg 3,857)"},
		{"fewer entries", report(1, 0, 500, 16*second), "31 entries/s (avg 31)"},
		{"next attempt, more entries", report(2, 20*second, 600, 22*second), "300 entries/s (avg 300)"},
		{"its second report", report(2, 20*second, 1000, 24*second), "200 entries/s (avg 250)"},
	}
	for _, frame := range frames {
		if got := rate(progress.fields(frame.inventory, began)); got != frame.want {
			t.Errorf("%s: rate %q, want %q", frame.name, got, frame.want)
		}
	}

	// A report no frame drew still counts: the rate is between the last
	// two the wait received.
	missed := listingProgress{slug: "work", began: began}
	missed.fields(report(1, 0, 100, 5*second), began)
	missed.observe(report(1, 0, 400, 10*second))
	if got, want := rate(missed.fields(report(1, 0, 450, 15*second), began)), "10 entries/s (avg 30)"; got != want {
		t.Errorf("after a report no frame drew: rate %q, want %q", got, want)
	}
}

// TestFrameLine checks that a frame leaves out the whole fields that
// would pass the terminal's width, cuts a first field wider than it,
// colors as swath list does, and gives the time as swath does.
func TestFrameLine(t *testing.T) {
	fields := []string{"listing work", "31,200 entries", "786 GiB", "2.0s elapsed"}
	for width, want := range map[int]string{
		0:  "  listing work · 31,200 entries · 786 GiB · 2.0s elapsed",
		40: "  listing work · 31,200 entries",
		10: "  li… work",
	} {
		if got := frameLine(fields, width, false); got != want {
			t.Errorf("width %d: got %q, want %q", width, got, want)
		}
	}

	const colored = "  \x1b[2mlisting work\x1b[0m\x1b[2m · \x1b[0m\x1b[36m31,200 entries\x1b[0m"
	if got := frameLine(fields[:2], 0, true); got != colored {
		t.Errorf("in color: got %q, want %q", got, colored)
	}

	for d, want := range map[time.Duration]string{1500 * time.Millisecond: "1.5s", 245 * time.Second: "4m05s", 7380 * time.Second: "2h03m"} {
		if got := elapsed(d); got != want {
			t.Errorf("elapsed(%s) = %q, want %q", d, got, want)
		}
	}
}

// TestRefreshJSONKeepsTheWire checks that -o json of a waited root prints
// the 202 body as it was answered with only its inventory replaced, and
// that by the last getInventory body as it was answered.
func TestRefreshJSONKeepsTheWire(t *testing.T) {
	start := `{"created": true, "joined_at": "2026-11-20T10:00:00.5Z", "inventory": {"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "pending", "in_use": false, "progress": null}}`
	final := `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "in_use": true, "use_error": null, "started_at": "2026-11-20T10:00:00.123456789Z", "future": [1], "result": {"coverage": "full", "file_count": 1, "size_bytes": 2}}`
	server := standInServer(t, refreshAnswer{202, start}, final, new(standInLog))

	stdout, stderr, exit := runCommand(t, []string{"refresh", "--endpoint", server.URL, "work:", "-o", "json"})
	want := `{"created": true, "joined_at": "2026-11-20T10:00:00.5Z", "inventory": ` + final + `}`
	if exit != 0 || stderr != "" || !sameJSON(t, stdout, want) {
		t.Errorf("exit %d, stderr %q, stdout %s; want %s", exit, stderr, stdout, want)
	}
}

func TestRefreshURIMountReceipts(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()

	mount := disk.Path
	shown := "devbox:" + disk.Path
	child := "devbox:" + filepath.Join(disk.Path, "atlas")
	receiptPath := "Path:           " + child + "\n" +
		"Registered:     0001-01-01 00:00 UTC\n" +
		"Path measured:  0001-01-01 00:00 UTC, live\n" +
		"Kind:           directory\n" +
		"Coverage:       full\n" +
		"Files:          18\n" +
		"Size:           40.0 KiB\n"
	for _, tc := range []struct {
		name, suffix string
		answer       standInAnswer
		want         string
	}{
		{"refreshed", "/atlas", ok(`{"registration": {"path":"atlas","observation":` + standInObserved + `}}`), "Refreshed " + child + " (18 files, 40.0 KiB)\n" + receiptPath},
		{"kept", "/atlas", ok(kept("superseded", 1).body), "Kept " + child + " as it was: a later read has refreshed it\n" + receiptPath},
		{"completed root", "", standInAnswer{202, standInPending}, "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, 1.2 TiB), in use\nRefreshed " + shown + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := unnamedRoutes(mount)
			routes["POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/path/refresh"] = []standInAnswer{tc.answer}
			routes["GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0"] = []standInAnswer{ok(standInCompleted)}
			server, _ := serveRoutes(t, routes)

			got := runAgainst(t, server, "refresh", locator+tc.suffix)
			got.check(t, commandRun{stdout: tc.want})
		})
	}
}
