// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

// The routes of the Filesystem work's registered paths and of a level of
// its entries.
const (
	workPathsRoute   = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/paths"
	workEntriesRoute = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/entries"
)

// workRoutes answer a lookup of the Filesystem work by its slug, and with
// answer its registered paths, a level of its entries and a query of
// paths.
func workRoutes(answer string) map[string][]standInAnswer {
	return map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		workPathsRoute:             {ok(answer)},
		workEntriesRoute:           {ok(answer)},
		"POST /api/v1/paths/query": {ok(answer)},
	}
}

const (
	noPaths   = `{"items": [], "next_cursor": null, "total": 0}`
	noEntries = `{"items": [], "next_cursor": null, "total": 0, "listing": {"source": "live", "coverage": "full"}, "warnings": []}`
)

// TestLsSourceLines checks the lines ls prints above a level of a Bucket:
// where the listing came from, then the step to its folder totals, where
// plain du could read them. du is suggested where it reads the same way
// as the listing did; a level read from a saved listing, or anonymously
// from a Bucket that is not anonymous, or from Azure whose namespace is not
// known, says that its folder totals come from a saved listing; a flat
// Azure namespace read anonymously suggests du of the prefix.
func TestLsSourceLines(t *testing.T) {
	const gcs = `"id":"bk_d6jc2u0fctc5g3p2m7hg","protocol":"gcs","uri":"gs://lab","options":{}`
	const s3 = `"id":"bk_d6jc2u0fctc5g3p2m7hg","protocol":"s3","uri":"s3://lab","options":{"region":"eu-west-1"}`
	const r2 = `"id":"bk_d6jc2u0fctc5g3p2m7hg","protocol":"s3","uri":"s3://lab","options":{"endpoint_url":"https://example.r2.cloudflarestorage.com"}`
	const azure = `"id":"bk_d6jc2u0fctc5g3p2m7hg","protocol":"azure_blob","uri":"az://mediastore/lab","options":{}`
	const du = "For folder totals: varve du lab:runs/"
	const saved = "Folder totals in ls come from a saved listing."
	anonymous := []string{"--anonymous"}

	for _, tc := range []struct {
		name, fields, word string
		kind               apiv1.EntryKind
		public             []string
		hint               string
	}{
		{"s3", s3, "lab:runs/", apiv1.EntryKindObjectAndPrefix, nil, du},
		{"gcs", gcs, "lab:runs/", apiv1.EntryKindObjectAndPrefix, nil, du},
		{"r2", r2, "lab:runs/", apiv1.EntryKindObjectAndPrefix, nil, du},
		{"azure namespace unknown", azure, "lab:runs/", apiv1.EntryKindObjectAndPrefix, nil, saved},
		{"inventory in use", s3 + `,"inventory_id":"` + standInInventoryID + `"`, "lab:runs/", apiv1.EntryKindObjectAndPrefix, nil, saved},
		{"anonymous override", s3, "lab:runs/", apiv1.EntryKindObjectAndPrefix, anonymous, saved},
		{"anonymous bucket", s3 + `,"anonymous":true`, "lab:runs/", apiv1.EntryKindObjectAndPrefix, anonymous, du},
		{"public azure prefix", `"uri":"az://acct/cont"`, "az://acct/cont/runs/", apiv1.EntryKindPrefix, anonymous,
			"For prefix totals: varve du --anonymous az://acct/cont/runs/"},
		{"public s3 prefix in a region", `"uri":"s3://pub"`, "s3://pub/runs/", apiv1.EntryKindPrefix, []string{"--anonymous", "--s3-region", "eu-west-1"},
			"For prefix totals: varve du --anonymous --s3-region eu-west-1 s3://pub/runs/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var st apiv1.Storage
			if err := json.Unmarshal([]byte(`{"kind":"bucket","reader":"server",`+tc.fields+`}`), &st); err != nil {
				t.Fatal(err)
			}
			listing := apiv1.EntryListing{Source: apiv1.SourceLive}
			rows := []apiv1.Entry{{Kind: tc.kind}}
			got := entrySourceText(thisHost(), time.Time{}, listing, rows, st, tc.word, tc.public)
			if want := "Listed live at 00:00 UTC · one level\n" + tc.hint; got != want {
				t.Errorf("source lines = %q, want %q", got, want)
			}
		})
	}
}

// TestRootIsSentAsItsPath checks that a storage's root is sent as the path
// "", in under_path of listPaths and in the filter of queryPaths, as
// any other path is.
func TestRootIsSentAsItsPath(t *testing.T) {
	const query = "POST /api/v1/paths/query"
	for _, tc := range []struct {
		args  []string
		route string
		want  string
	}{
		{[]string{"paths", "--nearest", "work:"}, workPathsRoute, "under_path=&nearest_descendants=true"},
		{[]string{"paths", "work:"}, query, `{"filter":{"storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":""}}`},
		{[]string{"find", "work:"}, query, `{"filter":{"storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":""}}`},
		{[]string{"search", "atlas", "--in", "work:"}, query, `{"filter":{"query":"\"atlas\"","storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":""}}`},
	} {
		server, stand := serveRoutes(t, workRoutes(noPaths))
		runAgainst(t, server, tc.args...).succeeds(t, tc.args...)
		stand.mu.Lock()
		var got []string
		for _, sent := range stand.sent {
			if sent.route == tc.route {
				got = append(got, sent.query+sent.body)
			}
		}
		stand.mu.Unlock()
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%v: sent %q, want %q", tc.args, got, tc.want)
		}
	}
}

