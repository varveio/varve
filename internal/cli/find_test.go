// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

// sentQuery runs args against a stand-in server and returns the body of
// the one queryPaths request they send, and its filter.query.
func sentQuery(t *testing.T, args ...string) (string, string) {
	t.Helper()
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"next_cursor":null,"groups":{}}`)},
	})

	got := runAgainst(t, server, args...)
	if got.exit != exitDone || len(stand.sent) != 1 {
		t.Fatalf("%v: exit %d, %d requests: %s", args, got.exit, len(stand.sent), got.stderr)
	}
	var body struct {
		Filter struct {
			Query string `json:"query"`
		} `json:"filter"`
	}
	if err := json.Unmarshal([]byte(stand.sent[0].body), &body); err != nil {
		t.Fatal(err)
	}

	return stand.sent[0].body, body.Filter.Query
}

// TestFindFlagsWriteQueryText checks the filter.query the filter flags
// write: their terms first, in the order of the flags, each value quoted,
// then --query, in parentheses when its top level is joined by OR.
func TestFindFlagsWriteQueryText(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"find", "--query", "env:prod -stage:tmp"}, `env:prod -stage:tmp`},
		{[]string{"find", "-q", "-area:work"}, `-area:work`},
		{[]string{"find", "-q=-area:work"}, `-area:work`},
		{[]string{"find", "--tag", "team=core"}, `team:"core"`},
		{[]string{"find", "--tag", "team=core", "--tag", "env=prod", "--tag", "team=ops"}, `team:"core","ops" env:"prod"`},
		{[]string{"find", "--tag", `owner=Diaz, "A"`}, `owner:"Diaz, \"A\""`},
		{[]string{"find", "--tag", "size=big"}, `"size":"big"`},
		{[]string{"find", "--direct-tag", "owner=dana"}, `direct:owner:"dana"`},
		{[]string{"find", "--missing-tag", "owner", "--missing-tag", "stage"}, `-owner:* -stage:*`},
		{[]string{"find", "--refresh-status", "never", "--refresh-status", "absent"}, `refresh:never,absent`},
		{[]string{"find", "--min-size", "1K", "--max-file-size", "2K"}, `size:>=1024 file_size:<=2048`},
		{[]string{"find", "--registered-since", "2026-01-02T03:04:05Z", "--modified-before", "2026-02-01T00:00:00Z"}, `registered:>=2026-01-02T03:04:05Z modified:<2026-02-01T00:00:00Z`},
		{[]string{"find", "--refreshed-since", "2026-01-02T03:04:05Z", "--refreshed-before", "2026-02-01T00:00:00Z"}, `refreshed:>=2026-01-02T03:04:05Z refreshed:<2026-02-01T00:00:00Z`},
		{[]string{"find", "--registered-before", "2026-02-01T00:00:00Z", "--modified-since", "2026-01-02T03:04:05Z"}, `registered:<2026-02-01T00:00:00Z modified:>=2026-01-02T03:04:05Z`},
		{[]string{"find", "--tag", "team=core", "-q", "env:prod OR env:dev"}, `team:"core" (env:prod OR env:dev)`},
		{[]string{"find", "--tag", "team=core", "-q", "(env:prod OR env:dev) x"}, `team:"core" (env:prod OR env:dev) x`},
		{[]string{"search", "atlas", "env:prod"}, `"atlas" "env:prod"`},
		{[]string{"search", "s3://atlas/x", `say "hi"`, "--tag", "team=core", "-q", "a:b"}, `"s3://atlas/x" "say \"hi\"" team:"core" a:b`},
		{[]string{"find", "--min-size", "5", "--refresh-status", "truncated"}, `refresh:truncated size:>=5`},
		{[]string{"find", "--min-size", "5", "--refresh-status", "truncated", "--refresh-status", "full"}, `refresh:truncated,full size:>=5`},
	} {
		if _, got := sentQuery(t, append([]string{test.args[0], "-o", "json"}, test.args[1:]...)...); got != test.want {
			t.Errorf("%q: query = %s, want %s", test.args, got, test.want)
		}
	}

	// The whole body, where a flag sets a member besides the query; size
	// bounds add no refresh status of their own.
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"find", "--include-varve"}, `{"filter":{"include_varve":true}}`},
		{[]string{"find", "--sort", "size", "--min-size", "1GiB", "--max-size", "2GiB"}, `{"filter":{"query":"size:\u003e=1073741824 size:\u003c=2147483648"},"sort":"size"}`},
		{[]string{"search", "atlas", "--sort", "size", "--min-size", "1GiB", "--max-size", "2GiB"}, `{"filter":{"query":"\"atlas\" size:\u003e=1073741824 size:\u003c=2147483648"},"sort":"size"}`},
	} {
		if body, _ := sentQuery(t, append([]string{test.args[0], "-o", "json"}, test.args[1:]...)...); body != test.want {
			t.Errorf("%q: body = %s, want %s", test.args, body, test.want)
		}
	}
}

// TestFindRefusesFlagsBeforeAnyRequest refuses, as a mistake of the
// command line and before any request: two flags that cannot be used
// together, a flag without the one it needs, a key, value, status or time
// that the query would misread (a negation, free text, another condition,
// a tag that matches nothing, a year outside 0000 to 9999 in UTC), and a
// SIZE that is malformed or above the largest int64.
func TestFindRefusesFlagsBeforeAnyRequest(t *testing.T) {
	const notKey = ` is not a key: a key is at most 128 lowercase letters, digits, '.', '_' and '-', starting with a letter or digit`
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--limit", "5", "--all"}, "--limit and --all cannot be used together"},
		{[]string{"--group-by", "team", "--limit", "5"}, "--group-by and --limit cannot be used together"},
		{[]string{"--group-by", "team", "--all"}, "--group-by and --all cannot be used together"},
		{[]string{"--group-by", "team", "--sort", "size"}, "--group-by and --sort cannot be used together"},
		{[]string{"--group-sort", "files"}, "--group-sort needs --group-by"},
		{[]string{"--group-limit", "1"}, "--group-limit needs --group-by"},
		{[]string{"--tag", "-owner=-tmp"}, `--tag: "-owner"` + notKey},
		{[]string{"--tag", "a b=v"}, `--tag: "a b"` + notKey},
		{[]string{"--direct-tag", "Owner=dana"}, `--direct-tag: "Owner"` + notKey},
		{[]string{"--missing-tag", "threads:2"}, `--missing-tag: "threads:2"` + notKey},
		{[]string{"--tag", "owner="}, `--tag: a value of "owner" is empty`},
		{[]string{"--direct-tag", "owner=dana", "--direct-tag", "stage="}, `--direct-tag: a value of "stage" is empty`},
		{[]string{"--refresh-status", "full OR owner:-tmp"}, `--refresh-status needs never, absent, truncated or full, got "full OR owner:-tmp"`},
		{[]string{"--registered-since", "0000-01-01T00:00:00+01:00"}, `--registered-since needs TIME, got "0000-01-01T00:00:00+01:00"`},
		{[]string{"--modified-before", "9999-12-31T23:30:00-01:00"}, `--modified-before needs TIME, got "9999-12-31T23:30:00-01:00"`},
		{[]string{"--min-size", "1i"}, `--min-size needs SIZE, got "1i"`},
		{[]string{"--min-size", "1Ki"}, `--min-size needs SIZE, got "1Ki"`},
		{[]string{"--min-size", "1P"}, `--min-size needs SIZE, got "1P"`},
		{[]string{"--min-size", "1KiBB"}, `--min-size needs SIZE, got "1KiBB"`},
		{[]string{"--min-size", "9223372036854775808"}, `--min-size needs SIZE, got "9223372036854775808"`},
		{[]string{"--min-size", "9223372036854775807.5"}, `--min-size needs SIZE, got "9223372036854775807.5"`},
		{[]string{"--min-size", "8EiB"}, `--min-size needs SIZE, got "8EiB"`},
	} {
		server, stand := serveRoutes(t, nil)
		runAgainst(t, server, append([]string{"find"}, test.args...)...).check(t, commandRun{
			stderr: "error: " + test.want + "\n  see: varve find --help\n",
			exit:   exitUsage,
		})
		if len(stand.sent) != 0 {
			t.Errorf("%q: sent %d requests, want none", test.args, len(stand.sent))
		}
	}
}

// TestFindQueryErrorIsOfWhatWasTyped refuses a --query that cannot be read
// with where it goes wrong in the text typed, whatever the other flags
// write before it.
func TestFindQueryErrorIsOfWhatWasTyped(t *testing.T) {
	for _, args := range [][]string{
		{"find", "-q", `café "x`, "-o", "json"},
		{"find", "--tag", "owner=x", "--min-size", "1K", "-q", `café "x`, "-o", "json"},
		{"search", "word", "-q", `café "x`, "-o", "json"},
	} {
		server, stand := serveRoutes(t, nil)
		got := runAgainst(t, server, args...)
		var answer struct {
			Error struct {
				Code    string         `json:"code"`
				Message string         `json:"message"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(got.stderr), &answer); err != nil || len(stand.sent) != 0 {
			t.Fatalf("%q: exit %d, %d requests, stderr %q", args, got.exit, len(stand.sent), got.stderr)
		}
		if answer.Error.Code != "INVALID_REQUEST" || answer.Error.Details["field"] != "filter.query" ||
			answer.Error.Details["start"] != 5.0 || answer.Error.Details["end"] != 7.0 || !strings.Contains(answer.Error.Message, "(at character 6)") {
			t.Errorf("%q: %+v, want the quote at character 6", args, answer.Error)
		}
	}
}

// TestDuQueryErrorIsTheCLIs refuses a du --query that the server would
// refuse before any request, in the CLI's JSON error form under -o json,
// and after a TARGET that is a command-line mistake.
func TestDuQueryErrorIsTheCLIs(t *testing.T) {
	long := strings.Repeat("ext:bam ", 512) + "ext:bam"
	for _, test := range []struct {
		args    []string
		details map[string]any
	}{
		{[]string{"du", "archive:", "-q", "files:>10", "-o", "json"}, map[string]any{"field": "query", "start": 0.0, "end": 6.0}},
		{[]string{"du", "archive:", "-q", long, "-o", "json"}, map[string]any{"field": "query"}},
	} {
		server, stand := serveRoutes(t, nil)
		got := runAgainst(t, server, test.args...)
		var answer struct {
			Error struct {
				Code    string         `json:"code"`
				Details map[string]any `json:"details"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(got.stderr), &answer); err != nil || got.exit != exitFailure || len(stand.sent) != 0 {
			t.Errorf("%.40q: exit %d, %d requests, stderr %q", test.args, got.exit, len(stand.sent), got.stderr)
			continue
		}
		if answer.Error.Code != "INVALID_REQUEST" || !reflect.DeepEqual(answer.Error.Details, test.details) {
			t.Errorf("%.40q: %+v, want INVALID_REQUEST with %v", test.args, answer.Error, test.details)
		}
	}

	server, stand := serveRoutes(t, nil)
	got := runAgainst(t, server, "du", "ftp://x", "-q", "files:>10")
	if got.exit != exitUsage || len(stand.sent) != 0 || !strings.Contains(got.stderr, "scheme") {
		t.Errorf("a mistaken TARGET and query: exit %d, %d requests, stderr %q; want the TARGET's mistake", got.exit, len(stand.sent), got.stderr)
	}
}

