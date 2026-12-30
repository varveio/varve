// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathquery

import (
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/varveio/varve/internal/pathcond"
	"github.com/varveio/varve/internal/usage"
)

// goldenPath and fileGoldenPath are the tables of paths queries and of a
// usage report's queries, which the UI's tokenizer is checked against
// too (ui/src/record/query.test.ts).
const (
	goldenPath     = "../../api/v1/spec/api/filter-query.golden.json"
	fileGoldenPath = "../../api/v1/spec/api/usage-query.golden.json"
)

var update = flag.Bool("update", false, "rewrite the words, tokens and filters of the golden tables")

// golden is the table: the reserved words of a query, sorted, which the
// UI's list of them is checked against, and the queries. words is
// checked, and rewritten by -update.
type golden struct {
	Now   time.Time   `json:"now"`
	Words []string    `json:"words,omitempty"`
	Rows  []goldenRow `json:"rows"`
}

// goldenRow is a query and what it means. query, error and paths are
// written by hand; tokens and filter are checked, and rewritten by
// -update for review.
type goldenRow struct {
	Query  string         `json:"query"`
	Error  *goldenError   `json:"error,omitempty"`
	Tokens []goldenToken  `json:"tokens,omitempty"`
	Filter *goldenFilter  `json:"filter,omitempty"`
	Paths  []goldenPathOf `json:"paths,omitempty"`
}

type goldenError struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// goldenToken is an item of the query's top level, as the UI draws a
// chip of it: free text, a condition on a field, or a group.
type goldenToken struct {
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Kind    string `json:"kind"`
	Field   string `json:"field,omitempty"`
	Negated bool   `json:"negated,omitempty"`
}

// goldenFilter is how the server reads a query: what it lowers to, under
// the table's own names, which are not wire members.
type goldenFilter struct {
	Terms               []string                `json:"terms,omitempty"`
	EffectiveTags       map[string][]string     `json:"effective_tags,omitempty"`
	DirectTags          map[string][]string     `json:"direct_tags,omitempty"`
	MissingTags         []string                `json:"missing_tags,omitempty"`
	ObservationStatus   []string                `json:"observation_status,omitempty"`
	Automatic           *bool                   `json:"automatic,omitempty"`
	RegistrationMethods []string                `json:"registration_methods,omitempty"`
	ShownBytes          *goldenRange[int64]     `json:"shown_bytes,omitempty"`
	SizeBytes           *goldenRange[int64]     `json:"size_bytes,omitempty"`
	AllocatedBytes      *goldenRange[int64]     `json:"allocated_bytes,omitempty"`
	FileCount           *goldenRange[int64]     `json:"file_count,omitempty"`
	LastModifiedAt      *goldenRange[time.Time] `json:"last_modified_at,omitempty"`
	RegisteredAt        *goldenRange[time.Time] `json:"registered_at,omitempty"`
	ObservedAt          *goldenRange[time.Time] `json:"observed_at,omitempty"`
	Extensions          []string                `json:"extensions,omitempty"`
	MatchesNothing      bool                    `json:"matches_nothing,omitempty"`
	Condition           string                  `json:"condition,omitempty"`
}

// goldenRange is a range of a figure or a time: GTE <= value < LT, a nil
// bound open. Present asks for a value, as FIELD:* does, when both bounds
// are open.
type goldenRange[T any] struct {
	GTE     *T   `json:"gte,omitempty"`
	LT      *T   `json:"lt,omitempty"`
	Present bool `json:"present,omitempty"`
}

// rangeOf is a range in the table, nil when it is not given.
func rangeOf[T any](gte, lt *T, given bool) *goldenRange[T] {
	if !given {
		return nil
	}

	return &goldenRange[T]{GTE: gte, LT: lt, Present: gte == nil && lt == nil}
}