// TestEntrySizeCells checks the size cells of ls: a file's or an object's
// own size alone, the subtree's for every other kind, unknown when it has
// none, and a folder that could not be read unreadable under SIZE and ON
// DISK.
func TestEntrySizeCells(t *testing.T) {
	entry := &apiv1.EntryFacts{SizeBytes: new(int64(512))}
	denied, ioError := apiv1.EntryIssuePermissionDenied, apiv1.EntryIssueIoError
	unread := &apiv1.SubtreeFacts{SizeBytes: new(int64(0)), AllocatedBytes: new(int64(0))}
	for _, c := range []struct {
		entry   apiv1.Entry
		figures listFigures
		header  string
		want    string
	}{
		{apiv1.Entry{Kind: apiv1.EntryKindObject, Entry: entry}, listFigures{}, "SIZE", "512 B"},
		{apiv1.Entry{Kind: apiv1.EntryKindObjectAndPrefix, Entry: entry}, listFigures{}, "SIZE", "—"},
		{apiv1.Entry{Kind: apiv1.EntryKindObjectAndPrefix, Entry: entry, Subtree: &apiv1.SubtreeFacts{SizeBytes: new(int64(2048))}}, listFigures{}, "SIZE", "2.0 KiB"},
		{apiv1.Entry{Kind: apiv1.EntryKindDirectory, Issue: &denied, Subtree: unread}, listFigures{disk: true, wide: true}, "SIZE", "unreadable"},
		{apiv1.Entry{Kind: apiv1.EntryKindDirectory, Issue: &denied, Subtree: unread}, listFigures{disk: true, wide: true}, "ON DISK", "unreadable"},
		{apiv1.Entry{Kind: apiv1.EntryKindDirectory, Issue: &ioError, Subtree: unread}, listFigures{disk: true, wide: true}, "SIZE", "unreadable"},
		{apiv1.Entry{Kind: apiv1.EntryKindDirectory, Issue: &ioError, Subtree: unread}, listFigures{disk: true, wide: true}, "ON DISK", "unreadable"},
	} {
		found := false
		for _, column := range (&session{app: &app{host: thisHost()}}).entryColumns(c.figures, false) {
			if column.header == c.header {
				found = true
				if got := column.text(c.entry); got != c.want {
					t.Errorf("%s of %s = %q, want %q", c.header, c.entry.Kind, got, c.want)
				}
			}
		}
		if !found {
			t.Errorf("no %s column in %+v", c.header, c.figures)
		}
	}
}

// TestLsAllJoinsThePages checks the one body ls --all -o json prints for
// the pages of a level: their items in order, the last page's listing as
// it was answered, its coverage truncated where an earlier page's was
// unless only unread entries cut each, every warning summed but
// unread_entries, which counts the whole storage on each page, and the
// count of the entries joined where the pages have no total.
func TestLsAllJoinsThePages(t *testing.T) {
	// A page of the level lake/ of an inventory, with listing and warnings
	// as given.
	page := func(name, next, total, listing, warnings string) standInAnswer {
		return ok(`{"items":[{"path":"lake/` + name + `","display_name":"` + name + `","kind":"file"}],"next_cursor":` + next + `,"total":` + total +
			`,"listing":{"source":"inventory","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","observed_at":"2026-11-20T10:00:00Z",` + listing + `},"warnings":[` + warnings + `]}`)
	}
	const unread = `{"code":"unread_entries","count":3}`

	// joined is the body printed of the files named, under the last
	// listing, with total and warnings.
	joined := func(names, total, listing, warnings string) string {
		var items []string
		for _, name := range strings.Split(names, ",") {
			items = append(items, `{"path":"lake/`+name+`","display_name":"`+name+`","kind":"file"}`)
		}
		return `{"items":[` + strings.Join(items, ",") + `],"next_cursor":null,"total":` + total +
			`,"listing":{"source":"inventory","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","observed_at":"2026-11-20T10:00:00Z",` + listing + `},"warnings":[` + warnings + `]}`
	}

	for _, tc := range []struct {
		name  string
		pages []standInAnswer
		want  string
	}{
		{"the last listing as answered", []standInAnswer{
			ok(`{"items": [{"name": "a"}], "next_cursor": "c2", "total": 2, "listing": {"source": "live", "coverage": "truncated", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": [{"code": "unreadable", "count": 2}]}`),
			ok(`{"items": [{"name": "b"}], "next_cursor": null, "total": 2, "listing": {"source": "live", "coverage": "full", "observed_at": "2026-11-20T10:00:01.123456789Z", "inventory_id": null, "future": true}, "warnings": [{"code": "unreadable", "count": 3}]}`),
		}, `{"items": [{"name": "a"}, {"name": "b"}], "next_cursor": null, "total": 2, "listing": {"source": "live", "coverage": "truncated", "observed_at": "2026-11-20T10:00:01.123456789Z", "inventory_id": null, "future": true}, "warnings": [{"code": "unreadable", "count": 5}]}`},
		{"unread entries count the storage once", []standInAnswer{
			page("a", `"c2"`, "3", `"coverage":"full"`, `{"code":"unread_entries","count":5},{"code":"unknown_lengths","count":1}`),
			page("b", `"c3"`, "3", `"coverage":"full"`, `{"code":"unread_entries","count":5},{"code":"unknown_lengths","count":2}`),
			page("c", "null", "3", `"coverage":"full"`, `{"code":"unread_entries","count":5},{"code":"unknown_lengths","count":4}`),
		}, joined("a,b,c", "3", `"coverage":"full"`, `{"code":"unread_entries","count":5},{"code":"unknown_lengths","count":7}`)},
		{"a truncation not explained", []standInAnswer{
			page("a", `"c2"`, "2", `"coverage":"truncated"`, ""),
			page("b", "null", "2", `"coverage":"truncated","unread_entries_only":3`, unread),
		}, joined("a,b", "2", `"coverage":"truncated"`, unread)},
		{"only unread entries", []standInAnswer{
			page("a", `"c2"`, "2", `"coverage":"truncated","unread_entries_only":3`, ""),
			page("b", "null", "2", `"coverage":"truncated","unread_entries_only":3`, unread),
		}, joined("a,b", "2", `"coverage":"truncated","unread_entries_only":3`, unread)},
		{"a full first page", []standInAnswer{
			page("a", `"c2"`, "2", `"coverage":"full"`, ""),
			page("b", "null", "2", `"coverage":"truncated","unread_entries_only":3`, unread),
		}, joined("a,b", "2", `"coverage":"truncated","unread_entries_only":3`, unread)},
		{"no total", []standInAnswer{
			page("a", `"c2"`, "null", `"coverage":"full"`, ""),
			page("b", "null", "null", `"coverage":"full"`, ""),
		}, joined("a,b", "2", `"coverage":"full"`, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive":                         {ok(standInArchive)},
				"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": tc.pages,
				"POST /api/v1/paths/query":                            {ok(noPaths)},
			})

			got := runAgainst(t, server, "ls", "archive:lake/", "--all", "-o", "json")
			if got.exit != 0 || got.stderr != "" || !sameJSON(t, got.stdout, tc.want) {
				t.Errorf("exit %d, stderr %q, stdout %s; want %s", got.exit, got.stderr, got.stdout, tc.want)
			}
		})
	}
}

