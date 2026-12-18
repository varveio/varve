// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/testtemp"
)

// listingServer answers getStorage for work, and listPaths, listEntries
// and queryPaths with answer, keeping the query or body each was sent.
func listingServer(t *testing.T, answer string, sent *[]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asPathsQuery(t, r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/storage/work":
			_, _ = io.WriteString(w, standInStorage)
		case r.URL.Path == "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/paths", r.URL.Path == "/api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/entries":
			*sent = append(*sent, r.URL.RawQuery)
			_, _ = io.WriteString(w, answer)
		case r.URL.Path == "/api/v1/paths/query":
			body, _ := io.ReadAll(r.Body)
			*sent = append(*sent, string(body))
			_, _ = io.WriteString(w, answer)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error": {"code": "NOT_FOUND", "message": "no route", "details": {}, "request_id": null}}`)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

const (
	noPaths   = `{"items": [], "next_cursor": null, "total": 0}`
	noEntries = `{"items": [], "next_cursor": null, "total": 0, "listing": {"source": "live", "coverage": "full"}, "warnings": []}`
)

func TestLsLiveDeadlineTSV(t *testing.T) {
	var sent []string
	server := listingServer(t, strings.Replace(noEntries, "full", "truncated", 1), &sent)
	stdout, stderr, exit := runCommand(t, []string{"ls", "work:", "--live", "--max-duration", "1s", "-o", "tsv", "--endpoint", server.URL})
	const want = "display_name\tkind\tfile_count\tsize_bytes\tlast_modified_at\tregistered_at\tallocated_bytes\tissue\tpath\tunsized_files\tunmeasured_entries\n"
	if exit != 0 || stderr != "" || stdout != want {
		t.Fatalf("exit %d, stderr %q, stdout %q, want header %q", exit, stderr, stdout, want)
	}
}

func TestLsFirstColumnHeading(t *testing.T) {
	registered := `{"items": [{"storage_id": "fs_d6jc2s8fctc5g3p2m7g0", "path": "atlas"}], "next_cursor": null, "total": 1}`
	contents := `{"items": [{"display_name": "atlas", "kind": "directory"}], "next_cursor": null, "total": 1, "listing": {"source": "live", "coverage": "full"}, "warnings": []}`

	for _, tc := range []struct {
		name   string
		args   []string
		answer string
		prefix string
	}{
		{"table", []string{"paths", "--nearest"}, registered, "PATH        KIND"},
		{"wide", []string{"paths", "--nearest", "-o", "wide"}, registered, "PATH        KIND"},
		{"tsv", []string{"paths", "--nearest", "-o", "tsv"}, registered, "storage_id\tpath\tkind\t"},
		{"contents", []string{"ls", "--live"}, contents, "Listed live at 00:00 UTC · one level\nFor folder totals: varve du work:\nNAME   KIND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []string
			server := listingServer(t, tc.answer, &sent)
			args := append(tc.args, "--endpoint", server.URL, "work:")
			stdout, stderr, exit := runCommand(t, args)
			if exit != 0 {
				t.Fatalf("exit %d, stderr %q", exit, stderr)
			}

			if !strings.HasPrefix(stdout, tc.prefix) {
				t.Errorf("stdout = %q, want prefix %q", stdout, tc.prefix)
			}
		})
	}
}

// A one-level Bucket listing can succeed where plain du would choose
// another source, send different credentials, or refuse the prefix walk.
func TestLsBucketFolderTotalsHint(t *testing.T) {
	const gcs = `"protocol":"gcs","settings":{"bucket":"lab"}`
	const s3 = `"protocol":"s3","settings":{"bucket":"lab","region":"eu-west-1"}`
	const r2 = `"protocol":"s3","settings":{"bucket":"lab","endpoint_url":"https://example.r2.cloudflarestorage.com"}`
	const azure = `"protocol":"azure_blob","settings":{"container":"lab"}`
	const du = "For folder totals: varve du lab:runs/"
	const saved = "Folder totals in ls come from a saved listing."

	for _, tc := range []struct {
		name, fields, hint string
		anonymous          bool
	}{
		{"s3", s3, du, false},
		{"gcs", gcs, du, false},
		{"r2", r2, du, false},
		{"azure namespace unknown", azure, saved, false},
		{"inventory in use", s3 + `,"inventory_id":"` + standInInventoryID + `"`, saved, false},
		{"anonymous override", s3, saved, true},
		{"anonymous bucket", s3 + `,"anonymous":true`, du, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var st apiv1.Storage
			if err := json.Unmarshal([]byte(`{"kind":"bucket",`+tc.fields+`}`), &st); err != nil {
				t.Fatal(err)
			}
			listing := apiv1.EntryListing{Source: apiv1.SourceLive}
			rows := []apiv1.Entry{{Kind: apiv1.EntryKindObjectAndPrefix}}
			got := entrySourceText(time.Time{}, listing, rows, st, "lab:runs/", tc.anonymous)
			if _, hint, _ := strings.Cut(got, "\n"); hint != tc.hint {
				t.Errorf("source lines = %q, want hint %q", got, tc.hint)
			}
		})
	}
}