// goldenPathOf is a path a query's condition is checked for: its
// effective tags, the tags set on it, its attributes and, for a condition
// on a built-in field, its facts.
type goldenPathOf struct {
	Path       string            `json:"path"`
	Tags       map[string]string `json:"tags"`
	Direct     map[string]string `json:"direct,omitempty"`
	Attributes map[string]any    `json:"attributes"`
	Facts      *goldenFacts      `json:"facts,omitempty"`
	Matches    bool              `json:"matches"`
}

// goldenFacts are pathcond.PathFacts in the table: figures in bytes, times
// in RFC 3339 and the refresh state as the query names it.
type goldenFacts struct {
	ShownBytes     *int64     `json:"shown_bytes,omitempty"`
	SizeBytes      *int64     `json:"size_bytes,omitempty"`
	AllocatedBytes *int64     `json:"allocated_bytes,omitempty"`
	FileCount      *int64     `json:"file_count,omitempty"`
	ModifiedAt     *time.Time `json:"modified_at,omitempty"`
	RefreshedAt    *time.Time `json:"refreshed_at,omitempty"`
	RegisteredAt   time.Time  `json:"registered_at"`
	Refresh        string     `json:"refresh"`
	// RegistrationMethod is the path's, manual when it is not given.
	RegistrationMethod string `json:"registration_method,omitempty"`
}

func readGolden(t testing.TB, path string) golden {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var table golden
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatal(err)
	}

	return table
}

// TestQueryGolden checks each query of the shared table of paths
// queries: where it is refused, its top-level items, what it lowers to,
// and which paths it matches; and the table's reserved words.
func TestQueryGolden(t *testing.T) {
	checkGoldenTable(t, goldenPath, pathsTable)
}

// TestFileQueryGolden checks each query of the shared table of a usage
// report's queries: where it is refused, its top-level items and what it
// lowers to.
func TestFileQueryGolden(t *testing.T) {
	checkGoldenTable(t, fileGoldenPath, filesTable)
}