// TestLsAllNotesOfAJoinedLevel checks the table of ls --all whose last
// page was cut by unread entries alone: its FILES exact and a note of the
// entries not read when every page was cut by them alone, and otherwise
// lower bounds and a warning that the listing is not complete.
func TestLsAllNotesOfAJoinedLevel(t *testing.T) {
	const last = `{"items":[{"display_name":"dir","kind":"directory","subtree":{"file_count":2}}],"next_cursor":null,"total":2,
		"listing":{"source":"inventory","observed_at":"2026-11-20T10:00:00Z","coverage":"truncated","unread_entries_only":3},"warnings":[{"code":"unread_entries","count":3}]}`
	const header = "Inventory as of 2026-11-20 10:00 UTC · @AGE@\nNAME  KIND       FILES  ON DISK  MODIFIED  REGISTERED\na     file           1        —  —         \n"
	exact := commandRun{
		stdout: header + "dir   directory      2        —  —         \n",
		stderr: "note: 3 entries could not be read\n",
	}

	for _, tc := range []struct {
		name, firstListing string
		want               commandRun
	}{
		{"a truncation not explained", `"coverage":"truncated"`, commandRun{
			stdout: header + "dir   directory     ≥2        —  —         \n",
			stderr: "warning: unread_entries: 3\nwarning: the listing is not complete\n",
		}},
		{"only unread entries", `"coverage":"truncated","unread_entries_only":3`, exact},
		{"a full first page", `"coverage":"full"`, exact},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := `{"items":[{"display_name":"a","kind":"file"}],"next_cursor":"c2","total":2,
				"listing":{"source":"inventory","observed_at":"2026-11-20T10:00:00Z",` + tc.firstListing + `},"warnings":[]}`
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInStorage)},
				workEntriesRoute:           {ok(first), ok(last)},
				"POST /api/v1/paths/query": {ok(noPaths)},
			})

			got := runAgainst(t, server, "ls", "work:", "--all")
			got.check(t, commandRun{stdout: withInventoryAge(tc.want.stdout, got.stdout), stderr: tc.want.stderr})
		})
	}
}

func TestLsContentsFitsNameInTerminalCells(t *testing.T) {
	entries := []apiv1.Entry{
		{DisplayName: "報告報告報告報告報告", Kind: apiv1.EntryKindFile},
		{DisplayName: "ascii", Kind: apiv1.EntryKindFile},
	}
	s := &session{app: &app{host: thisHost()}}
	var out bytes.Buffer
	if err := writeList(&out, formatTable, listOptions{noHeader: true, width: 34}, s.entryColumns(listFigures{}, false), entries); err != nil {
		t.Fatal(err)
	}

	want := "報告報告…報告報告  file  1  —  —  \n" +
		"ascii              file  1  —  —  \n"
	if got := out.String(); got != want {
		t.Errorf("ls table = %q, want %q", got, want)
	}
}

// TestLsContentsBoundsATruncatedListing checks that ls of a truncated
// inventory puts ≥ before a folder's FILES, ON DISK and wide SIZE, as du
// does, keeps an unknown size a dash and a file's own totals exact, and
// prints a complete listing's figures bare.
func TestLsContentsBoundsATruncatedListing(t *testing.T) {
	const answer = `{"items": [` +
		`{"display_name": "dir", "kind": "directory", "subtree": {"file_count": 2, "size_bytes": 110, "allocated_bytes": 8192, "last_modified_at": null}},` +
		`{"display_name": "nolength", "kind": "directory", "subtree": {"file_count": 3, "size_bytes": null, "allocated_bytes": null, "last_modified_at": null}},` +
		`{"display_name": "note", "kind": "file", "entry": {"size_bytes": 512, "allocated_bytes": 4096, "last_modified_at": null}}` +
		`], "next_cursor": null, "total": 3, "listing": {"source": "inventory", "coverage": "COVERAGE", "observed_at": "2026-11-27T17:17:00.000000000Z", "inventory_id": "inv_dc4rmfvopm3t1ph1jjvg"}, "warnings": []}`

	for _, c := range []struct {
		coverage string
		want     string
		stderr   string
	}{
		{"truncated", "Inventory as of 2026-11-27 17:17 UTC · @AGE@\n" +
			"NAME      KIND       FILES   ON DISK  MODIFIED  REGISTERED    SIZE  ISSUE\n" +
			"dir       directory     ≥2  ≥8.0 KiB  —                     ≥110 B  —\n" +
			"nolength  directory     ≥3         —  —                          —  —\n" +
			"note      file           1   4.0 KiB  —                      512 B  —\n",
			"warning: the listing is not complete\n"},
		{"full", "Inventory as of 2026-11-27 17:17 UTC · @AGE@\n" +
			"NAME      KIND       FILES  ON DISK  MODIFIED  REGISTERED   SIZE  ISSUE\n" +
			"dir       directory      2  8.0 KiB  —                     110 B  —\n" +
			"nolength  directory      3        —  —                         —  —\n" +
			"note      file           1  4.0 KiB  —                     512 B  —\n",
			""},
	} {
		server, _ := serveRoutes(t, workRoutes(strings.Replace(answer, "COVERAGE", c.coverage, 1)))
		got := runAgainst(t, server, "ls", "work:", "-o", "wide")
		got.check(t, commandRun{stdout: withInventoryAge(c.want, got.stdout), stderr: c.stderr})
	}
}

