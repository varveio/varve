// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
)

const (
	tsvPathID     = "bk_d6jc2u0fctc5g3p2m7hg"
	tsvPathBase   = "/api/v1/storage/" + tsvPathID
	tsvPathTime   = "2026-11-24T03:10:00.000000000Z"
	tsvPathHeader = "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tattributes\tunsized_files\tunmeasured_entries\n"
)

func answeredPath(path string) string {
	return `{"storage_id":"` + tsvPathID + `","path":"` + path +
		`","registered_at":"` + tsvPathTime + `","description":"a\tb\nc","tags":{"team":"lab"},"attributes":{"run":7}}`
}

func wantedPathRow(path string) string {
	return tsvPathID + "\t" + path + strings.Repeat("\t\\N", 7) + "\t" +
		tsvPathTime + "\t{\"team\":\"lab\"}\ta\\tb\\nc\t{\"run\":7}\t\\N\t\\N\n"
}

// TestObservationFields checks lines of what the last refresh found
// (cli.yaml, show): a count or a time that is a lower bound reads "at
// least", unless only unread entries made the coverage truncated; a null
// size where there is something to size reads — and never "at least",
// whatever the coverage; a live figure a refresh wrote into an inventory
// reads as live, one read from the inventory names it.
func TestObservationFields(t *testing.T) {
	const inventory = "inv_d6jf8q0fctc5g3p2m7k0"
	inventoryID := inventory
	measured := apiv1.Timestamp{Time: time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)}
	modified := apiv1.Timestamp{Time: time.Date(2026, 11, 20, 9, 12, 0, 0, time.UTC)}
	directory := func(coverage apiv1.Coverage, subtree apiv1.SubtreeFacts) *apiv1.Observation {
		return &apiv1.Observation{Kind: apiv1.ObservedKindDirectory, Coverage: coverage, Subtree: &subtree}
	}
	from := func(source apiv1.Source) *apiv1.Observation {
		observation := directory(apiv1.CoverageFull, apiv1.SubtreeFacts{FileCount: 1})
		observation.ObservedAt, observation.Source, observation.InventoryID = measured, source, &inventoryID
		return observation
	}
	unreadOnly := directory(apiv1.CoverageTruncated, apiv1.SubtreeFacts{LastModifiedAt: &modified})
	unreadOnly.UnreadEntriesOnly = new(int64(1))

	for _, tc := range []struct {
		name        string
		observation *apiv1.Observation
		label, want string
	}{
		{"files, full", directory(apiv1.CoverageFull, apiv1.SubtreeFacts{FileCount: 1503}), "Files", "1,503"},
		{"files, truncated", directory(apiv1.CoverageTruncated, apiv1.SubtreeFacts{FileCount: 1503}), "Files", "at least 1,503"},
		{"unknown size, full", directory(apiv1.CoverageFull, apiv1.SubtreeFacts{FileCount: 86}), "Size", "—"},
		{"unknown size, truncated", directory(apiv1.CoverageTruncated, apiv1.SubtreeFacts{FileCount: 86}), "Size", "—"},
		{"live, written into an inventory", from(apiv1.SourceLive), "Path measured", "2026-11-29 10:00 UTC, live"},
		{"read from an inventory", from(apiv1.SourceInventory), "Path measured", "2026-11-29 10:00 UTC, inventory " + inventory},
		{"modified, full", directory(apiv1.CoverageFull, apiv1.SubtreeFacts{LastModifiedAt: &modified}), "Modified", "2026-11-20 09:12 UTC"},
		{"modified, truncated", directory(apiv1.CoverageTruncated, apiv1.SubtreeFacts{LastModifiedAt: &modified}), "Modified", "at least 2026-11-20 09:12 UTC"},
		{"modified, unread entries only", unreadOnly, "Modified", "2026-11-20 09:12 UTC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := "no line"
			for _, line := range observationFields(tc.observation, false) {
				if line.label == tc.label {
					got = line.value
				}
			}
			if got != tc.want {
				t.Errorf("%s: %q, want %q", tc.label, got, tc.want)
			}
		})
	}
}