// Find says how many automatic registrations the answer hid, after its
// other notes, in table and wide alone.
func TestFindNotesHiddenAutomaticRegistrations(t *testing.T) {
	for _, tc := range []struct {
		omitted string
		args    []string
		stderr  string
	}{
		{"3", nil, "note: no registered paths match\nnote: 3 automatic registrations are hidden; --include-automatic lists them\n"},
		{"1", []string{"-o", "wide"}, "note: no registered paths match\nnote: 1 automatic registration is hidden; --include-automatic lists it\n"},
		{"0", nil, "note: no registered paths match\n"},
		{"3", []string{"-o", "json"}, ""},
		{"3", []string{"-o", "tsv"}, ""},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"POST /api/v1/paths/query": {ok(`{"items":[],"total":0,"omitted_automatic_count":` + tc.omitted + `,"next_cursor":null,"groups":{}}`)},
		})
		got := runAgainst(t, server, append([]string{"find"}, tc.args...)...)
		if got.exit != exitDone || got.stderr != tc.stderr {
			t.Errorf("%v with %s hidden: exit %d, stderr %q, want %q", tc.args, tc.omitted, got.exit, got.stderr, tc.stderr)
		}
		if slices.Contains(tc.args, "json") && !strings.Contains(got.stdout, `"omitted_automatic_count": `+tc.omitted) {
			t.Errorf("-o json: %q", got.stdout)
		}
	}
}