func TestLsPublicAzurePrefixHint(t *testing.T) {
	const uri = "az://acct/cont/runs/"
	st := apiv1.Storage{Kind: apiv1.StorageKindBucket, URI: "az://acct/cont"}
	got := entrySourceText(time.Time{}, apiv1.EntryListing{Source: apiv1.SourceLive},
		[]apiv1.Entry{{Kind: apiv1.EntryKindPrefix}}, st, uri, true)
	if !strings.HasSuffix(got, "\nFor prefix totals in a flat namespace: varve du --anonymous "+uri) {
		t.Fatalf("source lines = %q", got)
	}
}

// TestRootIsSentAsItsPath checks that a storage's root is sent as the path
// "", in under_path of listPaths and in the filter of queryPaths, as
// any other path is.
func TestRootIsSentAsItsPath(t *testing.T) {
	var sent []string
	server := listingServer(t, noPaths, &sent)
	if _, stderr, exit := runCommand(t, []string{"paths", "--nearest", "--endpoint", server.URL, "work:"}); exit != 0 {
		t.Fatalf("paths --nearest work: exit %d, %s", exit, stderr)
	}
	if len(sent) != 1 || !strings.Contains(sent[0], "under_path=&") && !strings.HasSuffix(sent[0], "under_path=") || !strings.Contains(sent[0], "nearest_descendants=true") {
		t.Errorf("paths --nearest work: sent %q, want under_path= and nearest_descendants=true", sent)
	}

	for _, args := range [][]string{{"find", "work:"}, {"paths", "work:"}, {"search", "atlas", "--in", "work:"}} {
		sent = nil
		if _, stderr, exit := runCommand(t, append(args, "--endpoint", server.URL)); exit != 0 {
			t.Fatalf("%s: exit %d, %s", args, exit, stderr)
		}
		if len(sent) != 1 || !strings.Contains(sent[0], `"under_path":""`) {
			t.Errorf("%s: sent %q, want filter.under_path \"\"", args, sent)
		}
	}
}

// TestLsLimit checks, through the command, that ls puts no time limit of
// its own on what reads storage or walks every page: a live listing is
// bounded by the operation, and --all by the interrupt; paths --nearest,
// which reads the record, has one. The read connector
// is given the context every call of the command is made under.
func TestLsLimit(t *testing.T) {
	for _, c := range []struct {
		args     []string
		deadline bool
	}{
		{[]string{"paths", "--nearest", "work:"}, true},
		{[]string{"ls", "work:"}, false},
		{[]string{"ls", "work:", "--live", "--max-duration", "60s"}, false},
		{[]string{"paths", "--nearest", "--all", "work:"}, false},
	} {
		connected, deadline := false, false
		read := func(ctx context.Context, _ func(string)) (*apiv1.ClientWithResponses, func() error, error) {
			connected = true
			_, deadline = ctx.Deadline()
			return nil, nil, errors.New("no record in this test")
		}

		var stdout, stderr bytes.Buffer
		Run(context.Background(), New(read, nil, &stdout, &stderr, BuildInfo{}, Runners{}), c.args)
		if !connected || deadline != c.deadline {
			t.Errorf("%s: connected %v with a deadline %v, want a deadline %v; stderr %s", c.args, connected, deadline, c.deadline, stderr.String())
		}
	}
}

// TestEntrySizesFollowTheKind checks that the size columns of ls take
// the entry's own facts for a file or object alone, and the subtree's for
// every other kind, unknown when it has none.
func TestEntrySizesFollowTheKind(t *testing.T) {
	entry := &apiv1.EntryFacts{SizeBytes: new(int64(512))}
	columns := (&session{app: &app{now: time.Now}}).entryColumns(listFigures{}, false)
	size := columns[3]
	if size.header != "SIZE" {
		t.Fatalf("column 3 is %s", size.header)
	}

	for _, c := range []struct {
		entry apiv1.Entry
		want  string
	}{
		{apiv1.Entry{Kind: apiv1.EntryKindObject, Entry: entry}, "512 B"},
		{apiv1.Entry{Kind: apiv1.EntryKindObjectAndPrefix, Entry: entry}, "—"},
		{apiv1.Entry{Kind: apiv1.EntryKindObjectAndPrefix, Entry: entry, Subtree: &apiv1.SubtreeFacts{SizeBytes: new(int64(2048))}}, "2.0 KiB"},
	} {
		if got := size.text(c.entry); got != c.want {
			t.Errorf("SIZE of %s = %q, want %q", c.entry.Kind, got, c.want)
		}
	}
}