// checkGoldenTable checks each row of the golden table at path, of
// queries of the table in, or with -update rewrites its tokens and
// filters, and the words of the paths queries' table.
func checkGoldenTable(t *testing.T, path string, in table) {
	golden := readGolden(t, path)
	for index := range golden.Rows {
		row := &golden.Rows[index]
		t.Run(row.Query, func(t *testing.T) { checkGolden(t, golden.Now, row, in) })
	}
	// The words are of both tables, and listed once, with the paths queries.
	words := slices.Sorted(maps.Keys(builtins))
	if path == goldenPath && !*update && !slices.Equal(words, golden.Words) {
		t.Errorf("the reserved words are %q, the table has %q", words, golden.Words)
	}

	if *update {
		if path == goldenPath {
			golden.Words = words
		}
		data, err := json.MarshalIndent(golden, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// checkGolden checks one row of a table, or with -update rewrites its
// tokens and filter.
func checkGolden(t *testing.T, now time.Time, row *goldenRow, in table) {
	filter, query, err := readAs(row.Query, now, in)
	if row.Error != nil {
		var invalid *Error
		if !errors.As(err, &invalid) {
			t.Fatalf("got %v, want an *Error at %d..%d", err, row.Error.Start, row.Error.End)
		}
		if start, end := invalid.characters(row.Query); start != row.Error.Start || end != row.Error.End {
			t.Errorf("refused at %d..%d (%s), want %d..%d", start, end, invalid.message, row.Error.Start, row.Error.End)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}

	tokens := topTokens(t, row.Query, in)
	if *update {
		row.Tokens, row.Filter = tokens, filter
	} else {
		if !reflect.DeepEqual(tokens, row.Tokens) {
			t.Errorf("tokens %+v, want %+v", tokens, row.Tokens)
		}
		if !reflect.DeepEqual(filter, row.Filter) {
			got, _ := json.Marshal(filter)
			want, _ := json.Marshal(row.Filter)
			t.Errorf("filter\n got %s\nwant %s", got, want)
		}
	}

	for _, path := range row.Paths {
		if matched := holds(query, path); matched != path.Matches {
			t.Errorf("on %+v: matched %v", path, matched)
		}
	}
}

// readAs reads text as a query of the table in, into what the table
// shows of it; query is the paths query, which the table's paths are
// checked against.
func readAs(text string, now time.Time, in table) (filter *goldenFilter, query Query, err error) {
	if in == pathsTable {
		query, err = Parse(text, now)
		return lowered(query), query, err
	}

	files, err := ParseFiles(text, now)
	filter = &goldenFilter{
		EffectiveTags:  files.Tags,
		MissingTags:    files.Missing,
		ShownBytes:     rangeOf(files.Size.GTE, files.Size.LT, files.Size.Given),
		SizeBytes:      rangeOf(files.FileSize.GTE, files.FileSize.LT, files.FileSize.Given),
		AllocatedBytes: rangeOf(files.OnDisk.GTE, files.OnDisk.LT, files.OnDisk.Given),
		LastModifiedAt: rangeOf(files.Modified.GTE, files.Modified.LT, files.Modified.Given),
		Extensions:     files.Ext,
		MatchesNothing: files.MatchesNothing,
	}
	if files.Condition != nil {
		filter.Condition = printed(files.Condition)
	}

	return filter, Query{}, err
}

// topTokens are the items of the query's top level, their offsets in
// characters; a top level joined by OR is one group.
func topTokens(t *testing.T, text string, in table) []goldenToken {
	t.Helper()
	top, err := parse(text, in)
	if err != nil {
		t.Fatal(err)
	}
	if top.or {
		start, _ := span(top.items[0])
		_, end := span(top.items[len(top.items)-1])
		return []goldenToken{{Start: characters(text, start), End: characters(text, end), Kind: "group"}}
	}

	var tokens []goldenToken
	for _, item := range top.items {
		byteStart, byteEnd := span(item)
		start, end := characters(text, byteStart), characters(text, byteEnd)
		switch item := item.(type) {
		case *wordNode:
			tokens = append(tokens, goldenToken{Start: start, End: end, Kind: "word"})
		case *groupNode:
			tokens = append(tokens, goldenToken{Start: start, End: end, Kind: "group", Negated: item.negated})
		case *termNode:
			tokens = append(tokens, goldenToken{Start: start, End: end, Kind: "term", Field: reference(item, text[byteStart:byteEnd]), Negated: item.negated})
		}
	}

	return tokens
}

// characters is a byte offset of text counted in characters.
func characters(text string, offset int) int {
	return utf8.RuneCountInString(text[:offset])
}

// reference is how a term names its field: key, @key, a built-in word,
// "key" for a tag whose key is quoted, or direct: and a key.
func reference(term *termNode, raw string) string {
	if term.negated {
		raw = raw[1:]
	}
	direct := ""
	if term.kind == fieldDirectTag {
		direct, raw = "direct:", raw[len("direct:"):]
	}
	switch {
	case term.kind == fieldAttribute:
		return "@" + term.key
	case raw[0] == '"':
		return direct + `"` + term.key + `"`
	}

	return direct + term.key
}

func lowered(query Query) *goldenFilter {
	filter := &goldenFilter{
		Terms:          query.Terms,
		EffectiveTags:  query.Tags,
		DirectTags:     query.Direct,
		MissingTags:    query.Missing,
		ShownBytes:     rangeOf(query.Size.GTE, query.Size.LT, query.Size.Given),
		SizeBytes:      rangeOf(query.FileSize.GTE, query.FileSize.LT, query.FileSize.Given),
		AllocatedBytes: rangeOf(query.OnDisk.GTE, query.OnDisk.LT, query.OnDisk.Given),
		FileCount:      rangeOf(query.Files.GTE, query.Files.LT, query.Files.Given),
		LastModifiedAt: rangeOf(query.Modified.GTE, query.Modified.LT, query.Modified.Given),
		RegisteredAt:   rangeOf(query.Registered.GTE, query.Registered.LT, query.Registered.Given),
		ObservedAt:     rangeOf(query.Refreshed.GTE, query.Refreshed.LT, query.Refreshed.Given),
		MatchesNothing: query.MatchesNothing,
		Automatic:      query.Automatic,
	}
	for _, method := range query.RegistrationMethods {
		filter.RegistrationMethods = append(filter.RegistrationMethods, string(method))
	}
	for _, state := range query.Refresh {
		filter.ObservationStatus = append(filter.ObservationStatus, string(state))
	}
	if query.Condition != nil {
		filter.Condition = printed(query.Condition)
	}

	return filter
}

// holds evaluates the members a path of the table can be checked by:
// effective, direct and missing tags and the condition.
func holds(query Query, path goldenPathOf) bool {
	for key, values := range query.Tags {
		if !slices.Contains(values, path.Tags[key]) {
			return false
		}
	}
	for key, values := range query.Direct {
		if value, set := path.Direct[key]; !set || !slices.Contains(values, value) {
			return false
		}
	}
	for _, key := range query.Missing {
		if _, carried := path.Tags[key]; carried {
			return false
		}
	}
	if query.Condition == nil {
		return true
	}

	row := pathcond.ConditionRow{Path: path.Path, Tags: path.Tags, DirectTags: path.Direct, Attributes: path.Attributes}
	if facts := path.Facts; facts != nil {
		row.Facts = &pathcond.PathFacts{
			ShownBytes:         facts.ShownBytes,
			SizeBytes:          facts.SizeBytes,
			AllocatedBytes:     facts.AllocatedBytes,
			FileCount:          facts.FileCount,
			ModifiedAt:         facts.ModifiedAt,
			RefreshedAt:        facts.RefreshedAt,
			RegisteredAt:       facts.RegisteredAt,
			Refresh:            pathcond.ObservedState(facts.Refresh),
			RegistrationMethod: pathcond.RegisteredManually,
		}
		if facts.RegistrationMethod != "" {
			row.Facts.RegistrationMethod = pathcond.RegistrationMethod(facts.RegistrationMethod)
		}
	}

	return query.Condition.Matches(row)
}

// TestQueryInstantIsARequestTimestamp reads an instant in a query as a
// request's timestamp is read: every RFC 3339 date-time with at most nine
// fractional digits and a UTC year from 0001 to 9999, quoted or not, and
// nothing else, so that no instant is rounded or lost on the way in.
func TestQueryInstantIsARequestTimestamp(t *testing.T) {
	for at, valid := range map[string]bool{
		"2026-01-01T00:00:00.123456789Z":      true,
		"2026-01-01T00:00:00+01:00":           true,
		"2026-01-01T00:00:00.000000000+00:00": true,
		"2026-01-01T00:00:00.5Z":              true,
		"2026-01-01T00:00:00.123-05:30":       true,
		"2026-01-01T00:00:00Z":                true,
		"2026-01-01t00:00:00.5z":              true,
		"0001-01-01T00:00:00Z":                true,
		"0000-12-31T23:59:59Z":                false,
		"0000-12-31":                          false,
		"9999-12-31T23:59:59.999999999Z":      true,
		"2026-01-01T00:00:00.1234567899Z":     false,
		"2026-01-01T00:00:00,5Z":              false,
		"2026-01-01T00:00:00":                 false,
		"2026-01-01 00:00:00Z":                false,
		"2026-01-01T0:00:00Z":                 false,
		"2026-01-01T00:00:00+24:60":           false,
		"2016-12-31T23:59:60Z":                false,
		"9999-12-31T23:59:59-01:00":           false,
		"0001-01-01T00:00:00+01:00":           false,
	} {
		_, err := Parse("registered:>="+QuoteValue(at), time.Now())
		var invalid *Error
		if (valid && err != nil) || (!valid && !errors.As(err, &invalid)) {
			t.Errorf("registered:>=%q = %v, want valid %t", at, err, valid)
		}
	}
}

// TestOtherDialectsPointToTheSyntax refuses the forms other query
// languages give a field's values or a negation with the form to write
// instead, over the whole of what is to be rewritten.
func TestOtherDialectsPointToTheSyntax(t *testing.T) {
	for _, test := range []struct{ query, message string }{
		{"env:(prod OR dev)", "a field's values are joined by commas, not put in parentheses: write env:prod,dev"},
		{"-env:(prod, dev)", "a field's values are joined by commas, not put in parentheses: write -env:prod,dev"},
		{"env IN (prod, dev)", "a field's values follow a colon, joined by commas: write env:prod,dev"},
		{"NOT env:prod", `to leave a condition out, write - before it: -env:prod; quote the word, as "NOT", to search for it`},
		{"a not (b OR c)", `to leave a condition out, write - before it: -(b OR c); quote the word, as "not", to search for it`},
		{"@nextflow.cpu-hours:[100 TO 500]", "a range is LOW..HIGH, both ends included: write @nextflow.cpu-hours:100..500"},
		{"size:[100GiB TO 1TiB]", "a range is LOW..HIGH, both ends included: write size:100GiB..1TiB"},
		{"-@n:{1 TO 5}", "a range is LOW..HIGH, both ends included: write -(@n:>1 @n:<5)"},
		{"@n:[1 TO *]", "a range is LOW..HIGH, both ends included: write @n:>=1"},
		// Parentheses that hold more than values, and a NOT before nothing, get no rewriting.
		{"env:(a (b))", "a value is missing"},
		{"NOT", `write OR and AND in capitals, and - before a condition to leave it out; quote the word, as "NOT", to search for it`},
	} {
		_, err := Parse(test.query, time.Now())
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.message != test.message {
			t.Errorf("%q: got %v, want %q", test.query, err, test.message)
		}
	}
	// Words before parentheses of terms are a query of their own.
	if _, err := Parse("env in (a:b OR c:d)", time.Now()); err != nil {
		t.Errorf("env in (a:b OR c:d): %v", err)
	}
}

// FuzzParse reads any UTF-8 text as a paths query and as a usage
// report's without panicking: a query it reads prints and is checked
// without panicking, and one it refuses is refused by an *Error at a span
// of the text, on rune boundaries with start before end, or at no
// position (-1).
func FuzzParse(f *testing.F) {
	for _, path := range []string{goldenPath, fileGoldenPath} {
		for _, row := range readGolden(f, path).Rows {
			f.Add(row.Query)
		}
	}
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, text string) {
		// A query arrives as JSON text, which is always UTF-8.
		if !utf8.ValidString(text) {
			t.Skip()
		}
		query, err := Parse(text, now)
		if err == nil && query.Condition != nil {
			_ = printed(query.Condition)
			query.Condition.Matches(pathcond.ConditionRow{})
		}
		checkRefusal(t, text, err)

		files, err := ParseFiles(text, now)
		if err == nil && files.Condition != nil {
			_ = printed(files.Condition)
			files.Condition.MatchesFile(usage.FileRow{})
		}
		checkRefusal(t, text, err)
	})
}

// checkRefusal checks that err, a refusal of text or nil, is an *Error at
// a span of the text, on rune boundaries with start before end, or at no
// position (-1).
func checkRefusal(t *testing.T, text string, err error) {
	t.Helper()
	if err == nil {
		return
	}
	var invalid *Error
	if !errors.As(err, &invalid) {
		t.Fatalf("%q: %T %v, want an *Error", text, err, err)
	}
	if invalid.start == -1 && invalid.end == -1 {
		return
	}
	start, end := invalid.start, invalid.end
	if start < 0 || start > end || end > len(text) || !runeBoundary(text, start) || !runeBoundary(text, end) {
		t.Fatalf("%q: refused at %d..%d (%s)", text, start, end, invalid.message)
	}
}

// runeBoundary says whether at is where a rune of text starts or text ends.
func runeBoundary(text string, at int) bool {
	return at == len(text) || utf8.RuneStart(text[at])
}

// TestBuiltinWordPointsToTheTag refuses a word as the value of a
// built-in figure, time or state, which takes none but refresh's, with
// the term for the tag of the same name, over the whole term.
func TestBuiltinWordPointsToTheTag(t *testing.T) {
	for query, want := range map[string]string{
		"size:large":         `size is a built-in field; for a tag named size, write "size":large`,
		"-files:many":        `files is a built-in field; for a tag named files, write -"files":many`,
		"modified:>recent":   `modified is a built-in field; for a tag named modified, write "modified":>recent`,
		"refresh:partial":    `refresh: takes never, absent, truncated or full; for a tag named refresh, write "refresh":partial`,
		"size:10XB":          "a size is a number and a unit, as 10GiB, 500M or 1.5TB",
		`size:"large"`:       "a size is a number and a unit, as 10GiB, 500M or 1.5TB",
		"modified:yesterday": `modified is a built-in field; for a tag named modified, write "modified":yesterday`,
	} {
		_, err := Parse(query, time.Now())
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("%s: got %v, want %q", query, err, want)
		}
	}
}

// TestRefreshedPointsToRefreshForAStateOnly refuses refreshed: with a
// refresh state's word, pointing to refresh:, but not a wildcard that
// starts with one, which is no state.
func TestRefreshedPointsToRefreshForAStateOnly(t *testing.T) {
	for query, want := range map[string]string{
		"refreshed:full":  "refreshed: takes a time; write refresh:full",
		"refreshed:full*": "a time takes no wildcard",
	} {
		_, err := Parse(query, time.Now())
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("%s: got %v, want %q", query, err, want)
		}
	}
}