// TestFindSizeBoundsSent checks the terms find writes for --min-size and
// --max-size, and the range [GTE, LT) the server reads them as: exact past 2^53, a
// fraction of a byte rounded inward, and the largest int64 as a maximum
// leaving the upper end open. They bound size, the figure a row shows,
// and --min-file-size and --max-file-size bound file_size.
func TestFindSizeBoundsSent(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		query string
		want  string
	}{
		{[]string{"--min-size", "9007199254740993"}, `size:>=9007199254740993`, `9007199254740993..`},
		{[]string{"--min-size", "9223372036854775807"}, `size:>=9223372036854775807`, `9223372036854775807..`},
		{[]string{"--max-size", "9223372036854775806"}, `size:<=9223372036854775806`, `..9223372036854775807`},
		{[]string{"--max-size", "9223372036854775807"}, `size:<=9223372036854775807`, `0..`},
		{[]string{"--min-size", "5", "--max-size", "9223372036854775807"}, `size:>=5 size:<=9223372036854775807`, `5..`},
		{[]string{"--min-size", "1.1K", "--max-size", "1.1K"}, `size:>=1127 size:<=1126`, `1127..1127`},
		{[]string{"--min-size", "1.5GB", "--max-size", "2TiB"}, `size:>=1500000000 size:<=2199023255552`, `1500000000..2199023255553`},
		{[]string{"--min-size", "5", "--max-size", "1.1K"}, `size:>=5 size:<=1126`, `5..1127`},
		{[]string{"--min-file-size", "5", "--max-file-size", "1.1K"}, `file_size:>=5 file_size:<=1126`, `5..1127`},
	} {
		_, query := sentQuery(t, append([]string{"find", "-o", "json"}, tc.args...)...)
		if query != tc.query {
			t.Errorf("%v: query = %s, want %s", tc.args, query, tc.query)
		}

		read, err := pathquery.Parse(query, time.Now())
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		bounds := read.Size
		if strings.HasSuffix(tc.args[0], "-file-size") {
			bounds = read.FileSize
		}
		if got := rangeText(bounds); got != tc.want {
			t.Errorf("%s reads as %s, want %s", query, got, tc.want)
		}
	}
}