// TestJoinedEntriesKeepTheWire checks that ls --all -o json prints the
// last page's listing as it was answered, with only its coverage made
// truncated because an earlier page's was, and the warnings summed.
func TestJoinedEntriesKeepTheWire(t *testing.T) {
	first := `{"items": [{"name": "a"}], "next_cursor": "c2", "total": 2, "listing": {"source": "live", "coverage": "truncated", "observed_at": "2026-11-20T10:00:00.000000000Z", "inventory_id": null}, "warnings": [{"code": "unreadable", "count": 2}]}`
	last := `{"items": [{"name": "b"}], "next_cursor": null, "total": 2, "listing": {"source": "live", "coverage": "full", "observed_at": "2026-11-20T10:00:01.123456789Z", "inventory_id": null, "future": true}, "warnings": [{"code": "unreadable", "count": 3}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/storage/work":
			_, _ = io.WriteString(w, standInStorage)
		case r.URL.Query().Get("cursor") == "c2":
			_, _ = io.WriteString(w, last)
		default:
			_, _ = io.WriteString(w, first)
		}
	}))
	t.Cleanup(server.Close)

	stdout, stderr, exit := runCommand(t, []string{"ls", "--all", "--endpoint", server.URL, "work:", "-o", "json"})
	want := `{"items": [{"name": "a"}, {"name": "b"}], "next_cursor": null, "total": 2, "listing": {"source": "live", "coverage": "truncated", "observed_at": "2026-11-20T10:00:01.123456789Z", "inventory_id": null, "future": true}, "warnings": [{"code": "unreadable", "count": 5}]}`
	if exit != 0 || !sameJSON(t, stdout, want) {
		t.Errorf("exit %d, stderr %q, stdout %s; want %s", exit, stderr, stdout, want)
	}
}

func TestLsAllUnreadEntriesOnly(t *testing.T) {
	const last = `{"items":[{"display_name":"dir","kind":"directory","subtree":{"file_count":2}}],"next_cursor":null,"total":2,
		"listing":{"source":"inventory","observed_at":"2026-11-20T10:00:00Z","coverage":"truncated","unread_entries_only":3},"warnings":[{"code":"unread_entries","count":3}]}`
	for _, tc := range []struct {
		name         string
		firstListing string
		wantUnread   bool
	}{
		{"unexplained truncation", `"coverage":"truncated"`, false},
		{"only unread entries", `"coverage":"truncated","unread_entries_only":3`, true},
		{"full first page", `"coverage":"full"`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := `{"items":[{"display_name":"a","kind":"file"}],"next_cursor":"c2","total":2,
				"listing":{"source":"inventory","observed_at":"2026-11-20T10:00:00Z",` + tc.firstListing + `},"warnings":[]}`
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work":                            {ok(standInStorage)},
				"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/entries": {ok(first), ok(last), ok(first), ok(last)},
				"POST /api/v1/paths/query":                            {ok(`{"items":[],"total":0,"next_cursor":null}`)},
			})

			got := runAgainst(t, server, "ls", "work:", "--all", "-o", "json")
			var page struct {
				Listing map[string]json.RawMessage `json:"listing"`
			}
			if err := json.Unmarshal([]byte(got.stdout), &page); err != nil || got.exit != 0 {
				t.Fatalf("JSON: %v, exit %d, stderr %q", err, got.exit, got.stderr)
			}
			wantCount := ""
			wantFiles := "≥2"
			wantMessage := "warning: unread_entries: 3\nwarning: the listing is not complete\n"
			if tc.wantUnread {
				wantCount = "3"
				wantFiles = "2"
				wantMessage = "note: 3 entries could not be read\n"
			}
			if count := string(page.Listing["unread_entries_only"]); count != wantCount {
				t.Errorf("joined unread_entries_only = %q, want %q", count, wantCount)
			}

			got = runAgainst(t, server, "ls", "work:", "--all", "-o", "table")
			if got.exit != 0 || !slices.Contains(strings.Fields(got.stdout), wantFiles) || got.stderr != wantMessage {
				t.Errorf("table: exit %d, stdout %q, stderr %q", got.exit, got.stdout, got.stderr)
			}
		})
	}
}

// TestJoinedUnreadEntriesCountTheStorageOnce checks that ls --all keeps
// the last page's unread_entries count, the whole storage's on every page,
// and sums every other code.
func TestJoinedUnreadEntriesCountTheStorageOnce(t *testing.T) {
	page := func(lengths int64) apiv1.EntryPage {
		return apiv1.EntryPage{Warnings: []apiv1.EntryWarning{
			{Code: apiv1.EntryWarningCodeUnreadEntries, Count: 5},
			{Code: apiv1.EntryWarningCodeUnknownLengths, Count: lengths},
		}}
	}

	_, warnings := joinEntryPages([]apiv1.EntryPage{page(1), page(2), page(4)})
	want := []apiv1.EntryWarning{
		{Code: apiv1.EntryWarningCodeUnreadEntries, Count: 5},
		{Code: apiv1.EntryWarningCodeUnknownLengths, Count: 7},
	}
	if !slices.Equal(warnings, want) {
		t.Errorf("warnings %v; want %v", warnings, want)
	}
}

func TestLsContentsFitsNameInTerminalCells(t *testing.T) {
	entries := []apiv1.Entry{
		{DisplayName: "報告報告報告報告報告", Kind: apiv1.EntryKindFile},
		{DisplayName: "ascii", Kind: apiv1.EntryKindFile},
	}
	s := &session{app: &app{now: time.Now}}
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
	}{
		{"truncated", "Inventory as of 2026-11-27 17:17 UTC · @AGE@\n" +
			"NAME      KIND       FILES   ON DISK  MODIFIED  REGISTERED    SIZE  ISSUE\n" +
			"dir       directory     ≥2  ≥8.0 KiB  —                     ≥110 B  —\n" +
			"nolength  directory     ≥3         —  —                          —  —\n" +
			"note      file           1   4.0 KiB  —                      512 B  —\n"},
		{"full", "Inventory as of 2026-11-27 17:17 UTC · @AGE@\n" +
			"NAME      KIND       FILES  ON DISK  MODIFIED  REGISTERED   SIZE  ISSUE\n" +
			"dir       directory      2  8.0 KiB  —                     110 B  —\n" +
			"nolength  directory      3        —  —                         —  —\n" +
			"note      file           1  4.0 KiB  —                     512 B  —\n"},
	} {
		var sent []string
		server := listingServer(t, strings.Replace(answer, "COVERAGE", c.coverage, 1), &sent)
		stdout, stderr, exit := runCommand(t, []string{"ls", "work:", "-o", "wide", "--endpoint", server.URL})
		if exit != 0 || stdout != withInventoryAge(c.want, stdout) {
			t.Errorf("%s: exit %d, stderr %q, stdout\n%s\nwant\n%s", c.coverage, exit, stderr, stdout, c.want)
		}
	}
}

// TestPathsNoRegisteredPath checks paths, in both forms, on a folder with
// no registered path: -o tsv prints the header row --all prints and no
// row, and table prints nothing on standard output and the note on
// standard error.
func TestPathsNoRegisteredPath(t *testing.T) {
	for form, lead := range map[string]string{"paths --nearest": "under", "paths": "at or under"} {
		var sent []string
		server := listingServer(t, noPaths, &sent)
		run := func(args ...string) (string, string, int) {
			return runCommand(t, append(append(strings.Fields(form), "--endpoint", server.URL, "work:"), args...))
		}
		header, _, exit := run("--all", "-o", "tsv")
		if exit != 0 || !strings.HasPrefix(header, "storage_id\tpath\tkind\t") || strings.Count(header, "\n") != 1 {
			t.Fatalf("%s --all -o tsv: exit %d, stdout %q, want one header row", form, exit, header)
		}

		for _, tc := range []struct {
			args   []string
			stdout string
			stderr string
		}{
			{[]string{"-o", "tsv"}, header, ""},
			{[]string{"-o", "tsv", "--no-header"}, "", ""},
			{nil, "", "note: no registered paths " + lead + " work:\n  to take an inventory: varve --endpoint " + server.URL + " inventory create work\n  to register it: varve --endpoint " + server.URL + " register work:\n"},
		} {
			stdout, stderr, exit := run(tc.args...)
			if exit != 0 || stdout != tc.stdout || stderr != tc.stderr {
				t.Errorf("%s %s: exit %d, stdout %q, stderr %q, want stdout %q, stderr %q", form, tc.args, exit, stdout, stderr, tc.stdout, tc.stderr)
			}
		}
	}
}

func TestLsEmptyFolderStep(t *testing.T) {
	const bucketID = "bk_d6jc2u0fctc5g3p2m7hg"
	const fsID = "fs_d6jc2s8fctc5g3p2m7g0"
	const fs = `{"id":"` + fsID + `","slug":"archive","kind":"filesystem","live_listing":true,"settings":{"machine_id":"mch_d6jc2rofctc5g3p2m7f0","path":"/mnt/work"}}`
	for _, tc := range []struct {
		name, id, storage, record, firstStep string
	}{
		{"inventory", bucketID, folderNoteBucket("example-archive", true, true), "", "  to see what is in it: varve ls archive:reports\n"},
		{"live", fsID, fs, `{"own_machine":` + standInMachine + `}`, "  to list this folder live: varve ls archive:reports --live\n"},
		{"take inventory", bucketID, folderNoteBucket("example-archive", false, false), "", "  to take an inventory: varve inventory create archive\n"},
		{"directory bucket", bucketID, folderNoteBucket("example-archive--zone--x-s3", true, false), "", ""},
		{"other machine", fsID, fs, `{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := map[string][]standInAnswer{
				"GET /api/v1/storage/archive":             {ok(tc.storage)},
				"GET /api/v1/storage/" + tc.id + "/paths": {ok(noPaths)},
			}
			if tc.record != "" {
				routes["GET /api/v1/record"] = []standInAnswer{ok(tc.record)}
			}
			server, _ := serveRoutes(t, routes)

			runAgainst(t, server, "paths", "--nearest", "archive:reports").check(t, commandRun{
				stderr: "note: no registered paths under archive:reports\n" +
					tc.firstStep + "  to register it: varve register archive:reports\n",
			})
		})
	}
}

