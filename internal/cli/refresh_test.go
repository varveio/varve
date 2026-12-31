// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

// kept is a 200 whose path named kept what it had for reason, and count
// paths kept in all.
func kept(reason string, count int) standInAnswer {
	return ok(`{"source": "inventory", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": ` + standInObserved + `}, "unchanged": [{"path": "atlas", "reason": "` + reason + `"}], "unchanged_count": ` + strconv.Itoa(count) + `, "updated_count": 0}`)
}

const folderRefreshBody = `{"source":"live","path":null,"inventory_id":"inv_d6jd41gfctc5g3p2m7j0","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960},"unchanged":[],"unchanged_count":0,"updated_count":1}`

// partialFolderBody is a refresh of a folder that is not registered whose
// read left something out, with the coverage members given.
func partialFolderBody(members string) string {
	return `{"source":"live","registration":null,"inventory_id":"inv_d6jd41gfctc5g3p2m7j0","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960},"unchanged":[],"unchanged_count":0,"updated_count":0,` + members + `}`
}

const atlasReceiptPath = "Path:           work:atlas\nRegistered:     0001-01-01 00:00 UTC\n"

const atlasFullLive = atlasReceiptPath +
	"Path measured:  0001-01-01 00:00 UTC, live\n" +
	"Kind:           directory\n" +
	"Coverage:       full\n" +
	"Files:          18\n" +
	"On disk:        40.0 KiB\n" +
	"Size:           40.0 KiB\n"

const atlasPartialLive = atlasReceiptPath +
	"Path measured:  0001-01-01 00:00 UTC, live\n" +
	"Kind:           directory\n" +
	"Coverage:       truncated\n" +
	"Files:          at least 18\n" +
	"On disk:        at least 40.0 KiB\n" +
	"Size:           at least 40.0 KiB\n"