// TestPathsNoneRegistered checks paths, with --nearest and without, of a
// folder with no registered path: -o tsv prints its header row alone,
// with --all too, and nothing with --no-header; a table prints nothing on
// standard output and a note on standard error, with the steps that would
// give the folder figures: to see what is in it, to list it live or to
// take an inventory, where each can be done, then to register it.
func TestPathsNoneRegistered(t *testing.T) {
	const bucketID = "bk_d6jc2u0fctc5g3p2m7hg"
	const fsID = "fs_d6jc2s8fctc5g3p2m7g0"
	const archiveFS = `{"id":"` + fsID + `","slug":"archive","kind":"filesystem","live_listing":true,"filesystem":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","path":"/mnt/work"}}`
	const nearestHeader = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n"
	const queryHeader = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tunsized_files\tunmeasured_entries\n"
	archive := func(id, storage, record string) map[string][]standInAnswer {
		routes := map[string][]standInAnswer{
			"GET /api/v1/storage/archive":          {ok(storage)},
			"GET /api/v1/storage/" + id + "/paths": {ok(noPaths)},
		}
		if record != "" {
			routes["GET /api/v1/record"] = []standInAnswer{ok(record)}
		}
		return routes
	}
	const register = "  to register it: varve register archive:reports\n"

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   commandRun
	}{
		{"a Bucket with an inventory", archive(bucketID, folderNoteBucket("example-archive", true, true), ""), []string{"paths", "--nearest", "archive:reports"},
			commandRun{stderr: "note: no registered paths under archive:reports\n  to see what is in it: varve ls archive:reports\n" + register}},
		{"a Bucket with none", archive(bucketID, folderNoteBucket("example-archive", false, false), ""), []string{"paths", "--nearest", "archive:reports"},
			commandRun{stderr: "note: no registered paths under archive:reports\n  to take an inventory: varve inventory create archive\n" + register}},
		{"a Bucket read on the client", archive(bucketID, strings.Replace(folderNoteBucket("example-archive", true, false), `"server"`, `"client"`, 1), ""), []string{"paths", "--nearest", "archive:reports"},
			commandRun{stderr: "note: no registered paths under archive:reports\n  to take an inventory: varve inventory create archive\n" + register}},
		{"a directory Bucket", archive(bucketID, folderNoteBucket("example-archive--zone--x-s3", true, false), ""), []string{"paths", "--nearest", "archive:reports"},
			commandRun{stderr: "note: no registered paths under archive:reports\n" + register}},
		{"a Filesystem that lists live", archive(fsID, archiveFS, `{"own_machine":`+standInMachine+`}`), []string{"paths", "--nearest", "archive:reports"},
			commandRun{stderr: "note: no registered paths under archive:reports\n  to list this folder live: varve ls archive:reports --live\n" + register}},
		{"a Filesystem of another machine", archive(fsID, archiveFS, `{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`), []string{"paths", "--nearest", "archive:reports"},
			commandRun{stderr: "note: no registered paths under archive:reports\n" + register}},
		{"every registered path", workRoutes(noPaths), []string{"paths", "work:"},
			commandRun{stderr: "note: no registered paths at or under work:\n  to take an inventory: varve inventory create work\n  to register it: varve register work:\n"}},
		{"nearest tsv", workRoutes(noPaths), []string{"paths", "--nearest", "work:", "-o", "tsv"}, commandRun{stdout: nearestHeader}},
		{"nearest tsv all", workRoutes(noPaths), []string{"paths", "--nearest", "work:", "-o", "tsv", "--all"}, commandRun{stdout: nearestHeader}},
		{"nearest tsv no header", workRoutes(noPaths), []string{"paths", "--nearest", "work:", "-o", "tsv", "--no-header"}, commandRun{}},
		{"tsv", workRoutes(noPaths), []string{"paths", "work:", "-o", "tsv"}, commandRun{stdout: queryHeader}},
		{"tsv all", workRoutes(noPaths), []string{"paths", "work:", "-o", "tsv", "--all"}, commandRun{stdout: queryHeader}},
		{"tsv no header", workRoutes(noPaths), []string{"paths", "work:", "-o", "tsv", "--no-header"}, commandRun{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, tc.routes)
			runAgainst(t, server, tc.args...).check(t, tc.want)
		})
	}
}