// rangeText is a range given as GTE..LT, an open end empty.
func rangeText(bounds storage.ByteRange) string {
	if !bounds.Given {
		return "not given"
	}
	end := func(bound *int64) string {
		if bound == nil {
			return ""
		}
		return strconv.FormatInt(*bound, 10)
	}

	return end(bounds.GTE) + ".." + end(bounds.LT)
}

// TestFindInAFilesystemWithoutASlugPrintsItsMachinePath: find scoped to a
// Filesystem without a slug, typed by its ID, prints each row as its
// machine's path, as it prints the rows of a scope typed so.
func TestFindInAFilesystemWithoutASlugPrintsItsMachinePath(t *testing.T) {
	disk := testtemp.NewDisk(t)
	mount := disk.Path
	address := "devbox:" + mount
	child := "devbox:" + filepath.Join(mount, "a")

	server, _ := serveRoutes(t, unnamedRoutes(t, mount, "", "a"))

	got := runAgainst(t, server, "find", "fs_d6jc2s8fctc5g3p2m7g0:")
	if got.exit != 0 || !strings.Contains(got.stdout, child+" ") || !strings.Contains(got.stdout, address+" ") || strings.Contains(got.stdout, "fs_") {
		t.Errorf("find = %+v, want exit 0 and the rows %s and %s, no fs_", got, address, child)
	}
}

func TestListGroupByTagBuildsFacetQueryAndRendersValues(t *testing.T) {
	now := time.Now().UTC()
	observed := func(ago time.Duration) string {
		return now.Add(-ago).Format(time.RFC3339Nano)
	}
	body := fmt.Sprintf(`{"items":[],"total":3,"next_cursor":null,"groups":{"owner":{
		"basis":"subtree","overlaps":false,"storages":[],"total_values":2,"values":[
			{"value":"dana","path_count":2,"oldest_observed_at":%q,"newest_observed_at":%q},
			{"value":"lee","path_count":1,"oldest_observed_at":%q,"newest_observed_at":%q}
		]}}}`, observed(49*time.Hour), observed(150*time.Minute), observed(90*time.Minute), observed(90*time.Minute))
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		"POST /api/v1/paths/query": {ok(body)},
	})

	got := runAgainst(t, server, "find", "--group-by", "owner", "-o", "wide")
	if got.exit != exitDone || len(stand.sent) != 1 {
		t.Fatalf("exit %d, %d requests: %s", got.exit, len(stand.sent), got.stderr)
	}
	for _, want := range []string{`"group_by":["owner"]`, `"include":["groups"]`} {
		if !strings.Contains(stand.sent[0].body, want) {
			t.Errorf("query = %s, want %s", stand.sent[0].body, want)
		}
	}

	lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
	if len(lines) != 4 {
		t.Fatalf("want a basis line, headings and two value rows, got %q", got.stdout)
	}
	for i, want := range []string{
		"KEY VALUE PATHS FILES SIZE ALLOCATED MODIFIED UNREFRESHED TRUNCATED OLDEST NEWEST UNCOSTED UNPRICED",
		"owner dana 2 — — — — 0 0 2d ago 2h ago 0",
		"owner lee 1 — — — — 0 0 1h ago 1h ago 0",
	} {
		line := strings.Join(strings.Fields(lines[i+1]), " ")
		if line != want {
			t.Errorf("line %d = %q, want %q", i+2, line, want)
		}
	}
}