// TestEveryWordIsReadOrRefusedInEachTable reads each reserved word as a
// field of a paths query and of a usage report's: in each it is read, or
// refused at its head with a sentence that names it. The table below
// lists every word, so one added for one table is decided for the other.
func TestEveryWordIsReadOrRefusedInEachTable(t *testing.T) {
	// reads says whether a paths query and a usage report's read a word.
	reads := map[string][2]bool{
		"path": {true, false}, "size": {true, true}, "file_size": {true, true}, "on_disk": {true, true},
		"files": {true, false}, "modified": {true, true}, "registered": {true, false}, "refreshed": {true, false},
		"refresh": {true, false}, "automatic": {true, false}, "registration_method": {true, false}, "ext": {false, true},
		"direct": {}, "cost": {}, "is": {}, "has": {},
		"shown_bytes": {}, "size_bytes": {}, "allocated_bytes": {}, "file_count": {}, "last_modified_at": {},
		"registered_at": {}, "observed_at": {}, "file-size": {}, "on-disk": {},
	}
	for word := range builtins {
		if _, listed := reads[word]; !listed {
			t.Errorf("%s is not in the table", word)
		}
	}
	for word, read := range reads {
		for in, name := range []string{"a paths query", "a usage report's query"} {
			_, err := lower(word+":*", time.Now(), table(in))
			var invalid *Error
			refused := errors.As(err, &invalid) && invalid.start == 0 && invalid.end == len(word)+1
			switch {
			case refused == read[in]:
				t.Errorf("%s in %s: read %t, got %v", word, name, read[in], err)
			case refused && !strings.Contains(invalid.message, word):
				t.Errorf("%s in %s: refused with %q, which does not name it", word, name, invalid.message)
			}
		}
	}
}