// TestLsPathNotInInventory checks ls of a path whose listing is refused.
// A path the inventory in use lacks (reason not_in_inventory) is said to
// be absent from it, with the target as typed. So is one of a storage resolved
// before its first inventory was put in use. The step to read it live
// follows where ls could: storage that the server reads and lists live, and
// that is not a directory Bucket. A
// path refused for another reason keeps the server's words, although a
// usage report read after it, of an inventory put in use since, has
// nothing at the path. -o json prints the operation's error whole.
func TestLsPathNotInInventory(t *testing.T) {
	const bucketID = "bk_d6jc2u0fctc5g3p2m7hg"
	const fsID = "fs_d6jc2s8fctc5g3p2m7g0"
	const ownMachine = `{"own_machine":` + standInMachine + `}`
	const otherMachine = `{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`
	refused := func(message, reason string) standInAnswer {
		return standInAnswer{http.StatusBadRequest, `{"error": {"code": "INVALID_PATH", "message": "` + message + `", "details": {"path": "missing"` + reason + `}, "request_id": null}}`}
	}
	absent := refused("the inventory lacks this path", `, "reason": "not_in_inventory"`)
	liveAbsent := refused("selected path does not exist", "")
	notAContainer := refused("selected path is not a container", `, "reason": "not_a_folder"`)

	// work is a Filesystem of devbox, the record's own machine, with an
	// inventory in use, that lists live.
	work := strings.Replace(standInWork, `"filesystem": {`, `"filesystem": {"machine_id":"mch_d6jc2rofctc5g3p2m7f0",`, 1)
	work = strings.TrimSuffix(work, "}") + `,"inventory_id":"` + standInInventoryID + `","live_listing":true}`
	notLive := strings.Replace(work, `"live_listing":true`, `"live_listing":false`, 1)
	routes := func(slug, id, storage, record string, entries standInAnswer) map[string][]standInAnswer {
		routes := map[string][]standInAnswer{
			"GET /api/v1/storage/" + slug:            {ok(storage)},
			"GET /api/v1/storage/" + id + "/entries": {entries},
			"GET /api/v1/storage/" + id + "/usage":   {ok(`{"kind": null, "coverage": "full"}`)},
		}
		if record != "" {
			routes["GET /api/v1/record"] = []standInAnswer{ok(record)}
		}
		return routes
	}
	inWork := func(storage, record string, entries standInAnswer) map[string][]standInAnswer {
		return routes("work", fsID, storage, record, entries)
	}
	inArchive := func(storage string) map[string][]standInAnswer {
		return routes("archive", bucketID, storage, "", absent)
	}
	const notInWork = "error: no such path in the inventory in use: work:missing\n"
	const notInArchive = "error: no such path in the inventory in use: archive:missing\n"

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		stderr string
	}{
		{"a Filesystem that lists live", inWork(work, ownMachine, absent), []string{"ls", "work:missing"},
			notInWork + "  to read it live: varve ls work:missing --live\n"},
		{"a target that looks like a flag", inWork(work, ownMachine, absent), []string{"ls", "--", "-missing"},
			"error: no such path in the inventory in use: -missing\n  to read it live: varve ls --live -- -missing\n"},
		{"a Filesystem that does not list live", inWork(notLive, ownMachine, absent), []string{"ls", "work:missing"}, notInWork},
		{"a Filesystem of another machine", inWork(work, otherMachine, absent), []string{"ls", "work:missing"}, notInWork},
		{"no machine of its own", inWork(work, `{"own_machine":null}`, absent), []string{"ls", "work:missing"}, notInWork},
		{"no record", inWork(work, "", absent), []string{"ls", "work:missing"}, notInWork},
		{"resolved before its first inventory", inWork(standInWork, "", absent), []string{"ls", "work:missing"}, notInWork},
		{"a Bucket that lists live", inArchive(folderNoteBucket("example-archive", true, true)), []string{"ls", "archive:missing"},
			notInArchive + "  to read it live: varve ls archive:missing --live\n"},
		{"a Bucket that does not list live", inArchive(folderNoteBucket("example-archive", false, true)), []string{"ls", "archive:missing"}, notInArchive},
		{"a Bucket read on the client", inArchive(strings.Replace(folderNoteBucket("example-archive", true, true), `"server"`, `"client"`, 1)), []string{"ls", "archive:missing"}, notInArchive},
		{"a directory Bucket", inArchive(folderNoteBucket("example-archive--zone--x-s3", true, true)), []string{"ls", "archive:missing"}, notInArchive},
		{"a typed URI", lsRedactRoutes([]standInAnswer{absent}, nil), []string{"ls", "s3://fixture-bucket/missing"},
			"error: no such path in the inventory in use: s3://fixture-bucket/missing\n"},
		{"not a folder", inWork(work, ownMachine, notAContainer), []string{"ls", "work:missing"}, "error: selected path is not a container\n"},
		{"no reason", inWork(work, ownMachine, liveAbsent), []string{"ls", "work:missing"}, "error: selected path does not exist\n"},
		{"json", inWork(work, ownMachine, absent), []string{"ls", "work:missing", "-o", "json"},
			"{\n  \"error\": {\n    \"code\": \"INVALID_PATH\",\n    \"details\": {\n      \"path\": \"missing\",\n      \"reason\": \"not_in_inventory\"\n    },\n" +
				"    \"message\": \"the inventory lacks this path\",\n    \"request_id\": null\n  }\n}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			working, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("VARVE_PATH_MAP", filepath.Join(working, "-missing")+"=work:missing")

			server, _ := serveRoutes(t, tc.routes)
			runAgainst(t, server, tc.args...).check(t, commandRun{stderr: tc.stderr, exit: 1})
		})
	}
}

func TestListSortFlags(t *testing.T) {
	for _, field := range []struct {
		word, registered, contents string
	}{
		{"name", "", "name"},
		{"path", "path", ""},
		{"kind", "kind", "kind"},
		{"size", "size", "size"},
		{"on_disk", "on_disk", "on_disk"},
		{"file_size", "file_size", "file_size"},
		{"files", "files", "files"},
		{"modified", "modified", "modified"},
		{"registered", "registered", "registered"},
		{"issue", "", "issue"},
		{"allocated", "", ""},
		{"tags", "tags", "tags"},
		{"", "", ""}, // Standalone --reverse on registered paths.
	} {
		for _, form := range []struct {
			name, answer, sort string
		}{
			{"registered", noPaths, field.registered},
			{"contents", noEntries, field.contents},
		} {
			for _, direction := range []string{"default", "reverse"} {
				word := field.word
				if word == "" {
					if form.name != "registered" || direction != "reverse" {
						continue
					}
					word = "no-sort"
				}

				t.Run(form.name+"/"+word+"/"+direction, func(t *testing.T) {
					server, stand := serveRoutes(t, workRoutes(form.answer))
					args := []string{"paths", "work:", "--nearest", "-o", "tsv"}
					route, query := workPathsRoute, url.Values{"under_path": {""}, "nearest_descendants": {"true"}}
					if form.name == "contents" {
						args = []string{"ls", "work:", "-o", "tsv"}
						route, query = workEntriesRoute, url.Values{"path": {""}, "source": {"live"}}
					}
					if field.word != "" {
						args = append(args, "--sort", field.word)
						query.Set("sort", form.sort)
					}
					if direction == "reverse" {
						args = append(args, "--reverse")
						query.Set("direction", "desc")
					}

					got := runAgainst(t, server, args...)
					if field.word != "" && form.sort == "" {
						if got.exit != 2 || got.stdout != "" || !strings.Contains(got.stderr, `got "`+field.word+`"`) {
							t.Errorf("unknown sort: exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
						}
						if sent := stand.queries(route); len(sent) != 0 {
							t.Errorf("listing requests = %q, want none", sent)
						}
						return
					}

					got.succeeds(t, args...)
					checkListingQueries(t, stand.queries(route), query.Encode())
				})
			}
		}
	}
}

func TestListSortPropagatesAcrossPages(t *testing.T) {
	const route = "GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/paths"
	first := strings.Replace(noPaths, `"next_cursor": null`, `"next_cursor": "c2"`, 1)
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		route:                      {ok(first), ok(noPaths)},
	})

	_, stderr, exit := runCommand(t, []string{"paths", "work:", "--nearest", "--all", "--sort", "file_size", "--reverse", "-o", "tsv", "--endpoint", server.URL})
	if exit != 0 {
		t.Fatalf("exit %d, stderr %q, want success", exit, stderr)
	}

	checkListingQueries(t, stand.queries(route),
		"direction=desc&nearest_descendants=true&sort=file_size&under_path=",
		"cursor=c2&direction=desc&nearest_descendants=true&sort=file_size&under_path=",
	)
}