// TestLsContentsNotInInventory: ls without --live on a path that the
// listing's refusal says the inventory in use does not have says so, with
// the target as typed. A path refused for another reason keeps its own
// words although a usage report read after it, of an inventory put in use
// since, has nothing at the path; so does JSON. A storage resolved before
// its first inventory was put in use, whose listing then read that
// inventory, gets the inventory's diagnosis too.
func TestLsContentsNotInInventory(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	withInventory := strings.TrimSuffix(standInWork, "}") + `, "inventory_id": "` + standInInventoryID + `"}`
	refused := func(message, details string) standInAnswer {
		return standInAnswer{http.StatusBadRequest, `{"error": {"code": "INVALID_PATH", "message": "` + message + `", "details": ` + details + `, "request_id": null}}`}
	}
	serve := func(storage string, entries standInAnswer) *httptest.Server {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work":               {ok(storage)},
			"GET /api/v1/storage/" + id + "/entries": {entries},
			"GET /api/v1/storage/" + id + "/usage":   {ok(`{"kind": null, "coverage": "full"}`)},
		})
		return server
	}
	absent := refused("the inventory lacks this path", `{"path": "disk/delta", "reason": "not_in_inventory"}`)
	liveAbsent := refused("selected path does not exist", `{"path": "disk/delta"}`)
	notAContainer := refused("selected path is not a container", `{"path": "disk/delta", "reason": "not_a_folder"}`)

	runAgainst(t, serve(withInventory, absent), "ls", "work:disk/delta").check(t, commandRun{
		stderr: "error: no such path in the inventory in use: work:disk/delta\n",
		exit:   1,
	})
	runAgainst(t, serve(withInventory, notAContainer), "ls", "work:disk/delta").check(t, commandRun{
		stderr: "error: selected path is not a container\n",
		exit:   1,
	})
	runAgainst(t, serve(withInventory, liveAbsent), "ls", "work:disk/delta").check(t, commandRun{
		stderr: "error: selected path does not exist\n",
		exit:   1,
	})
	runAgainst(t, serve(standInWork, absent), "ls", "work:disk/delta").check(t, commandRun{
		stderr: "error: no such path in the inventory in use: work:disk/delta\n",
		exit:   1,
	})

	got := runAgainst(t, serve(withInventory, absent), "ls", "work:disk/delta", "-o", "json")
	if got.exit != 1 || !strings.Contains(got.stderr, `"code": "INVALID_PATH"`) || !strings.Contains(got.stderr, "the inventory lacks this path") ||
		!strings.Contains(got.stderr, `"reason": "not_in_inventory"`) || !strings.Contains(got.stderr, `"path": "disk/delta"`) {
		t.Errorf("JSON: exit %d, stderr %q; want 1 and the operation's error, whole", got.exit, got.stderr)
	}
}