// TestGroupSourceLine dates grouped totals that all add up one storage's
// inventory by when its listing ended, and prints no line for groups that
// add up two storages, a stored observation, a value with no date, or no
// read at all.
func TestGroupSourceLine(t *testing.T) {
	listed := apiv1.Timestamp{Time: time.Date(2026, 12, 2, 11, 55, 0, 0, time.UTC)}
	later := apiv1.Timestamp{Time: listed.Add(time.Minute)}
	group := func(values []apiv1.PathGroupValue, storages ...apiv1.PathGroupStorage) map[string]apiv1.PathGroup {
		return map[string]apiv1.PathGroup{"project": {Basis: apiv1.PathGroupBasisPartition, Storages: storages, Values: values}}
	}
	one := apiv1.PathGroupStorage{StorageID: "bk_d6jc2u0fctc5g3p2m7hg", Basis: apiv1.PathGroupStorageBasisPartition}
	other := apiv1.PathGroupStorage{StorageID: "bk_d6jc2u0fctc5g3p2m7h0", Basis: apiv1.PathGroupStorageBasisPartition}
	stored := apiv1.PathGroupStorage{StorageID: "fs_d6jc2s8fctc5g3p2m7g0", Basis: apiv1.PathGroupStorageBasisSubtree}
	dated := []apiv1.PathGroupValue{{OldestObservedAt: &listed, NewestObservedAt: &listed}, {OldestObservedAt: &listed, NewestObservedAt: &listed}}
	mixed := []apiv1.PathGroupValue{{OldestObservedAt: &listed, NewestObservedAt: &listed}, {}}

	for _, c := range []struct {
		name   string
		groups map[string]apiv1.PathGroup
		want   string
	}{
		{"one inventory", group(dated, one), "Inventory as of 2026-12-02 11:55 UTC · 0s ago\n"},
		{"two inventories", group(dated, one, other), ""},
		{"a stored observation", group(dated, stored), ""},
		{"a value undated", group(mixed, one), ""},
		{"two times", group([]apiv1.PathGroupValue{{OldestObservedAt: &listed, NewestObservedAt: &later}}, one), ""},
		{"no read", group([]apiv1.PathGroupValue{{}}, one), ""},
	} {
		var out strings.Builder
		if err := writeGroupSource(&out, listed.Time, []string{"project"}, c.groups); err != nil || out.String() != c.want {
			t.Errorf("%s: %q, %v, want %q", c.name, out.String(), err, c.want)
		}
	}
}