func checkListingQueries(t *testing.T, sent []string, want ...string) {
	t.Helper()
	if len(sent) != len(want) {
		t.Fatalf("listing queries = %q, want %q", sent, want)
	}
	for i, raw := range sent {
		query, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatalf("listing request %d: invalid query %q: %v", i+1, raw, err)
		}
		if query.Encode() != want[i] {
			t.Errorf("listing request %d: query = %q, want %q", i+1, query.Encode(), want[i])
		}
	}
}

// TestMultiNameLimit checks a read that reached its limit on files with
// several names (multi_name_limit): ls lists the level and says so in a
// warning with table and wide alone, -o json keeping the answer's
// warning; du and find --group-by, refused the read, say so with no step
// to recover.
func TestMultiNameLimit(t *testing.T) {
	// level is indented as -o json prints an answer.
	const level = `{
  "items": [
    {
      "display_name": "h",
      "kind": "directory",
      "subtree": null
    }
  ],
  "next_cursor": null,
  "total": 1,
  "listing": {
    "source": "inventory",
    "coverage": "full",
    "observed_at": "2026-11-27T17:17:00Z"
  },
  "warnings": [
    {
      "code": "multi_name_limit",
      "count": 1
    }
  ]
}`
	const source = "Inventory as of 2026-11-27 17:17 UTC · @AGE@\n"
	const warning = "warning: Folder totals are missing because this read reached its limit on files with several names.\n"
	refused := refusal(http.StatusConflict, "INVENTORY_NOT_USABLE", `{"reason":"multi_name_limit","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","inventory_id":"inv_dc4rmfvopm3t1ph1jjvg"}`)
	readRefused := map[string][]standInAnswer{
		"GET /api/v1/storage/work":                          {ok(standInStorage)},
		"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/usage": {refused},
		"POST /api/v1/paths/query":                          {refused},
	}
	const notRead = "error: the listing is readable, but this read reached its limit on files with several names\n"

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		want   commandRun
	}{
		{"ls", workRoutes(level), []string{"ls", "work:"}, commandRun{
			stdout: source + "NAME  KIND       FILES  ON DISK  MODIFIED  REGISTERED\nh     directory      —        —  —         \n",
			stderr: warning,
		}},
		{"ls wide", workRoutes(level), []string{"ls", "work:", "-o", "wide"}, commandRun{
			stdout: source + "NAME  KIND       FILES  ON DISK  MODIFIED  REGISTERED  SIZE  ISSUE\nh     directory      —        —  —                        —  —\n",
			stderr: warning,
		}},
		{"ls tsv", workRoutes(level), []string{"ls", "work:", "-o", "tsv"}, commandRun{
			stdout: "display_name\tkind\tfile_count\tsize_bytes\tlast_modified_at\tregistered_at\tallocated_bytes\tissue\tpath\tunsized_files\tunmeasured_entries\n" +
				"h\tdirectory\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\t\\N\n",
		}},
		{"ls json", workRoutes(level), []string{"ls", "work:", "-o", "json"}, commandRun{stdout: level + "\n"}},
		{"du", readRefused, []string{"du", "work:"}, commandRun{stderr: notRead, exit: 1}},
		{"find --group-by", readRefused, []string{"find", "work:", "--group-by", "owner"}, commandRun{stderr: notRead, exit: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := serveRoutes(t, tc.routes)
			got := runAgainst(t, server, tc.args...)
			got.check(t, commandRun{stdout: withInventoryAge(tc.want.stdout, got.stdout), stderr: tc.want.stderr, exit: tc.want.exit})
		})
	}
}