// TestRefresh runs refresh against a stand-in server that gives the
// contract's answers of refreshPath and getInventory, and checks what is
// printed on each stream, the exit code, and the body sent.
func TestRefresh(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		answer    standInAnswer
		inventory string
		sent      string
		stdout    string
		// json, when set, is what -o json prints, compared as JSON.
		json   string
		stderr string
		exit   int
	}{
		{
			name:   "refreshed, and paths under it kept",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": ` + standInObserved + `}, "unchanged": [{"path": "atlas/a", "reason": "superseded"}, {"path": "atlas/b", "reason": "registered_later"}], "unchanged_count": 2, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\n" + atlasFullLive,
			stderr: "note: 2 registered paths under it kept what they had\n",
		},
		{
			name:   "unregistered folder receipt",
			args:   []string{"work:atlas"},
			answer: ok(folderRefreshBody),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\n1 registered path under it updated\n",
		},
		{
			name:   "unregistered folder TSV uses the request target",
			args:   []string{"work:atlas", "-o", "tsv"},
			answer: ok(folderRefreshBody),
			sent:   `{}`,
			stdout: "storage_id\tpath\tinventory_id\tupdated_count\tunchanged_count\n" +
				"fs_d6jc2s8fctc5g3p2m7g0\tatlas\tinv_d6jd41gfctc5g3p2m7j0\t1\t0\n",
		},
		{
			name:   "unregistered folder read in full",
			args:   []string{"work:atlas"},
			answer: ok(partialFolderBody(`"coverage":"full","exclusions":{"permission_denied":0,"nested_mount":0,"symlink":3,"over_budget":0,"io_error":0}`)),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
		},
		{
			name:   "unregistered folder with entries denied",
			args:   []string{"work:atlas"},
			answer: ok(partialFolderBody(`"coverage":"truncated","unread_entries_only":58,"exclusions":{"permission_denied":58,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
			stderr: "note: 58 entries could not be read (permission denied)\n",
		},
		{
			name:   "unregistered folder with one entry that failed to read",
			args:   []string{"work:atlas"},
			answer: ok(partialFolderBody(`"coverage":"truncated","unread_entries_only":1,"exclusions":{"permission_denied":0,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":1}`)),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
			stderr: "note: 1 entry could not be read (read errors)\n",
		},
		{
			name:   "unregistered folder with both reasons, paths kept and another disk",
			args:   []string{"work:atlas"},
			answer: ok(`{"source":"live","registration":null,"inventory_id":"inv_d6jd41gfctc5g3p2m7j0","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960},"unchanged":[{"path":"atlas/x","reason":"not_reached"}],"unchanged_count":1,"updated_count":2,"coverage":"truncated","unread_entries_only":1203,"exclusions":{"permission_denied":1200,"nested_mount":1,"symlink":0,"over_budget":0,"io_error":3}}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\n2 registered paths under it updated\n",
			stderr: "note: 1 registered path under it kept what they had\n" +
				"note: 1,203 entries could not be read (1,200 permission denied, 3 read errors)\n" +
				"note: 1 folder here is on another disk and is not counted\n",
		},
		{
			name:   "unregistered folder whose exclusions do not account for the count",
			args:   []string{"work:atlas"},
			answer: ok(partialFolderBody(`"coverage":"truncated","unread_entries_only":4,"exclusions":{"permission_denied":2,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\nno registered path under it\n",
			stderr: "note: 4 entries could not be read\n",
		},
		{
			name:   "unregistered folder truncated for another reason",
			args:   []string{"work:atlas"},
			answer: ok(partialFolderBody(`"coverage":"truncated","exclusions":{"permission_denied":1,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":2}`)),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (at least 18 files, 40.0 KiB on disk)\nno registered path under it\n",
		},
		{
			name:   "unregistered folder, -o json prints the answer and no note",
			args:   []string{"work:atlas", "-o", "json"},
			answer: ok(partialFolderBody(`"coverage":"truncated","unread_entries_only":58,"exclusions":{"permission_denied":58,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`)),
			sent:   `{}`,
			json:   partialFolderBody(`"coverage":"truncated","unread_entries_only":58,"exclusions":{"permission_denied":58,"nested_mount":0,"symlink":0,"over_budget":0,"io_error":0}`),
		},
		{
			name:   "unread entries only",
			args:   []string{"work:atlas"},
			answer: ok(`{"source":"live","registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas","observation":{"kind":"directory","coverage":"truncated","unread_entries_only":3,"source":"live","subtree":{"file_count":18,"size_bytes":40960,"allocated_bytes":40960}}},"updated_count":1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk)\n" + strings.Replace(atlasFullLive, "Coverage:       full", "Coverage:       truncated", 1),
			stderr: "note: 3 entries could not be read\n",
		},
		{
			name:   "a partial reading replaced a complete one",
			args:   []string{"work:atlas", "--max-entries", "500"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "live", "subtree": {"file_count": 18, "size_bytes": 40960, "allocated_bytes": 40960}}}, "unchanged": [{"path": "atlas/a", "reason": "superseded"}], "unchanged_count": 1, "updated_count": 1, "replaced_full_observed_at": "2026-11-20T08:14:59.500000000Z"}`),
			sent:   `{"max_entry_count": 500}`,
			stdout: "Refreshed work:atlas (at least 18 files, 40.0 KiB on disk)\n" + atlasPartialLive,
			stderr: "note: the earlier complete reading of 2026-11-20 08:14 UTC was replaced by a partial one\n" +
				"note: 1 registered path under it kept what they had\n",
		},
		{
			name:   "a partial reading replaced none complete",
			args:   []string{"work:atlas", "--max-entries", "500"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "live", "subtree": {"file_count": 18, "size_bytes": 40960, "allocated_bytes": 40960}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1, "replaced_full_observed_at": null}`),
			sent:   `{"max_entry_count": 500}`,
			stdout: "Refreshed work:atlas (at least 18 files, 40.0 KiB on disk)\n" + atlasPartialLive,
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
			answer: refusal(422, "INCOMPLETE_COVERAGE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas"}`),
			sent:   `{"require_full": true}`,
			stderr: "error: work:atlas could not be read in full; nothing was written\n  to keep what can be read, as a lower bound: leave out --require-full\n",
			exit:   1,
		},
		{
			name:   "--require-full refused for an unregistered folder",
			args:   []string{"work:atlas", "--require-full"},
			answer: refusal(422, "INCOMPLETE_COVERAGE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "reason": "not_registered"}`),
			sent:   `{"require_full": true}`,
			stderr: "error: work:atlas could not be read in full; nothing was written\n  to keep what can be read, as a lower bound: leave out --require-full\n",
			exit:   1,
		},
		{
			name:   "the inventory in use cannot be read",
			args:   []string{"work:atlas"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable"}`),
			sent:   `{}`,
			stderr: "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing is gone, was replaced or cannot be opened\n" +
				"  to list it anew: varve inventory create work\n" +
				"  to use none: varve storage edit work --no-inventory\n" +
				"  to read it again: put its listing back where it was\n",
			exit: 1,
		},
		{
			name:   "the inventory in use is of a listing that ended early",
			args:   []string{"work:atlas"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable", "cause": "incomplete"}`),
			sent:   `{}`,
			stderr: "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing ended before it covered the storage\n" +
				"  to list it anew: varve inventory create work\n" +
				"  to use a complete listing: find its ID with varve inventory list work, then varve inventory use ID\n" +
				"  to use none: varve storage edit work --no-inventory\n",
			exit: 1,
		},
		{
			name:   "the inventory in use is of a Bucket listing with unread entries",
			args:   []string{"work:atlas"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable", "cause": "unread_entries"}`),
			sent:   `{}`,
			stderr: "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing could not read every entry of the storage\n" +
				"  to list it anew: varve inventory create work\n" +
				"  to use a complete listing: find its ID with varve inventory list work, then varve inventory use ID\n" +
				"  to use none: varve storage edit work --no-inventory\n",
			exit: 1,
		},
		{
			name:   "the inventory in use has more key indexes than a read keeps",
			args:   []string{"work:atlas"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "index_too_large"}`),
			sent:   `{}`,
			stderr: "error: the inventory in use for work cannot be read (inv_d6jf8q0fctc5g3p2m7k0): its listing's key indexes need more memory than a read keeps\n" +
				"  to use none: varve storage edit work --no-inventory\n",
			exit: 1,
		},
		{
			name:   "outside the inventory in use",
			args:   []string{"work:atlas"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id":"fs_d6jc2s8fctc5g3p2m7g0","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","reason":"outside_prefix","scope_prefix":"lab","path":"atlas"}`),
			sent:   `{}`,
			stderr: "error: work:atlas is not covered by the inventory in use (scope: work:lab)\n" +
				"  to see what it covers: varve ls work:lab\n" +
				"  to see the listings of work: varve inventory list work\n",
			exit: 1,
		},
		{
			name:   "from a listing named",
			args:   []string{"work:atlas", "--inventory", "inv_d6jf8q0fctc5g3p2m7k0"},
			answer: ok(`{"source": "inventory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 18, "size_bytes": 40960, "allocated_bytes": 40960}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			stdout: "Refreshed work:atlas (18 files, 40.0 KiB on disk, from inventory inv_d6jf8q0fctc5g3p2m7k0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jf8q0fctc5g3p2m7k0\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          18\n" +
				"On disk:        40.0 KiB\n" +
				"Size:           40.0 KiB\n",
		},
		{
			name:   "absent from an inventory",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "absent", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z"}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (absent, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           absent\n",
		},
		{
			name:   "a lower bound from an inventory",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 18, "size_bytes": 5017, "allocated_bytes": 8192}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (at least 18 files, 8.0 KiB on disk, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           directory\n" +
				"Coverage:       truncated\n" +
				"Files:          at least 18\n" +
				"On disk:        at least 8.0 KiB\n" +
				"Size:           at least 4.9 KiB\n",
		},
		{
			name:   "a size not known, live",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 86, "size_bytes": null, "allocated_bytes": null}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (86 files, — on disk)\n" + atlasReceiptPath +
				"Path measured:  0001-01-01 00:00 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          86\n" +
				"On disk:        —\n" +
				"Size:           —\n",
		},
		{
			name:   "a size not known beside a lower bound, from an inventory",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "truncated", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 18, "size_bytes": null, "allocated_bytes": null}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (at least 18 files, — on disk, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           directory\n" +
				"Coverage:       truncated\n" +
				"Files:          at least 18\n" +
				"On disk:        —\n" +
				"Size:           —\n",
		},
		{
			name:   "a file of no known length, from an inventory",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "file", "coverage": "truncated", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "entry": {"size_bytes": null, "allocated_bytes": null}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (— on disk, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           file\n" +
				"Coverage:       truncated\n" +
				"On disk:        —\n" +
				"Size:           —\n",
		},
		{
			name:   "a count in thousands, from an inventory",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "inventory", "inventory_id": "inv_d6jd41gfctc5g3p2m7j0", "observed_at": "2026-11-26T23:10:42.000000000Z", "subtree": {"file_count": 1204, "size_bytes": 52183852646, "allocated_bytes": 52183855104}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (1,204 files, 48.6 GiB on disk, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)\n" + atlasReceiptPath +
				"Path measured:  2026-11-26 23:10 UTC, inventory inv_d6jd41gfctc5g3p2m7j0\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          1,204\n" +
				"On disk:        48.6 GiB\n" +
				"Size:           48.6 GiB\n",
		},
		{
			name:   "one file",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 1, "size_bytes": 3, "allocated_bytes": 4096}}}, "unchanged": [], "unchanged_count": 0, "updated_count": 1}`),
			sent:   `{}`,
			stdout: "Refreshed work:atlas (1 file, 4.0 KiB on disk)\n" + atlasReceiptPath +
				"Path measured:  0001-01-01 00:00 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          1\n" +
				"On disk:        4.0 KiB\n" +
				"Size:           3 B\n",
		},
		{
			name:   "kept, beside an observation whose size is not known",
			args:   []string{"work:atlas"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas", "observation": {"kind": "directory", "coverage": "full", "source": "live", "subtree": {"file_count": 86, "size_bytes": null, "allocated_bytes": null}}}, "unchanged": [{"path": "atlas", "reason": "superseded"}], "unchanged_count": 1, "updated_count": 0}`),
			sent:   `{}`,
			stdout: "Kept work:atlas as it was: a later read has refreshed it\n" + atlasReceiptPath +
				"Path measured:  0001-01-01 00:00 UTC, live\n" +
				"Kind:           directory\n" +
				"Coverage:       full\n" +
				"Files:          86\n" +
				"On disk:        —\n" +
				"Size:           —\n",
		},
		{
			name:   "a listing named that does not list the path",
			args:   []string{"work:atlas", "--inventory", "inv_d6jf8q0fctc5g3p2m7k0"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "outside_prefix", "scope_prefix": "lab/data", "path": "atlas"}`),
			sent:   `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be read here: it lists work:lab/data, and work:atlas is not in that folder\n" +
				"  to see the listings of work: varve inventory list work\n",
			exit: 1,
		},
		{
			name:   "a listing named that cannot be read",
			args:   []string{"work:atlas", "--inventory", "inv_d6jf8q0fctc5g3p2m7k0"},
			answer: refusal(409, "INVENTORY_NOT_USABLE", `{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "inventory_id": "inv_d6jf8q0fctc5g3p2m7k0", "reason": "unreadable"}`),
			sent:   `{"inventory_id": "inv_d6jf8q0fctc5g3p2m7k0"}`,
			stderr: "error: inv_d6jf8q0fctc5g3p2m7k0 cannot be read here: its listing cannot be used as it is\n" +
				"  to see the listings of work: varve inventory list work\n",
			exit: 1,
		},
		{
			name:      "a root, waited for and put in use",
			args:      []string{"work:"},
			answer:    standInAnswer{201, standInPending},
			inventory: standInCompleted,
			sent:      `{}`,
			stdout:    "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, 1.2 TiB on disk), in use\n",
		},
		{
			name:      "a root whose listing failed",
			args:      []string{"work:"},
			answer:    standInAnswer{201, standInPending},
			inventory: standInFailed,
			sent:      `{}`,
			stdout:    "inv_d6jf8q0fctc5g3p2m7k0 failed\n",
			stderr:    "error: the listing of work failed: the disk went away\n",
			exit:      1,
		},
		{
			name:   "a root with --no-wait",
			args:   []string{"work:", "--no-wait"},
			answer: standInAnswer{201, standInPending},
			sent:   `{}`,
			stdout: "inv_d6jf8q0fctc5g3p2m7k0 pending\n",
		},
		{
			name:   "-o json prints the answer",
			args:   []string{"work:atlas", "-o", "json"},
			answer: ok(`{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas"}, "unchanged": [], "unchanged_count": 0, "updated_count": 1, "replaced_full_observed_at": "2026-11-20T08:14:59.500000000Z"}`),
			sent:   `{}`,
			json:   `{"source": "live", "registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas"}, "unchanged": [], "unchanged_count": 0, "updated_count": 1, "replaced_full_observed_at": "2026-11-20T08:14:59.500000000Z"}`,
		},
		{
			name:      "-o json of a root whose listing failed",
			args:      []string{"work:", "-o", "json"},
			answer:    standInAnswer{201, standInPending},
			inventory: standInFailed,
			sent:      `{}`,
			json:      `{"created": true, "inventory": ` + standInFailed + `}`,
			exit:      1,
		},
		{
			name:      "-o json of a root waited for keeps the wire: the answer with only its inventory replaced, as getInventory last gave it",
			args:      []string{"work:", "-o", "json"},
			answer:    standInAnswer{201, `{"created": true, "joined_at": "2026-11-20T10:00:00.5Z", "inventory": {"id": "inv_d6jf8q0fctc5g3p2m7k0", "storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "status": "pending", "in_use": false, "progress": null}}`},
			inventory: `{"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "in_use": true, "use_error": null, "started_at": "2026-11-20T10:00:00.123456789Z", "future": [1], "result": {"coverage": "full", "file_count": 1, "size_bytes": 2}}`,
			sent:      `{}`,
			json:      `{"created": true, "joined_at": "2026-11-20T10:00:00.5Z", "inventory": {"id": "inv_d6jf8q0fctc5g3p2m7k0", "status": "completed", "in_use": true, "use_error": null, "started_at": "2026-11-20T10:00:00.123456789Z", "future": [1], "result": {"coverage": "full", "file_count": 1, "size_bytes": 2}}}`,
		},
		{
			name:   "the receipt of a path with a description and tags",
			args:   []string{"work:runs"},
			answer: ok(`{"source":"live","registration":` + receiptPath + `,"updated_count":2,"unchanged_count":1,"unchanged":[{"path":"runs/a","reason":"superseded"}]}`),
			sent:   `{}`,
			stdout: "Refreshed work:runs\n" + receiptFields,
			stderr: "note: 1 registered path under it kept what they had\n",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			routes := map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInStorage)},
				refreshWork:                {c.answer},
				listWork:                   {c.answer},
			}
			if c.inventory != "" {
				routes[inventoryRoute] = []standInAnswer{ok(c.inventory)}
			}
			server, stand := serveRoutes(t, routes)

			got := runAgainst(t, server, append([]string{"refresh"}, c.args...)...)
			if c.json != "" {
				if !sameJSON(t, got.stdout, c.json) {
					t.Errorf("stdout = %s, want %s", got.stdout, c.json)
				}
				got.stdout = ""
			}
			got.check(t, commandRun{stdout: c.stdout, stderr: c.stderr, exit: c.exit})

			want := []string{"GET /api/v1/storage/work", listWork}
			if path := strings.TrimPrefix(c.args[0], "work:"); path != "" {
				want[1] = refreshWork + "?path=" + path
			}
			if c.inventory != "" {
				want = append(want, inventoryRoute)
			}
			if got := sentRequests(stand); !slices.Equal(got, want) {
				t.Errorf("requests %q, want %q", got, want)
			}
			if body := stand.sent[1].body; !sameJSON(t, body, c.sent) {
				t.Errorf("sent %s, want %s", body, c.sent)
			}
		})
	}
}

// refreshWork and listWork are the refreshPath and the createInventory of the
// stand-in Filesystem work.
const (
	refreshWork = "POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/path/refresh"
	listWork    = "POST /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/inventories"
)

// sentRequests are the requests the stand-in server was sent, as
// "METHOD /path?query", in order.
func sentRequests(stand *standInRoutes) []string {
	stand.mu.Lock()
	defer stand.mu.Unlock()

	var sent []string
	for _, request := range stand.sent {
		line := request.route
		if request.query != "" {
			line += "?" + request.query
		}
		sent = append(sent, line)
	}

	return sent
}

func TestRefreshURIMountReceipts(t *testing.T) {
	disk := testtemp.NewDisk(t)
	locator := disk.Address.String()

	mount := disk.Path
	child := "devbox:" + filepath.Join(disk.Path, "atlas")
	receiptPath := "Path:           " + child + "\n" +
		"Registered:     0001-01-01 00:00 UTC\n" +
		"Path measured:  0001-01-01 00:00 UTC, live\n" +
		"Kind:           directory\n" +
		"Coverage:       full\n" +
		"Files:          18\n" +
		"On disk:        40.0 KiB\n" +
		"Size:           40.0 KiB\n"
	for _, tc := range []struct {
		name, suffix string
		answer       standInAnswer
		want         string
	}{
		{"refreshed", "/atlas", ok(`{"registration": {"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas","observation":` + standInObserved + `}}`), "Refreshed " + child + " (18 files, 40.0 KiB on disk)\n" + receiptPath},
		{"kept", "/atlas", kept("superseded", 1), "Kept " + child + " as it was: a later read has refreshed it\n" + receiptPath},
		{"completed root", "", standInAnswer{201, standInPending}, "inv_d6jf8q0fctc5g3p2m7k0 completed (48,210 files, 1.2 TiB on disk), in use\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := unnamedRoutes(t, mount)
			routes[refreshWork], routes[listWork] = []standInAnswer{tc.answer}, []standInAnswer{tc.answer}
			routes["GET /api/v1/inventories/inv_d6jf8q0fctc5g3p2m7k0"] = []standInAnswer{ok(standInCompleted)}
			server, _ := serveRoutes(t, routes)

			got := runAgainst(t, server, "refresh", locator+tc.suffix)
			got.check(t, commandRun{stdout: tc.want})
		})
	}
}