// TestFindWindowsMachineScopeFromPOSIX checks the paths that find, search --in
// and status --under send for a Windows path. When the machine's Filesystems
// are not at Windows paths, nothing is sent, since the scope would name a
// folder there.
func TestFindWindowsMachineScopeFromPOSIX(t *testing.T) {
	t.Setenv("VARVE_PATH_MAP", "")

	for _, test := range []struct {
		name         string
		disks        []string
		target, want string
	}{
		{"linux", []string{"/srv"}, "pc:/srv/work", "/srv/work"},
		{"macos", []string{"/Volumes/Work"}, "pc:/Volumes/Work", "/Volumes/Work"},
		{"posix-backslash", []string{"/data"}, `pc:/data/a\b`, `/data/a\b`},
		{"drive", []string{`D:\`}, `pc:D:\work`, "/D:/work"},
		{"share", []string{`C:\`}, `pc:\\Server\Share\Work`, "/server/share/Work"},
		{"a drive of a machine with no Filesystem", nil, `pc:D:\work`, "/D:/work"},
		{"a drive of a machine that is not Windows", []string{"/C:/x"}, `pc:C:\x`, ""},
		{"a share of a machine that is not Windows", []string{"/nas/lab"}, `pc:\\nas\lab`, ""},
		{"a drive of a machine recorded with both forms", []string{`D:\data`, "/C:/x"}, `pc:C:\x`, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			machine := apiv1.Machine{ID: fixtureMachineID, Slug: "pc"}
			disks := apiv1.StoragePage{Items: []apiv1.Storage{}}
			for _, disk := range test.disks {
				disks.Items = append(disks.Items, filesystemFixture(disk, nil))
			}
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/record":       {fixtureAnswer(t, http.StatusOK, apiv1.Record{})},
				"GET /api/v1/storage/pc":   {refusal(http.StatusNotFound, "STORAGE_NOT_FOUND", "{}")},
				"GET /api/v1/machines/pc":  {fixtureAnswer(t, http.StatusOK, machine)},
				"GET /api/v1/storage":      {fixtureAnswer(t, http.StatusOK, disks)},
				"POST /api/v1/paths/query": {filesystemQueryRows(t)},
			})

			commands := [][]string{{"find", test.target}, {"search", "word", "--in", test.target}}
			if test.want == "" {
				for _, args := range append(commands, []string{"status", "--under", test.target}) {
					got := runAgainstOn(t, posixHost(), server, append(args, "-o", "json")...)
					if got.exit != 1 || !strings.Contains(got.stderr, `"INVALID_PATH"`) {
						t.Errorf("%v = %+v, want INVALID_PATH", args, got)
					}
				}
				if sent := append(stand.writes(), stand.queries("GET /api/v1/record")...); strings.Contains(strings.Join(sent, " "), "machine") || strings.Contains(strings.Join(sent, " "), "under") {
					t.Errorf("sent %q, want no scope", sent)
				}
				return
			}
			for index, args := range commands {
				got := runAgainstOn(t, posixHost(), server, append(args, "-o", "json")...)
				if got.exit != 0 {
					t.Fatalf("%v exit %d: %s", args, got.exit, got.stderr)
				}
				writes := stand.writes()
				if len(writes) != index+1 {
					t.Fatalf("%v sent %v, want one path query more", args, writes)
				}
				var query apiv1.PathQuery
				if err := json.Unmarshal([]byte(strings.TrimPrefix(writes[index], "POST /api/v1/paths/query ")), &query); err != nil {
					t.Fatal(err)
				}
				if query.Filter == nil || query.Filter.Machine == nil || query.Filter.Machine.ID != machine.ID || query.Filter.Machine.Path == nil {
					t.Fatalf("%v sent %s, want the machine %s and a path", args, writes[index], machine.ID)
				}
				if path := *query.Filter.Machine.Path; path != test.want {
					t.Errorf("%v machine scope path = %q, want %q", args, path, test.want)
				}
			}

			got := runAgainstOn(t, posixHost(), server, "status", "--under", test.target, "-o", "json")
			if got.exit != 0 {
				t.Fatalf("status exit %d: %s", got.exit, got.stderr)
			}
			requests := stand.queries("GET /api/v1/record")
			params, err := url.ParseQuery(requests[len(requests)-1])
			if err != nil {
				t.Fatal(err)
			}
			var under apiv1.MachineScope
			if err := json.Unmarshal([]byte(params.Get("under")), &under); err != nil {
				t.Fatalf("status under = %q: %v", params.Get("under"), err)
			}
			if under.ID != machine.ID || under.Path == nil {
				t.Fatalf("status scope = %+v, want machine %s and a path", under, machine.ID)
			}
			if *under.Path != test.want {
				t.Errorf("status machine scope path = %q, want %q", *under.Path, test.want)
			}
		})
	}
}

// sameOutput reports each stream and the exit that differ from want; a
// want of JSON is compared as JSON, member order and indentation aside.
func sameOutput(t *testing.T, got, want commandRun) {
	t.Helper()
	if got.exit != want.exit {
		t.Errorf("exit = %d, want %d", got.exit, want.exit)
	}
	if strings.HasPrefix(want.stdout, "{") {
		if !sameJSON(t, got.stdout, want.stdout) {
			t.Errorf("stdout = %s, want the JSON %s", got.stdout, want.stdout)
		}
	} else if got.stdout != want.stdout {
		t.Errorf("stdout = %q, want %q", got.stdout, want.stdout)
	}
	if got.stderr != want.stderr {
		t.Errorf("stderr = %q, want %q", got.stderr, want.stderr)
	}
}

// unmeasuredSetValue is a value of the key set whose paths, as many as
// paths, were never refreshed: no figure, each path unobserved.
func unmeasuredSetValue(value string, paths int) string {
	return fmt.Sprintf(`{"value":%s,"path_count":%d,"file_count":null,"size_bytes":null,"allocated_bytes":null,"estimated_storage_cost":null,"last_modified_at":null,"oldest_observed_at":null,"newest_observed_at":null,"unobserved_count":%[2]d,"truncated_count":0,"cost_unknown_count":%[2]d,"size_unknown_count":%[2]d,"allocation_unknown_count":%[2]d,"unsized_files":0,"unmeasured_entries":0,"totals_in_ancestor_count":0,"without_stored_totals_count":0}`, value, paths)
}

// emptySetValue is a value of the key set whose one path is a measured
// empty folder: zero files and bytes, its own block on disk.
const emptySetValue = `{"value":"c","path_count":1,"file_count":0,"size_bytes":0,"allocated_bytes":4096,"estimated_storage_cost":null,"last_modified_at":null,"oldest_observed_at":"2026-12-21T23:31:30.744713000Z","newest_observed_at":"2026-12-21T23:31:30.744713000Z","unobserved_count":0,"truncated_count":0,"cost_unknown_count":1,"size_unknown_count":0,"allocation_unknown_count":0,"unsized_files":0,"unmeasured_entries":0,"totals_in_ancestor_count":0,"without_stored_totals_count":0}`

// setGroups is an answer grouped by set of work, total values in all,
// with values.
func setGroups(total int, values ...string) string {
	return fmt.Sprintf(`{"items":[],"total":0,"next_cursor":null,"omitted_automatic_count":0,"groups":{"set":{"basis":"subtree","overlaps":false,"storages":[{"basis":"subtree","pricing":null,"storage_id":"fs_d6jc2s8fctc5g3p2m7g0"}],"total_values":%d,"values":[%s]}}}`, total, strings.Join(values, ","))
}

// TestFindGroupOutput checks what find --group-by prints for each format:
// a value no path of which is measured has no figure (— or \N, null in
// JSON), never a zero, and a measured empty path keeps its zeros; the
// note of values left out by --group-limit, in every format but JSON;
// the note of paths never refreshed, in table and wide alone, counting
// the values shown; and the request the flags build.
func TestFindGroupOutput(t *testing.T) {
	const (
		basis      = "set: overlapping registered-path totals; exclusive totals come only from an inventory\n"
		tsvHeader  = "key\tvalue\tpath_count\tfile_count\tsize_bytes\tmonthly_usd\tallocated_bytes\tlast_modified_at\tunobserved_count\ttruncated_count\toldest_observed_at\tnewest_observed_at\tcost_unknown_count\tunpriced_objects\tunpriced_bytes\tprice_basis\tunsized_files\tunmeasured_entries\tsize_unknown_count\tallocation_unknown_count\n"
		tsvA       = "set\ta\t1\t\\N\t\\N\t\\N\t\\N\t\\N\t1\t0\t\\N\t\\N\t1\t\\N\t\\N\t\\N\t0\t0\t1\t1\n"
		cut        = "note: 1 of 3 values of set shown; --group-limit 3 for every value\n"
		threeNever = "note: set: 3 paths were never refreshed and are not in FILES or SIZE\n"
		oneNever   = "note: set: 1 path was never refreshed and is not in FILES or SIZE\n"
		grouped    = `{"filter":{"storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":""},"group_by":["set"],"include":["groups"]}`
	)
	a, b, none := unmeasuredSetValue(`"a"`, 1), unmeasuredSetValue(`"b"`, 1), unmeasuredSetValue("null", 1)
	unmeasured := setGroups(3, a, b, none)
	measured := setGroups(4, emptySetValue, a, b, none)

	for _, tc := range []struct {
		name           string
		args           []string
		answer         string
		sent           string
		stdout, stderr string
	}{
		{"table", nil, unmeasured, grouped, basis + `KEY  VALUE  PATHS  FILES  SIZE
set  a          1      —     —
set  b          1      —     —
set  —          1      —     —
`, threeNever},
		{"wide", []string{"-o", "wide"}, unmeasured, "", basis + `KEY  VALUE  PATHS  FILES  SIZE  ALLOCATED  MODIFIED  UNREFRESHED  TRUNCATED  OLDEST  NEWEST  UNCOSTED  UNPRICED
set  a          1      —     —          —  —                   1          0  —       —              1  
set  b          1      —     —          —  —                   1          0  —       —              1  
set  —          1      —     —          —  —                   1          0  —       —              1  
`, threeNever},
		{"tsv", []string{"-o", "tsv"}, unmeasured, "", tsvHeader + tsvA +
			"set\tb\t1\t\\N\t\\N\t\\N\t\\N\t\\N\t1\t0\t\\N\t\\N\t1\t\\N\t\\N\t\\N\t0\t0\t1\t1\n" +
			"set\t\\N\t1\t\\N\t\\N\t\\N\t\\N\t\\N\t1\t0\t\\N\t\\N\t1\t\\N\t\\N\t\\N\t0\t0\t1\t1\n", ""},
		{"table cut", []string{"--group-limit", "1"}, setGroups(3, a),
			`{"filter":{"storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":""},"group_by":["set"],"group_limit":1,"include":["groups"]}`,
			basis + "KEY  VALUE  PATHS  FILES  SIZE\nset  a          1      —     —\n", cut + oneNever},
		{"wide cut", []string{"--group-limit", "1", "-o", "wide"}, setGroups(3, a), "", basis + `KEY  VALUE  PATHS  FILES  SIZE  ALLOCATED  MODIFIED  UNREFRESHED  TRUNCATED  OLDEST  NEWEST  UNCOSTED  UNPRICED
set  a          1      —     —          —  —                   1          0  —       —              1  
`, cut + oneNever},
		{"tsv cut", []string{"--group-limit", "1", "-o", "tsv"}, setGroups(3, a), "", tsvHeader + tsvA, cut},
		{"json cut", []string{"--group-limit", "1", "-o", "json"}, setGroups(3, a), "", setGroups(3, a), ""},
		{"measured empty", nil, measured, "", basis + `KEY  VALUE  PATHS  FILES  SIZE
set  c          1      0   0 B
set  a          1      —     —
set  b          1      —     —
set  —          1      —     —
`, threeNever},
		{"measured empty tsv", []string{"-o", "tsv"}, measured, "", tsvHeader +
			"set\tc\t1\t0\t0\t\\N\t4096\t\\N\t0\t0\t2026-12-21T23:31:30.744713000Z\t2026-12-21T23:31:30.744713000Z\t1\t\\N\t\\N\t\\N\t0\t0\t0\t0\n" + tsvA +
			"set\tb\t1\t\\N\t\\N\t\\N\t\\N\t\\N\t1\t0\t\\N\t\\N\t1\t\\N\t\\N\t\\N\t0\t0\t1\t1\n" +
			"set\t\\N\t1\t\\N\t\\N\t\\N\t\\N\t\\N\t1\t0\t\\N\t\\N\t1\t\\N\t\\N\t\\N\t0\t0\t1\t1\n", ""},
		{"measured empty json", []string{"-o", "json"}, measured, "", measured, ""},
		{"group sort", []string{"--group-sort", "files", "--group-limit", "1", "-o", "json"}, setGroups(4, emptySetValue),
			`{"filter":{"storage_ids":["fs_d6jc2s8fctc5g3p2m7g0"],"under_path":""},"group_by":["set"],"group_limit":1,"group_sort":"files","include":["groups"]}`,
			setGroups(4, emptySetValue), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, stand := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/storage/work": {ok(standInWork)},
				"POST /api/v1/paths/query": {ok(tc.answer)},
			})

			got := runAgainst(t, server, append([]string{"find", "work:", "--group-by", "set"}, tc.args...)...)
			sameOutput(t, got, commandRun{stdout: tc.stdout, stderr: tc.stderr})
			if writes := stand.writes(); tc.sent != "" && (len(writes) != 1 || writes[0] != "POST /api/v1/paths/query "+tc.sent) {
				t.Errorf("sent %q, want the query %s", writes, tc.sent)
			}
		})
	}
}

// TestFindNoRowNote checks that a find or search that matches nothing
// says so in table and wide, and prints the header row alone in TSV and
// the answer in JSON, with no note.
func TestFindNoRowNote(t *testing.T) {
	const (
		none      = `{"items":[],"total":0,"next_cursor":null,"omitted_automatic_count":0,"groups":{}}`
		noneByKey = `{"items":[],"total":0,"next_cursor":null,"omitted_automatic_count":0,"groups":{"set":{"basis":"subtree","overlaps":false,"storages":[],"total_values":0,"values":[]}}}`
		note      = "note: no registered paths match\n"
	)
	for _, tc := range []struct {
		args           []string
		answer         string
		stdout, stderr string
	}{
		{[]string{"find", "work:", "--tag", "set=none"}, none, "", note},
		{[]string{"find", "work:", "--tag", "set=none", "-o", "wide"}, none, "", note},
		{[]string{"find", "work:", "--tag", "set=none", "--group-by", "set"}, noneByKey, "", note},
		{[]string{"search", "no-such-word-anywhere"}, none, "", note},
		{[]string{"find", "work:", "--tag", "set=none", "-o", "tsv"}, none, "storage_id\tpath\tkind\tfile_count\tsize_bytes\tobserved_at\tallocated_bytes\tlast_modified_at\tcoverage\tregistered_at\ttags\tdescription\tunsized_files\tunmeasured_entries\n", ""},
		{[]string{"find", "work:", "--tag", "set=none", "-o", "json"}, none, none, ""},
	} {
		server, _ := serveRoutes(t, map[string][]standInAnswer{
			"GET /api/v1/storage/work": {ok(standInWork)},
			"POST /api/v1/paths/query": {ok(tc.answer)},
		})
		sameOutput(t, runAgainst(t, server, tc.args...), commandRun{stdout: tc.stdout, stderr: tc.stderr})
	}
}

// TestFindSizeBoundsMatchPartlyMeasuredPath checks, through the local
// client, which size bounds and refresh statuses match a folder whose
// refresh read only part of it. It checks the server's answer, a rule of
// internal/pathquery and internal/sqlite that no test there holds in
// this form (sqlite's TestSizeFilterMatchesPartlyMeasuredPath holds the
// storage filter, not the query text find sends).
func TestFindSizeBoundsMatchPartlyMeasuredPath(t *testing.T) {
	root := testtemp.ResolvedDir(t)
	path := filepath.Join(root, "a")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second", "third"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	record := newTestRecord(t)
	record.must(t, "storage", "add", root, "--slug", "lab", "--no-refresh")
	record.must(t, "register", path, "--no-refresh")
	record.must(t, "refresh", path, "--max-entries", "2")

	for _, tc := range []struct {
		args []string
		want int64
	}{
		{[]string{"--min-file-size", "0", "--max-file-size", "8"}, 1},
		{[]string{"--min-size", "0", "--max-size", "1TiB"}, 1},
		{[]string{"--min-size", "0", "--refresh-status", "truncated"}, 1},
		{[]string{"--min-size", "0", "--refresh-status", "full"}, 0},
	} {
		stdout := record.must(t, append([]string{"find", path, "-o", "json"}, tc.args...)...)
		var result apiv1.PathQueryResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatal(err)
		}
		if result.Total != tc.want || int64(len(result.Items)) != tc.want {
			t.Errorf("%v: got %d matches, want %d: %s", tc.args, result.Total, tc.want, stdout)
		}
		for _, item := range result.Items {
			if item.Observation == nil || item.Observation.Coverage != apiv1.CoverageTruncated {
				t.Errorf("%v: want a truncated observation: %s", tc.args, stdout)
			}
		}
	}
}