// TestShowRegistered checks show of a registered path: its lines, a
// description's controls escaped; the Registered line of an automatic
// registration, of any method, one it does not know included, says the
// path is not registered and that an inventory analysis keeps its figures.
func TestShowRegistered(t *testing.T) {
	const automatic = "automatically, by an inventory analysis"
	for _, tc := range []struct {
		// method is the answer's registration_method, none where empty.
		method, registered string
	}{
		{"", "2026-11-24 03:10 UTC"},
		{"manual", "2026-11-24 03:10 UTC"},
		{"object_count", automatic},
		{"parent", automatic},
		{"discovery", automatic},
	} {
		t.Run("method "+tc.method, func(t *testing.T) {
			answer := answeredPath("answered")
			if tc.method != "" {
				answer = strings.TrimSuffix(answer, "}") + `,"registration_method":"` + tc.method + `"}`
			}
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive":  {ok(standInArchive)},
				"GET " + tsvPathBase + "/path": {ok(answer)},
			})
			want := "Path:           archive:answered\nDescription:    a\\u{9}b\\u{A}c\nRegistered:     " + tc.registered + "\nAttributes:     run=7\nPath measured:  never\n"
			runAgainst(t, server, "show", "archive:answered").check(t, commandRun{stdout: want})
		})
	}
}

// show of a path that is not registered prints the tags it would inherit
// from the nearest registration; for a Bucket path typed without its
// final slash whose folder is a manual registration, as where an object
// shares the folder's name, its first step shows that folder. An
// automatic registration there is no registered folder.
func TestShowUnregisteredPathInheritedTags(t *testing.T) {
	const route = "GET " + tsvPathBase + "/path"
	const details = `{"storage_id":"` + tsvPathID + `","path":"parent/child","nearest_registered_path":`
	const steps = "error: archive:parent/child is not registered\n"
	const register = "  to register it: varve register archive:parent/child\n"
	const nearest = "  nearest registered path: archive:parent\n"
	const folder = "  to show the registered folder: varve show archive:parent/child/\n"
	const tags = "  Tags: project=atlas  (from archive:parent)\n        site=west  (from archive:)\n"
	parent := ok(`{"effective_tags":{"site":{"value":"west","inherited":true,"inherited_from":""},"project":{"value":"atlas","inherited":false}}}`)
	none := refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", details+`"parent"}`)
	manual := ok(`{"path":"parent/child/","registration_method":"manual"}`)
	automatic := ok(`{"path":"parent/child/","registration_method":"parent"}`)
	for _, tc := range []struct {
		name    string
		path    string
		folder  standInAnswer
		answer  standInAnswer
		args    []string
		stderr  string
		queries []string
	}{
		{"inherits", `"parent"`, none, parent, nil, steps + nearest + register + tags, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"folder", `"parent"`, manual, parent, nil, steps + folder + nearest + register + tags, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"automatic-folder", `"parent"`, automatic, parent, nil, steps + nearest + register + tags, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"no-nearest", "null", none, parent, nil, steps + register, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F"}},
		{"read-failed", `"parent"`, none, refusal(http.StatusNotFound, "NOT_FOUND", `{}`), nil, steps + nearest + register, []string{"path=parent%2Fchild", "path=parent%2Fchild%2F", "path=parent"}},
		{"json", `"parent"`, none, parent, []string{"-o", "json"}, "", []string{"path=parent%2Fchild"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := refusal(http.StatusNotFound, "PATH_NOT_REGISTERED", details+tc.path+"}")
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/archive": {ok(standInArchive)},
				route:                         {failure, tc.folder, tc.answer},
			})
			got := runAgainst(t, server, append([]string{"show", "archive:parent/child"}, tc.args...)...)
			if tc.name == "json" {
				if !sameJSON(t, got.stderr, failure.body) {
					t.Errorf("stderr = %q, want %s", got.stderr, failure.body)
				}
				got.stderr = ""
			}
			got.check(t, commandRun{stderr: tc.stderr, exit: 1})
			if got := stand.queries(route); !slices.Equal(got, tc.queries) {
				t.Errorf("getPath queries = %q, want %q", got, tc.queries)
			}
		})
	}
}

func TestAttributeReadTSV(t *testing.T) {
	path := answeredPath("answered")
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage/archive":   {ok(standInArchive)},
		"GET " + tsvPathBase + "/path":  {ok(path)},
		"GET " + tsvPathBase + "/paths": {ok(`{"items":[` + path + `],"next_cursor":null,"total":1}`)},
	})
	row := wantedPathRow("answered")
	for _, args := range [][]string{
		{"show", "archive:requested", "-o", "tsv"},
		{"paths", "archive:", "--nearest", "-o", "tsv"},
	} {
		runAgainst(t, server, args...).check(t, commandRun{stdout: tsvPathHeader + row})
		runAgainst(t, server, append(args, "--no-header")...).check(t, commandRun{stdout: row})
	}
}