func TestLsContentsAbsentLiveStep(t *testing.T) {
	const bucketID = "bk_d6jc2u0fctc5g3p2m7hg"
	const fsID = "fs_d6jc2s8fctc5g3p2m7g0"
	const record = `{"own_machine":` + standInMachine + `}`
	const otherMachine = `{"own_machine":{"id":"mch_d6jc2rofctc5g3p2m7hg"}}`
	fs := strings.Replace(standInWork, `"settings": {`, `"settings": {"machine_id":"mch_d6jc2rofctc5g3p2m7f0",`, 1)
	fs = strings.TrimSuffix(fs, "}") + `,"inventory_id":"` + standInInventoryID + `","live_listing":true}`
	absent := standInAnswer{http.StatusBadRequest, `{"error":{"code":"INVALID_PATH","message":"selected path does not exist","details":{"reason":"not_in_inventory","path":"missing"},"request_id":null}}`}

	for _, tc := range []struct {
		name, slug, id, storage, record string
		liveStep                        bool
	}{
		{"bucket live", "archive", bucketID, folderNoteBucket("example-archive", true, true), "", true},
		{"bucket live off", "archive", bucketID, folderNoteBucket("example-archive", false, true), "", false},
		{"directory bucket", "archive", bucketID, folderNoteBucket("example-archive--zone--x-s3", true, true), "", false},
		{"filesystem live off", "work", fsID, strings.Replace(fs, `"live_listing":true`, `"live_listing":false`, 1), record, false},
		{"other machine", "work", fsID, fs, otherMachine, false},
		{"no machine", "work", fsID, fs, `{"own_machine":null}`, false},
		{"record unavailable", "work", fsID, fs, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := map[string][]standInAnswer{
				"GET /api/v1/storage/" + tc.slug:            {ok(tc.storage)},
				"GET /api/v1/storage/" + tc.id + "/entries": {absent},
			}
			if tc.record != "" {
				routes["GET /api/v1/record"] = []standInAnswer{ok(tc.record)}
			}
			server, _ := serveRoutes(t, routes)

			target := tc.slug + ":missing"
			stderr := "error: no such path in the inventory in use: " + target + "\n"
			if tc.liveStep {
				stderr += "  to read it live: varve ls " + target + " --live\n"
			}
			runAgainst(t, server, "ls", target).check(t, commandRun{stderr: stderr, exit: 1})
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
					var sent []string
					server := listingServer(t, form.answer, &sent)
					args := []string{"paths", "work:", "--nearest", "--endpoint", server.URL, "-o", "tsv"}
					query := url.Values{"under_path": {""}, "nearest_descendants": {"true"}}
					if form.name == "contents" {
						args = []string{"ls", "work:", "--endpoint", server.URL, "-o", "tsv"}
						query = url.Values{"path": {""}, "source": {"live"}}
					}
					if field.word != "" {
						args = append(args, "--sort", field.word)
						query.Set("sort", form.sort)
					}
					if direction == "reverse" {
						args = append(args, "--reverse")
						query.Set("direction", "desc")
					}

					stdout, stderr, exit := runCommand(t, args)
					if field.word != "" && form.sort == "" {
						if exit != 2 || stdout != "" || !strings.Contains(stderr, `got "`+field.word+`"`) {
							t.Errorf("unknown sort: exit %d, stdout %q, stderr %q", exit, stdout, stderr)
						}
						if len(sent) != 0 {
							t.Errorf("listing requests = %q, want none", sent)
						}
						return
					}

					if exit != 0 {
						t.Fatalf("exit %d, stderr %q, want success", exit, stderr)
					}
					checkListingQueries(t, sent, query.Encode())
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

// TestLsRegisteredSortAcrossPages checks the CLI order against a real record,
// with the HTTP handler's page size capped at two for the three paths.
func TestLsRegisteredSortAcrossPages(t *testing.T) {
	work := testtemp.ResolvedDir(t)
	t.Cleanup(localfs.UseMountLocator(func(_ context.Context, _ string) (mounts.Location, error) {
		return mounts.Location{Point: work}, nil
	}))

	backend, closeRecord, err := service.OpenBackend(t.Context(), service.Home(t.TempDir()), "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeRecord(); err != nil {
			t.Error(err)
		}
	})

	handler := service.NewAPIHandler(backend)
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/paths") {
			query := r.URL.Query()
			query.Set("limit", "2")
			r.URL.RawQuery = query.Encode()
			pages.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	run := func(args ...string) string {
		t.Helper()
		got := runAgainst(t, server, args...)
		if got.exit != 0 || got.stderr != "" {
			t.Fatalf("%v: exit %d, stderr %q", args, got.exit, got.stderr)
		}
		return got.stdout
	}
	if got := runAgainst(t, server, "storage", "add", work, "--slug", "work", "--no-refresh"); got.exit != 0 {
		t.Fatalf("storage add: exit %d, stderr %q", got.exit, got.stderr)
	}

	for _, path := range []struct {
		name, tag  string
		files, day int
	}{
		{"alpha", "c", 2, 3},
		{"beta", "a", 3, 2},
		{"gamma", "b", 1, 1},
	} {
		dir := filepath.Join(work, path.name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		modified := time.Date(2026, 11, path.day, 0, 0, 0, 0, time.UTC)
		for i := range path.files {
			file := filepath.Join(dir, fmt.Sprint(i))
			if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(file, modified, modified); err != nil {
				t.Fatal(err)
			}
		}
		run("edit", "work:"+path.name, "--tag", "rank="+path.tag)
		run("refresh", "work:"+path.name)
	}

	for _, sort := range []struct {
		word  string
		order []string
	}{
		{"tags", []string{"beta", "gamma", "alpha"}},
		{"modified", []string{"gamma", "beta", "alpha"}},
		{"files", []string{"gamma", "alpha", "beta"}},
	} {
		for _, direction := range []string{"ascending", "reverse"} {
			t.Run(sort.word+"/"+direction, func(t *testing.T) {
				args := []string{"paths", "work:", "--nearest", "--all", "--sort", sort.word, "--fields", "path", "-o", "tsv", "--no-header"}
				want := slices.Clone(sort.order)
				if direction == "reverse" {
					args = append(args, "--reverse")
					slices.Reverse(want)
				}

				pages.Store(0)
				stdout := run(args...)
				var got []string
				for _, path := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
					got = append(got, filepath.Base(path))
				}
				if count := pages.Load(); count != 2 || !slices.Equal(got, want) {
					t.Errorf("paths %q across %d pages, want %q across 2 pages", got, count, want)
				}
			})
		}
	}
}

func TestLsContentsReportsMultiNameLimitOnlyInText(t *testing.T) {
	const answer = `{"items":[{"display_name":"h","kind":"directory","subtree":null}],"next_cursor":null,"total":1,"listing":{"source":"inventory","coverage":"full","observed_at":"2026-11-27T17:17:00Z"},"warnings":[{"code":"multi_name_limit","count":1}]}`
	const sentence = "Folder totals are missing because this read reached its limit on files with several names."
	var sent []string
	server := listingServer(t, answer, &sent)
	for _, format := range []string{"table", "wide", "json", "tsv"} {
		t.Run(format, func(t *testing.T) {
			stdout, stderr, exit := runCommand(t, []string{"ls", "work:", "-o", format, "--endpoint", server.URL})
			want := ""
			if format == "table" || format == "wide" {
				want = "warning: " + sentence + "\n"
			}
			if exit != 0 || stderr != want || strings.Contains(stdout, sentence) {
				t.Fatalf("exit %d, stderr %q, stdout %q, want stderr %q", exit, stderr, stdout, want)
			}
			if format == "json" && !strings.Contains(stdout, "multi_name_limit") {
				t.Fatalf("JSON lost the warning: %s", stdout)
			}
		})
	}
}

func TestDuAndGroupedFindReportMultiNameLimitWithoutRecoverySteps(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asPathsQuery(t, r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/usage"), r.URL.Path == "/api/v1/paths/query":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":{"code":"INVENTORY_NOT_USABLE","message":"limit","details":{"reason":"multi_name_limit","storage_id":"fs_d6jc2s8fctc5g3p2m7g0","inventory_id":"inv_dc4rmfvopm3t1ph1jjvg"},"request_id":null}}`)
		default:
			_, _ = io.WriteString(w, standInStorage)
		}
	}))
	defer server.Close()

	const want = "error: the listing is readable, but this read reached its limit on files with several names\n"
	for _, args := range [][]string{{"du", "work:"}, {"find", "work:", "--group-by", "owner"}} {
		t.Run(args[0], func(t *testing.T) {
			stdout, stderr, exit := runCommand(t, append(args, "--endpoint", server.URL))
			if exit != 1 || stdout != "" || stderr != want {
				t.Fatalf("exit %d, stdout %q, stderr %q, want stderr %q", exit, stdout, stderr, want)
			}
		})
	}
}

// TestLsUnreadableFolderSizes checks both human size columns.
func TestLsUnreadableFolderSizes(t *testing.T) {
	columns := (&session{app: &app{now: time.Now}}).entryColumns(listFigures{disk: true, wide: true}, false)
	for _, issue := range []apiv1.EntryIssue{apiv1.EntryIssuePermissionDenied, apiv1.EntryIssueIoError} {
		folder := apiv1.Entry{
			Kind: apiv1.EntryKindDirectory, Issue: &issue,
			Subtree: &apiv1.SubtreeFacts{SizeBytes: new(int64(0)), AllocatedBytes: new(int64(0))},
		}

		for _, column := range columns {
			switch column.header {
			case "SIZE", "ON DISK":
				if got := column.text(folder); got != "unreadable" {
					t.Errorf("%s %s = %q, want unreadable", issue, column.header, got)
				}
			}
		}
	}
}

// TestLiveLsKeepsTSVRowsWhenLaterPageFails checks the output left for a
// streaming reader when the live listing fails after its first page.
func TestLiveLsKeepsTSVRowsWhenLaterPageFails(t *testing.T) {
	const first = `{"items":[{"path":"a","display_name":"a","kind":"file"}],"next_cursor":"c2","total":2,"listing":{"source":"live","coverage":"full"},"warnings":[]}`
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/work": {ok(standInStorage)},
		"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0/entries": {
			ok(first),
			refusal(http.StatusServiceUnavailable, "UNAVAILABLE", "{}"),
		},
	})

	stdout, stderr, exit := runCommand(t, []string{"ls", "work:", "--live", "--all", "--fields", "path", "-o", "tsv", "--endpoint", server.URL})
	if exit != 1 || !strings.Contains(stderr, "the server's own words") {
		t.Fatalf("exit %d, stderr %q, want the second page's refusal", exit, stderr)
	}
	if want := "path\na\n"; stdout != want {
		t.Fatalf("stdout = %q, want %q from the first page", stdout, want)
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

// TestLsSortRowLimit prints SORT_READ_LIMIT with the limit, what it limits
// and the listing by name, and prints nothing on standard output.
func TestLsSortRowLimit(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {refusal(http.StatusUnprocessableEntity, "SORT_READ_LIMIT", `{"field": "sort", "limit_files": 1000000}`)},
	})
	tooLarge := refusal(http.StatusUnprocessableEntity, "SORT_READ_LIMIT", `{"field": "sort", "limit_files": 100000000, "reason": "files"}`)
	objects, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {tooLarge},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage":   {ok(`{"path": "lake/", "children": []}`)},
	})
	uncounted, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {tooLarge},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage":   {refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"path": "lake/", "reason": "not_analyzed", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)},
		"GET /api/v1/record":                                  {ok(`{"server": {"read_only": false, "features": []}}`)},
	})
	unregistered, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {tooLarge},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage":   {refusal(http.StatusUnprocessableEntity, "USAGE_READ_LIMIT", `{"path": "lake/", "reason": "not_registered", "file_count": 200000000, "file_count_exact": true, "limit_files": 100000000}`)},
		"GET /api/v1/record":                                  {ok(`{"server": {"read_only": false, "features": []}}`)},
	})
	entries, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {refusal(http.StatusUnprocessableEntity, "SORT_READ_LIMIT", `{"field": "sort", "limit_entries": 1000000, "reason": "entries"}`)},
	})
	whole, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {tooLarge},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/usage":   {ok(`{"path": "lake/", "totals_only": true, "children": []}`)},
	})

	// A level too large to size is offered du's folders in an order du
	// has, where du answers, or the count that lets it; one of too many
	// entries, and any other order, the listing by name alone.
	runAgainst(t, objects, "ls", "archive:lake/", "--sort", "files").check(t, commandRun{
		stderr: "error: archive:lake/ holds more than 100,000,000 files, too many to sum its entries for a sort\n" +
			"  to list it by name: varve ls archive:lake/\n" +
			"  to see its folders in that order: varve du --sort files archive:lake/\n",
		exit: 1,
	})
	runAgainst(t, uncounted, "ls", "archive:lake/", "--sort", "size").check(t, commandRun{
		stderr: "error: archive:lake/ holds more than 100,000,000 files, too many to sum its entries for a sort\n" +
			"  to list it by name: varve ls archive:lake/\n" +
			"  to store its totals: varve inventory analyze archive\n",
		exit: 1,
	})
	// A level not registered is sized by a count, or else by registering
	// it, as a count of a truncated inventory registers no folder.
	runAgainst(t, unregistered, "ls", "archive:lake/", "--sort", "size").check(t, commandRun{
		stderr: "error: archive:lake/ holds more than 100,000,000 files, too many to sum its entries for a sort\n" +
			"  to list it by name: varve ls archive:lake/\n" +
			"  to store its totals: varve inventory analyze archive\n" +
			"  if it still has none: varve register archive:lake/\n",
		exit: 1,
	})
	// du of a level counted whole lists no folder: it is not offered.
	runAgainst(t, whole, "ls", "archive:lake/", "--sort", "size").check(t, commandRun{
		stderr: "error: archive:lake/ holds more than 100,000,000 files, too many to sum its entries for a sort\n" +
			"  to list it by name: varve ls archive:lake/\n",
		exit: 1,
	})
	runAgainst(t, objects, "ls", "archive:lake/", "--sort", "modified").check(t, commandRun{
		stderr: "error: archive:lake/ holds more than 100,000,000 files, too many to sum its entries for a sort\n" +
			"  to list it by name: varve ls archive:lake/\n",
		exit: 1,
	})
	runAgainst(t, entries, "ls", "archive:lake/", "--sort", "size").check(t, commandRun{
		stderr: "error: archive:lake/ has more than 1,000,000 entries, too many to sort by anything but name\n" +
			"  to list it by name: varve ls archive:lake/\n",
		exit: 1,
	})

	runAgainst(t, server, "ls", "archive:lake/", "--sort", "size").check(t, commandRun{
		stderr: "error: archive:lake/ holds more than 1,000,000 files, too many to sort by anything but name\n" +
			"  to list it by name: varve ls archive:lake/\n",
		exit: 1,
	})
	// A refusal with no reason is told by the limit it gives, or by none.
	for details, sentence := range map[string]string{
		`{"field": "sort", "limit_entries": 40000}`: "has more than 40,000 entries, too many to sort by anything but name",
		`{"field": "sort"}`:                         "is too large to sort by anything but name",
	} {
		bare, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/archive":                         {ok(standInArchive)},
			"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {refusal(http.StatusUnprocessableEntity, "SORT_READ_LIMIT", details)},
		})
		runAgainst(t, bare, "ls", "archive:lake/", "--sort", "size").check(t, commandRun{
			stderr: "error: archive:lake/ " + sentence + "\n" +
				"  to list it by name: varve ls archive:lake/\n",
			exit: 1,
		})
	}

	// A target that begins with a dash is printed as typed, after "--".
	working, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VARVE_PATH_MAP", filepath.Join(working, "-lake")+"=archive:lake/")
	runAgainst(t, server, "ls", "--sort", "size", "--", "-lake/").check(t, commandRun{
		stderr: "error: -lake/ holds more than 1,000,000 files, too many to sort by anything but name\n" +
			"  to list it by name: varve ls -- -lake/\n",
		exit: 1,
	})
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

// TestLsAllCountsTheLevelOfAnInventory gives a walk of every page of an
// inventory's level, whose pages in name order have no total, the count
// of the entries it joined.
func TestLsAllCountsTheLevelOfAnInventory(t *testing.T) {
	t.Setenv("VARVE_ENDPOINT", "")
	page := func(name, next string) string {
		return `{"items":[{"path":"lake/` + name + `","display_name":"` + name + `","kind":"object","entry":{"size_bytes":1,"allocated_bytes":null,"last_modified_at":null},"subtree":null}],` +
			`"next_cursor":` + next + `,"total":null,"listing":{"source":"inventory","inventory_id":"inv_d6jf8q0fctc5g3p2m7k0","coverage":"full","observed_at":"2026-11-27T17:17:00Z"},"warnings":[]}`
	}
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":                         {ok(standInArchive)},
		"GET /api/v1/storage/bk_d6jc2u0fctc5g3p2m7hg/entries": {ok(page("a", `"next"`)), ok(page("b", "null"))},
		"POST /api/v1/paths/query":                            {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})

	run := runAgainst(t, server, "ls", "archive:lake/", "--all", "-o", "json")
	var joined apiv1.EntryPage
	if run.exit != 0 || json.Unmarshal([]byte(run.stdout), &joined) != nil || joined.Total == nil || *joined.Total != 2 || len(joined.Items) != 2 {
		t.Fatalf("exit %d, stdout %s, stderr %s, want both entries and a total of 2", run.exit, run.stdout, run.stderr)
	}
}