// TestLsFolderMarkers prints a folder marker, a key ending in "/" of 0
// bytes, as kind marker in table and wide and as the answer has it in
// TSV, and says how many folder markers listed here FILES counts: that
// one, and the one an object_and_prefix holds at its own key. An object
// of bytes whose key ends in "/" and an empty object of another name are
// none. A key prefix that holds only the object at its own key says so.
func TestLsFolderMarkers(t *testing.T) {
	const bucketID = "bk_d6jc2u0fctc5g3p2m7hg"
	object := func(path, kind string, size int64, subtree string) string {
		return `{"path": "` + path + `", "display_name": "` + strings.TrimPrefix(path, "runs/") + `", "raw_key": null, "kind": "` + kind +
			`", "entry": {"size_bytes": ` + strconv.FormatInt(size, 10) + `, "allocated_bytes": null, "last_modified_at": null}, "subtree": ` + subtree +
			`, "issue": null, "raw_link_target": null, "registration": null}`
	}
	page := func(items ...string) standInAnswer {
		return ok(`{"items": [` + strings.Join(items, ", ") + `], "next_cursor": null, "total": ` + strconv.Itoa(len(items)) +
			`, "listing": {"source": "inventory", "coverage": "full", "observed_at": "2026-11-27T17:17:00.000000000Z", "inventory_id": "` + standInInventoryID + `"}, "warnings": []}`)
	}
	subtree := `{"file_count": 3, "size_bytes": 10, "allocated_bytes": null, "unsized_files": 0, "unmeasured_entries": 0, "last_modified_at": null}`
	listed := page(
		object("runs/_SUCCESS", "object", 0, "null"),
		object("runs/_temporary/", "object", 0, "null"),
		object("runs/big/", "object", 5, "null"),
		object("runs/done/", "object_and_prefix", 0, subtree),
	)
	serve := func(entries standInAnswer) *httptest.Server {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":                  {ok(folderNoteBucket("example-archive", false, true))},
			"GET /api/v1/storage/" + bucketID + "/entries": {entries},
			"POST /api/v1/paths/query":                     {ok(noPaths)},
		})
		return server
	}

	table := runAgainst(t, serve(listed), "ls", "archive:runs/", "--fields", "display_name,kind,file_count")
	want := "NAME         KIND               FILES\n" +
		"_SUCCESS     object                 1\n" +
		"_temporary/  marker                 1\n" +
		"big/         object                 1\n" +
		"done/        object_and_prefix      3\n"
	if _, rows, _ := strings.Cut(table.stdout, "\n"); table.exit != 0 || rows != want || table.stderr != "note: 2 folder markers listed here are counted in FILES\n" {
		t.Errorf("table: exit %d, stdout %q, stderr %q; want rows %q and the note", table.exit, table.stdout, table.stderr, want)
	}

	tsv := runAgainst(t, serve(listed), "ls", "archive:runs/", "--fields", "display_name,kind", "-o", "tsv")
	if tsv.exit != 0 || !strings.Contains(tsv.stdout, "_temporary/\tobject\n") || tsv.stderr != "" {
		t.Errorf("tsv: exit %d, stdout %q, stderr %q; want the kind object and no note", tsv.exit, tsv.stdout, tsv.stderr)
	}

	alone := runAgainst(t, serve(page()), "ls", "archive:runs/_temporary/")
	if alone.exit != 0 || alone.stderr != "note: archive:runs/_temporary/ is an object with no key under it\n  to see it in its folder: varve ls archive:runs/\n" {
		t.Errorf("marker alone: exit %d, stdout %q, stderr %q", alone.exit, alone.stdout, alone.stderr)
	}
}

// TestLsSortReadLimit checks ls --sort of a level too large to sort
// (SORT_READ_LIMIT): an error that gives the limit and what it limits, by
// the refusal's reason or else by the limit it gives, or by none, and
// nothing on standard output. The steps list the level by name, and for
// a level of too many files offer du's folders in the order asked, where
// du has it and answers, or the count that lets du answer; a level not
// registered is sized by a count, or else by registering it, as a count
// of a truncated inventory registers no folder; du of a level counted
// whole lists no folder, so it is not offered. A target that begins with
// a dash is printed as typed, after "--".
func TestLsSortReadLimit(t *testing.T) {
	const entriesRoute = "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries"
	const usageRoute = "GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage"
	sortRefusal := func(details string) standInAnswer {
		return refusal(http.StatusUnprocessableEntity, "SORT_READ_LIMIT", details)
	}
	tooManyFiles := sortRefusal(`{"field": "sort", "limit_files": 100000000, "reason": "files"}`)
	usageRefusal := func(reason string) standInAnswer {
		return refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"path": "lake/", "reason": "`+reason+`", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)
	}
	// lake answers getStorage for archive and the listing of its level with
	// entries, and getUsage, when given, with usage.
	lake := func(entries standInAnswer, usage ...standInAnswer) map[string][]standInAnswer {
		routes := map[string][]standInAnswer{
			"GET /api/v1/storage/archive": {ok(standInArchive)},
			entriesRoute:                  {entries},
		}
		if len(usage) > 0 {
			routes[usageRoute] = usage
		}
		return routes
	}
	// counting is lake whose usage is refused for reason, by a server
	// that can count the level.
	counting := func(reason string) map[string][]standInAnswer {
		routes := lake(tooManyFiles, usageRefusal(reason))
		routes["GET /api/v1/record"] = []standInAnswer{ok(`{"server": {"read_only": false, "features": []}}`)}
		return routes
	}
	const tooManyToSum = "error: archive:lake/ holds more than 100,000,000 files, too many to sum its entries for a sort\n"
	const byName = "  to list it by name: varve ls archive:lake/\n"
	const analyze = "  to store its totals: varve inventory analyze archive\n"
	limited := lake(sortRefusal(`{"field": "sort", "limit_files": 1000000}`))

	for _, tc := range []struct {
		name   string
		routes map[string][]standInAnswer
		args   []string
		stderr string
	}{
		{"du has the folders", lake(tooManyFiles, ok(`{"path": "lake/", "children": []}`)), []string{"ls", "archive:lake/", "--sort", "files"},
			tooManyToSum + byName + "  to see its folders in that order: varve du --sort files archive:lake/\n"},
		{"du has no such order", lake(tooManyFiles, ok(`{"path": "lake/", "children": []}`)), []string{"ls", "archive:lake/", "--sort", "modified"},
			tooManyToSum + byName},
		{"not analyzed", counting("not_analyzed"), []string{"ls", "archive:lake/", "--sort", "size"},
			tooManyToSum + byName + analyze},
		{"not registered", counting("not_registered"), []string{"ls", "archive:lake/", "--sort", "size"},
			tooManyToSum + byName + analyze + "  if it still has none: varve register archive:lake/\n"},
		{"counted whole", lake(tooManyFiles, ok(`{"path": "lake/", "totals_only": true, "children": []}`)), []string{"ls", "archive:lake/", "--sort", "size"},
			tooManyToSum + byName},
		{"too many entries", lake(sortRefusal(`{"field": "sort", "limit_entries": 1000000, "reason": "entries"}`)), []string{"ls", "archive:lake/", "--sort", "size"},
			"error: archive:lake/ has more than 1,000,000 entries, too many to sort by anything but name\n" + byName},
		{"files without a reason", limited, []string{"ls", "archive:lake/", "--sort", "size"},
			"error: archive:lake/ holds more than 1,000,000 files, too many to sort by anything but name\n" + byName},
		{"entries without a reason", lake(sortRefusal(`{"field": "sort", "limit_entries": 40000}`)), []string{"ls", "archive:lake/", "--sort", "size"},
			"error: archive:lake/ has more than 40,000 entries, too many to sort by anything but name\n" + byName},
		{"no limit", lake(sortRefusal(`{"field": "sort"}`)), []string{"ls", "archive:lake/", "--sort", "size"},
			"error: archive:lake/ is too large to sort by anything but name\n" + byName},
		{"a target that looks like a flag", limited, []string{"ls", "--sort", "size", "--", "-lake/"},
			"error: -lake/ holds more than 1,000,000 files, too many to sort by anything but name\n  to list it by name: varve ls -- -lake/\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			working, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("VARVE_PATH_MAP", filepath.Join(working, "-lake")+"=archive:lake/")

			server, _ := serveRoutes(t, tc.routes)
			runAgainst(t, server, tc.args...).check(t, commandRun{stderr: tc.stderr, exit: 1})
		})
	}
}