// TestFileQueryRefusesWhatAFileHasNot refuses in a usage report's query
// the fields of a registered path, and free text, saying where each is
// read.
func TestFileQueryRefusesWhatAFileHasNot(t *testing.T) {
	for query, want := range map[string]string{
		"sigma":              "free text is not read for files; write a condition, as ext:bam",
		"-tmp":               "free text is not read for files; write a condition, as ext:bam",
		"path:runs/*":        "path: is not read for files; the request's path says where to look",
		"files:>10":          "files: counts a path's files; each row here is one file",
		"registered:>now-1d": "registered: is of a registered path, not of a file; it is read in a paths query",
		"direct:owner:ana":   "direct: is of a registered path; for a file write KEY:…, the tag that applies to it",
		`direct:"ext":bam`:   "direct: is of a registered path; for a file write KEY:…, the tag that applies to it",
		"@task.exit-code:1":  "an attribute is set on a registered path; a file has none",
		"ext:>b":             "ext takes text or a pattern, not a comparison",
		// A response's name points to a word the query reads, and a hint
		// offers no free text.
		"file_count:>10":     "file_count is the response's name for files; files: counts a path's files; each row here is one file",
		"registered_at:<now": "registered_at is the response's name for registered; registered: is of a registered path, not of a file; it is read in a paths query",
		"observed_at:*":      "observed_at is the response's name for refreshed; refreshed: is of a registered path, not of a file; it is read in a paths query",
		"size_bytes:>1":      "size_bytes is the response's name; in a query write file_size",
		"Ext:bam":            "keys are lower-case: write ext:bam",
		// A hint offers no term a file's query refuses: it gives that
		// term's refusal instead.
		"PATH:x":           "path: is not read for files; the request's path says where to look",
		"-FILES:>10":       "files: counts a path's files; each row here is one file",
		"Registered:*":     "registered: is of a registered path, not of a file; it is read in a paths query",
		"Direct:owner:ana": "direct: is of a registered path; for a file write KEY:…, the tag that applies to it",
		"@Task:1":          "an attribute is set on a registered path; a file has none",
		"direct:ana":       `direct: is of a registered path; for a file write KEY:…, the tag that applies to it; quote it, as "direct":…, for the tag`,
		"path IN (a, b)":   "path: is not read for files; the request's path says where to look",
		"files IN (1, 2)":  "files: counts a path's files; each row here is one file",
		"NOT path:x":       "path: is not read for files; the request's path says where to look",
		// Nor one it refuses on its value; a capital is still named.
		"Ext:>b":       "keys are lower-case, as ext:; ext takes text or a pattern, not a comparison",
		"NOT ext:>b":   "ext takes text or a pattern, not a comparison",
		"Modified:abc": `keys are lower-case, as modified:; modified is a built-in field; for a tag named modified, write "modified":abc`,
		// ext:a,>b is read: >b is the text of an extension.
		"ext IN (a, >b)":      "a field's values follow a colon, joined by commas: write ext:a,>b",
		"Size:1..":            "keys are lower-case, as size:; a value is missing",
		"ext:bam or ext:cram": "write OR and AND in capitals, and - before a condition to leave it out",
		"NOT ext:bam":         "to leave a condition out, write - before it: -ext:bam",
		"owner IN (ana, bo)":  "a field's values follow a colon, joined by commas: write owner:ana,bo",
	} {
		_, err := ParseFiles(query, time.Now())
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("%s: got %v, want %q", query, err, want)
		}
	}
	_, err := Parse("ext:bam", time.Now())
	if want := `ext: is a file's extension, read in a usage report's query; quote it, as "ext":…, for the tag`; err == nil || err.Error() != want {
		t.Errorf("ext:bam in a paths query: got %v, want %q", err, want)
	}
}

// A pattern in an automatic or registration_method term is refused with
// the values that match every registration, not by leaving the term out,
// which leaves the automatic registrations out.
func TestAutomaticTermsRefuseAPattern(t *testing.T) {
	for query, want := range map[string]string{
		"automatic:*":           "automatic: takes true or false; for either, automatic:true,false",
		"registration_method:*": "registration_method: takes a method, as manual, object_count or parent; for any of them, list them, as registration_method:manual,object_count,parent",
	} {
		_, err := Parse(query, time.Now())
		var invalid *Error
		if !errors.As(err, &invalid) || invalid.message != want {
			t.Errorf("%s: got %v, want %q", query, err, want)
		}
	}
	for _, query := range []string{"automatic:true,false", "registration_method:manual,object_count,parent"} {
		if _, err := Parse(query, time.Now()); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
}