// TestLsNotSizedNote prints the page's not_summed warning as a note with
// the du of the first prefix not summed, in table and wide alone.
func TestLsNotSizedNote(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	const answer = `{"items":[` +
		`{"path":"lake/a/","display_name":"a/","kind":"prefix","subtree":{"file_count":1,"size_bytes":5,"allocated_bytes":null,"unsized_files":0,"unmeasured_entries":0,"last_modified_at":null}},` +
		`{"path":"lake/big/","display_name":"big/","kind":"prefix","subtree":null},` +
		`{"path":"lake/huge/","display_name":"huge/","kind":"prefix","subtree":null}],` +
		`"next_cursor":null,"total":3,"listing":{"source":"inventory","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","coverage":"full","observed_at":"2026-11-27T17:17:00Z"},"warnings":[{"code":"not_summed","count":2}]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {ok(answer)},
		"POST /api/v1/paths/query":                            {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	const note = "note: 2 key prefixes here are not summed: too large to sum for a listing\n  to sum one: varve du archive:lake/big/\n"
	for _, format := range []string{"table", "wide", "json", "tsv"} {
		t.Run(format, func(t *testing.T) {
			run := runAgainst(t, server, "ls", "archive:lake/", "-o", format)
			if run.exit != 0 || strings.Contains(run.stderr, note) != (format == "table" || format == "wide") || strings.Contains(run.stderr, "not_summed") {
				t.Fatalf("exit %d, stderr %q, stdout %q", run.exit, run.stderr, run.stdout)
			}
		})
	}
}

// TestLsTypedURIWithACredential checks that ls of a URI with a credential
// names no Bucket and is refused as displayWord prints it: nothing in text
// or JSON echoes the secret.
func TestLsTypedURIWithACredential(t *testing.T) {
	const typed = "s3://user:DEMO_TOKEN@fixture-bucket/key"
	server, _ := serveRoutes(t, lsRedactRoutes(nil, []standInAnswer{ok(noPaths)}))

	runAgainst(t, server, "ls", typed).check(t, commandRun{
		stderr: "error: s3://[redacted]@fixture-bucket/key names no Bucket of this record\n",
		exit:   1,
	})
	asJSON := runAgainst(t, server, "ls", typed, "-o", "json")
	const want = `{"error": {"code": "STORAGE_NOT_FOUND", "message": "s3://[redacted]@fixture-bucket/key names no Bucket of this record", "details": {"storage": "s3://[redacted]@fixture-bucket/key"}, "request_id": null}}`
	if asJSON.exit != 1 || asJSON.stdout != "" || !sameJSON(t, asJSON.stderr, want) {
		t.Errorf("-o json: %+v, want exit 1 and %s", asJSON, want)
	}
}

func TestLsChildPathOutputs(t *testing.T) {
	const (
		id     = "bk_d6jc2u0fctc5g3p2m7hg"
		parent = "s3://fixture-bucket/key/"
		child  = `"key/why?\tnot"`
	)
	paths := `{"items": [{"storage_id": "` + id + `", "path": ` + child + `, "registered_at": "2026-11-24T03:10:00Z"}], "next_cursor": null, "total": 1}`
	entries := `{"items": [{"display_name": "why?\tnot", "path": ` + child + `, "kind": "object"}], "next_cursor": null, "total": 1, "listing": {"source": "inventory", "coverage": "full", "observed_at": "2026-11-24T03:10:00Z"}}`
	server, _ := serveRoutes(t, lsRedactRoutes([]standInAnswer{ok(entries)}, []standInAnswer{ok(paths)}))

	for _, args := range [][]string{{"paths", "--nearest", parent}, {"ls", parent}} {
		wide := runAgainst(t, server, append(args, "-o", "wide")...)
		const typeAs = `$'sample:key/why?\tnot'`
		if wide.exit != 0 || (thisHost().formsToType() && (!strings.Contains(wide.stdout, "TYPE AS") || !strings.Contains(wide.stdout, typeAs))) {
			t.Errorf("%q wide: exit %d, stdout %q, want TYPE AS %q", args, wide.exit, wide.stdout, typeAs)
		}

		asJSON := runAgainst(t, server, append(args, "-o", "json")...)
		if asJSON.exit != 0 || !strings.Contains(asJSON.stdout, `"path": `+child) {
			t.Errorf("%q JSON: exit %d, stdout %q, want path %s", args, asJSON.exit, asJSON.stdout, child)
		}
	}
}
