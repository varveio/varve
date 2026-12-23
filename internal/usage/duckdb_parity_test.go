// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/view"
)

// parityRun is one input to compare: Parquet files and the meaning that applies.
type parityRun struct {
	glob          string
	run           Run
	registrations []Registration

	// entries is set for a Filesystem's listing, whose objects are its file
	// entries and whose binary keys DuckDB shows as escaped text.
	entries bool
}

// parityCase is one view of a run. where is the SQL form of filter.
type parityCase struct {
	name   string
	scope  string
	filter Filter
	where  string
}

// commentQueries reads every "DuckDB name:" block from this package's source, so
// the test runs the very SQL a reader sees beside the Go.
func commentQueries(t *testing.T) map[string]string {
	t.Helper()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	header := regexp.MustCompile(`^// DuckDB ([a-z_]+)[:,]`)
	queries := map[string]string{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}

		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}

		var name string
		var lines []string
		for _, line := range strings.Split(string(text), "\n") {
			if match := header.FindStringSubmatch(line); match != nil {
				name, lines = match[1], nil
				continue
			}
			if name == "" {
				continue
			}

			switch {
			case strings.HasPrefix(line, "//\t"):
				lines = append(lines, strings.TrimPrefix(line, "//\t"))
			case line == "//" && len(lines) == 0:
			default:
				queries[name] = strings.Join(lines, "\n")
				name = ""
			}
		}
	}

	return queries
}

func quoted(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// sqlSession writes the setup every query needs: the package comment's view, plus
// the record's registrations and tags as tables.
func sqlSession(t *testing.T, input parityRun, view parityCase) string {
	t.Helper()

	directory := t.TempDir()
	registrations := writeCSV(t, filepath.Join(directory, "registrations.csv"), [][]string{{"path", "registered"}}, func(add func(...string)) {
		// A second column keeps the root's empty path from being a blank line.
		for _, registration := range input.registrations {
			for _, path := range sqlPaths(input, registration.Path) {
				add(path, "true")
			}
		}
	})
	assignments := writeCSV(t, filepath.Join(directory, "assignments.csv"), [][]string{{"path", "key", "value"}}, func(add func(...string)) {
		for _, registration := range input.registrations {
			for key, value := range registration.Tags {
				for _, path := range sqlPaths(input, registration.Path) {
					add(path, key, value)
				}
			}
		}
	})

	reference := strconv.FormatInt(input.run.PublishedAt.UnixMicro(), 10)
	where := "starts_with(key, " + quoted(view.scope) + ")"
	if view.where != "" {
		where += " AND " + view.where
	}
	key, size, class, kind := "key", "size", "storage_class", "NULL::VARCHAR"
	if input.entries {
		// A Filesystem entry's size is its space on disk (allocated bytes), and
		// swath's listing names a FIFO, a socket and a device "other".
		key, size, class = "key::VARCHAR", "allocated_bytes", "NULL::VARCHAR"
		kind = "CASE WHEN kind IN ('fifo', 'socket', 'char_device', 'block_device') THEN 'other' ELSE kind END"
		where += " AND kind = 'file'"
	}

	return fmt.Sprintf(`
SET TimeZone = 'UTC';
CREATE TEMP TABLE registrations AS SELECT coalesce(path, '') AS path FROM read_csv(%[1]s, header = true, all_varchar = true, nullstr = '<null>');
CREATE TEMP TABLE assignments AS SELECT coalesce(path, '') AS path, key, value FROM read_csv(%[2]s, header = true, all_varchar = true, nullstr = '<null>');
CREATE VIEW keyed AS
SELECT %[7]s AS key, %[10]s AS size, last_modified, %[8]s AS storage_class, %[9]s AS kind
FROM read_parquet(%[5]s, union_by_name = true);
CREATE VIEW scanned AS
SELECT
  key,
  size,
  last_modified,
  storage_class,
  kind,
  substr(key, length(%[3]s) + 1) AS rest,
  regexp_extract(key, '[^/]*$') AS leaf,
  CASE
    WHEN epoch_us(last_modified) > %[4]s THEN -1
    ELSE (%[4]s - epoch_us(last_modified)) // 86400000000
  END AS age_days
FROM keyed;
CREATE VIEW objects AS SELECT * FROM scanned WHERE %[6]s;
CREATE VIEW entries AS SELECT * FROM scanned WHERE starts_with(key, %[3]s) AND key <> %[3]s;
`, quoted(registrations), quoted(assignments), quoted(view.scope), reference, quoted(input.glob), where, key, class, kind, size)
}

// sqlPaths is a registered path in the Bucket ancestry the SQL uses: itself,
// and for a Filesystem's component path also its directory "p/", so the
// queries govern the entry p and everything under p/, never pq/.
func sqlPaths(input parityRun, path string) []string {
	if !input.entries || path == "" {
		return []string{path}
	}

	return []string{path, path + "/"}
}

// componentGroups merges SQL owner labels "p" and "p/" into the component
// path p, as a Filesystem's registered path names both.
func componentGroups(groups map[string]Measure) map[string]Measure {
	merged := make(map[string]Measure, len(groups))
	for label, measure := range groups {
		if label != "<none>" {
			label = strings.TrimSuffix(label, "/")
		}
		total := merged[label]
		total.merge(measure)
		merged[label] = total
	}

	return merged
}

func writeCSV(t *testing.T, path string, header [][]string, rows func(add func(...string))) string {
	t.Helper()

	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	_ = writer.WriteAll(header)
	rows(func(values ...string) {
		_ = writer.Write(values)
	})
	writer.Flush()

	if err := os.WriteFile(path, buffer.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

type sqlRow map[string]any

func runSQL(t *testing.T, session, query string) []sqlRow {
	t.Helper()

	command := exec.Command("duckdb", "-json", ":memory:", "-c", session+"\n"+query)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("duckdb: %v\n%s\nquery:\n%s", err, output, query)
	}

	text := strings.TrimSpace(string(output))
	if text == "" {
		return nil
	}

	var rows []sqlRow
	if err := json.Unmarshal([]byte(text), &rows); err != nil {
		t.Fatalf("duckdb output: %v\n%s", err, text)
	}

	return rows
}

func number(t *testing.T, value any) int64 {
	t.Helper()

	switch typed := value.(type) {
	case nil:
		return 0
	case float64:
		return int64(typed)
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 64)
		if err != nil {
			t.Fatalf("number %q: %v", typed, err)
		}
		return parsed
	}
	t.Fatalf("unexpected number %T", value)

	return 0
}

func label(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case float64:
		return strconv.FormatInt(int64(typed), 10)
	}

	return fmt.Sprint(value)
}

func sqlGroups(t *testing.T, rows []sqlRow) map[string]Measure {
	t.Helper()

	groups := make(map[string]Measure, len(rows))
	for _, row := range rows {
		groups[label(row["label"])] = Measure{Objects: number(t, row["objects"]), Bytes: number(t, row["bytes"])}
	}

	return groups
}

func goGroups(groups []Group) map[string]Measure {
	result := make(map[string]Measure, len(groups))
	for _, group := range groups {
		if group.Objects > 0 {
			result[group.Label] = group.Measure
		}
	}

	return result
}

func compareGroupMaps(t *testing.T, name string, got, want map[string]Measure) {
	t.Helper()

	for key, measure := range want {
		if got[key] != measure {
			t.Errorf("%s[%q]: Go %+v, SQL %+v", name, key, got[key], measure)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%s: Go has %d groups, SQL has %d", name, len(got), len(want))
	}
}

// leaders ranks SQL groups the way Go does and keeps the first limit.
func leaders(want map[string]Measure, limit int) []Group {
	ranked := make([]Group, 0, len(want))
	for label, measure := range want {
		ranked = append(ranked, Group{Label: label, Measure: measure})
	}
	slices.SortFunc(ranked, func(left, right Group) int {
		return compareGroups(left, right, RankByBytes)
	})

	return ranked[:min(limit, len(ranked))]
}

// compareTop checks that a capped Go list is exactly the SQL result's leaders and
// that other holds everything else.
func compareTop(t *testing.T, name string, top []Group, other Measure, distinct, limit int, want map[string]Measure) {
	t.Helper()

	if distinct != len(want) {
		t.Errorf("%s: Go has %d distinct, SQL has %d", name, distinct, len(want))
	}
	expected := leaders(want, limit)
	if !slices.Equal(top, expected) {
		t.Errorf("%s: Go leaders %+v, SQL %+v", name, top, expected)
	}

	var rest Measure
	for label, measure := range want {
		if !slices.ContainsFunc(expected, func(group Group) bool { return group.Label == label }) {
			rest.merge(measure)
		}
	}
	if other != rest {
		t.Errorf("%s: Go other %+v, SQL %+v", name, other, rest)
	}
}

func compareResult(t *testing.T, input parityRun, view parityCase, queries map[string]string) {
	t.Helper()

	result, err := Compute(context.Background(), input.run, Request{
		Parts:         AllParts,
		Scope:         view.scope,
		TopChildren:   1 << 30,
		Registrations: input.registrations,
		Components:    input.entries,
		Filter:        view.filter,
		Resolution:    ResolutionMonth,
	})
	if err != nil {
		t.Fatal(err)
	}
	if input.entries {
		result = duckResult(result)
	}

	session := sqlSession(t, input, view)
	query := func(name string) []sqlRow {
		t.Helper()

		text, ok := queries[name]
		if !ok {
			t.Fatalf("no DuckDB comment named %s", name)
		}

		return runSQL(t, session, text)
	}

	compareGroupMaps(t, "sizes", goGroups(result.Sizes), sqlGroups(t, query("sizes")))
	compareGroupMaps(t, "ages", goGroups(result.Ages), sqlGroups(t, query("ages")))
	compareGroupMaps(t, "classes", goGroups(classGroups(result.Classes)), sqlGroups(t, query("classes")))
	compareTimeline(t, result, sqlGroups(t, query("timeline")))
	compareTop(t, "types", result.Types.Top, result.Types.Other, result.Types.Distinct, rollupRows, sqlGroups(t, query("types")))
	compareDirectAndChildren(t, result, query("direct"), query("children"))
	compareLargest(t, result, query("largest"))
	compareInspection(t, result, query("quiet"))
	own := sqlGroups(t, query("own"))
	if input.entries {
		own = componentGroups(own)
	}
	compareOwn(t, result, own)
	compareApproximate(t, result, query("median"), query("top_percent"))

	for _, breakdown := range result.Tags {
		text := strings.ReplaceAll(queries["tags"], "$tag_key", quoted(breakdown.Key))
		compareTag(t, breakdown, sqlGroups(t, runSQL(t, session, text)))
	}
	if input.entries {
		compareGroupMaps(t, "kinds", goGroups(result.Kinds), sqlGroups(t, query("kinds")))
	}
}

// duckText is how DuckDB shows bytes as text: printable ASCII as itself, and
// any other byte, a backslash included, as \xNN.
func duckText(value string) string {
	var text strings.Builder
	for index := range len(value) {
		character := value[index]
		if character >= 0x20 && character < 0x7f && character != '\\' {
			text.WriteByte(character)
			continue
		}
		fmt.Fprintf(&text, "\\x%02X", character)
	}

	return text.String()
}

// duckResult rewrites a Filesystem result's keys and labels as DuckDB shows a
// binary key, so they compare with its rows.
func duckResult(result Result) Result {
	result.Scope = duckText(result.Scope)
	for index := range result.Children {
		result.Children[index].Label = duckText(result.Children[index].Label)
	}
	for index := range result.Largest {
		result.Largest[index].Key = duckText(result.Largest[index].Key)
	}
	for index := range result.Inspection.NoRecentWrites {
		result.Inspection.NoRecentWrites[index].Label = duckText(result.Inspection.NoRecentWrites[index].Label)
	}
	for index := range result.Types.Top {
		result.Types.Top[index].Label = duckText(result.Types.Top[index].Label)
	}

	return result
}

// compareTimeline compares a month timeline's bins that hold objects with the
// SQL's months; every fixture date is recent enough that Older holds none.
func compareTimeline(t *testing.T, result Result, want map[string]Measure) {
	t.Helper()

	if result.Timeline.Older != (Measure{}) {
		t.Errorf("timeline older = %+v", result.Timeline.Older)
	}

	got := make(map[string]Measure, len(result.Timeline.Bins))
	for _, bin := range result.Timeline.Bins {
		if bin.Objects > 0 {
			got[bin.Start.Format(time.DateTime)] = bin.Measure
		}
	}
	compareGroupMaps(t, "timeline", got, want)
}

func compareDirectAndChildren(t *testing.T, result Result, direct, children []sqlRow) {
	t.Helper()

	want := Measure{Objects: number(t, direct[0]["objects"]), Bytes: number(t, direct[0]["bytes"])}
	if result.Direct != want {
		t.Errorf("direct: Go %+v, SQL %+v", result.Direct, want)
	}

	compareGroupMaps(t, "children", goGroups(folderGroups(result.Children)), sqlGroups(t, children))

	newest := make(map[string]string, len(children))
	for _, row := range children {
		newest[label(row["label"])] = label(row["newest"])
	}
	for _, child := range result.Children {
		want, err := time.Parse("2006-01-02 15:04:05.999999Z07", strings.TrimSuffix(newest[child.Label], "+00"))
		if err != nil {
			want, err = time.Parse("2006-01-02 15:04:05.999999", strings.TrimSuffix(newest[child.Label], "+00"))
		}
		if err == nil && (child.Newest == nil || !want.Equal(*child.Newest)) {
			t.Errorf("newest[%q]: Go %v, SQL %v", child.Label, child.Newest, want)
		}
	}
}

func compareLargest(t *testing.T, result Result, rows []sqlRow) {
	t.Helper()

	if len(rows) != len(result.Largest) {
		t.Errorf("largest: Go %d, SQL %d", len(result.Largest), len(rows))
		return
	}
	for index, row := range rows {
		if result.Largest[index].Key != label(row["label"]) || result.Largest[index].Size != number(t, row["bytes"]) {
			t.Errorf("largest[%d]: Go %+v, SQL %v", index, result.Largest[index], row)
		}
	}
}

func compareInspection(t *testing.T, result Result, rows []sqlRow) {
	t.Helper()

	got := result.Inspection.NoRecentWrites
	if len(got) != len(rows) {
		t.Errorf("quiet: Go %d, SQL %d", len(got), len(rows))
		return
	}
	for index, row := range rows {
		if got[index].Label != result.Scope+label(row["label"]) || got[index].Bytes != number(t, row["bytes"]) {
			t.Errorf("quiet[%d]: Go %+v, SQL %v", index, got[index].Group, row)
		}
	}
}

func compareOwn(t *testing.T, result Result, want map[string]Measure) {
	t.Helper()

	if none := want["<none>"]; result.Unregistered != none {
		t.Errorf("unregistered: Go %+v, SQL %+v", result.Unregistered, none)
	}
	delete(want, "<none>")

	expected := leaders(want, registeredRows)
	if len(result.Registered) != len(expected) {
		t.Errorf("own: Go has %d rows, SQL %d", len(result.Registered), len(expected))
		return
	}
	for index, group := range expected {
		if row := result.Registered[index]; row.Path != group.Label || row.Own != group.Measure {
			t.Errorf("own[%d]: Go %q %+v, SQL %+v", index, row.Path, row.Own, group)
		}
	}
}

func compareTag(t *testing.T, breakdown TagBreakdown, want map[string]Measure) {
	t.Helper()

	if none := want[""]; breakdown.None != none {
		t.Errorf("tag %s no value: Go %+v, SQL %+v", breakdown.Key, breakdown.None, none)
	}
	delete(want, "")
	compareTop(t, "tag "+breakdown.Key, tagGroups(breakdown.Values), breakdown.Other, breakdown.Distinct, tagValueRows, want)
}

func tagGroups(values []TagValue) []Group {
	groups := make([]Group, len(values))
	for index, value := range values {
		groups[index] = value.Group
	}

	return groups
}

// compareApproximate allows the histogram's stated error on the two numbers that
// DuckDB computes exactly and Go does not.
func compareApproximate(t *testing.T, result Result, median, topPercent []sqlRow) {
	t.Helper()

	if result.Total.Objects == 0 {
		return
	}

	const allowed = 0.05
	exactMedian := float64(number(t, median[0]["median_size"]))
	if math.Abs(float64(result.MedianSize)-exactMedian) > exactMedian*allowed+1 {
		t.Errorf("median: Go %d, SQL %.0f", result.MedianSize, exactMedian)
	}

	exactTop := float64(number(t, topPercent[0]["top_percent_bytes"]))
	if math.Abs(float64(result.TopPercentBytes)-exactTop) > exactTop*allowed+1 {
		t.Errorf("top percent: Go %d, SQL %.0f", result.TopPercentBytes, exactTop)
	}
}

func parityFixture(t *testing.T) parityRun {
	t.Helper()

	day := 24 * time.Hour
	var first, second []testRow
	for index := range 400 {
		size := int64(index * index * 37)
		name := fmt.Sprintf("logs/app-%02d/part-%05d.log", index%7, index)
		first = append(first, row(name, size, time.Duration(index)*day, "STANDARD"))
	}
	for index := range 60 {
		name := fmt.Sprintf("runs/run-%d/deadbeef%04d.tsv.zst", index%5, index)
		second = append(second, row(name, 2<<20+int64(index%3), time.Duration(index*9)*day, ""))
	}
	second = append(second,
		row("runs/", 0, day, ""),
		row("flat/one.bin", 70<<20, 45*day, "GLACIER"),
		row("top.txt", 12, -day, ""),
	)
	missing := int64(5)
	second = append(second, testRow{Key: "undated/x", Size: &missing})
	slices.SortFunc(first, func(left, right testRow) int { return strings.Compare(left.Key, right.Key) })
	slices.SortFunc(second, func(left, right testRow) int { return strings.Compare(left.Key, right.Key) })

	run := writeRun(t, first, second)
	directory := t.TempDir()
	writeParquet(t, filepath.Join(directory, "data"), first, second)

	return parityRun{
		glob: filepath.Join(directory, "data", "*.parquet"),
		run:  run,
		registrations: []Registration{
			{Path: "", Tags: map[string]string{"project": "demo"}},
			{Path: "logs/", Description: "Logs", Tags: map[string]string{"kind": "log"}},
			{Path: "logs/app-01/", Tags: map[string]string{"kind": "special", "team": "a"}},
			{Path: "runs/run-2/", Description: "Second", Tags: map[string]string{"team": "b"}},
			{Path: "top.txt", Tags: map[string]string{"kind": "exact"}},
		},
	}
}

// writeParquet writes each part's rows as a Parquet file in directory through
// the duckdb command-line tool, so that the SQL reads the rows Compute counts
// without varve writing Parquet itself.
func writeParquet(t *testing.T, directory string, parts ...[]testRow) {
	t.Helper()

	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	for index, rows := range parts {
		input := writeCSV(t, filepath.Join(t.TempDir(), "rows.csv"), [][]string{{"key", "size", "last_modified", "storage_class"}}, func(add func(...string)) {
			for _, item := range rows {
				add(item.Key, optionalText(item.Size), optionalText(item.LastModified), optionalString(item.StorageClass))
			}
		})
		output := filepath.Join(directory, fmt.Sprintf("part-%05d.parquet", index))
		runSQL(t, "", fmt.Sprintf(`
COPY (
  SELECT
    key,
    size::BIGINT AS size,
    make_timestamp(last_modified::BIGINT) AS last_modified,
    storage_class
  FROM read_csv(%s, header = true, all_varchar = true, nullstr = '<null>')
) TO %s (FORMAT parquet);
`, quoted(input), quoted(output)))
	}
}

func optionalText(value *int64) string {
	if value == nil {
		return "<null>"
	}

	return strconv.FormatInt(*value, 10)
}

func optionalString(value *string) string {
	if value == nil {
		return "<null>"
	}

	return *value
}

func parityCases() []parityCase {
	return []parityCase{
		{name: "everything"},
		{name: "scope", scope: "logs/"},
		{name: "size", filter: Filter{FileSize: &Range[int64]{GTE: pointer(int64(1 << 20)), LT: pointer(int64(64 << 20))}}, where: "size >= 1048576 AND size < 67108864"},
		{name: "modified", filter: modifiedFilter(30, 10), where: modifiedWhere(30, 10)},
		{name: "type", filter: Filter{Types: []string{"log"}}, where: `lower(regexp_extract(leaf, '\.([A-Za-z0-9]{1,8})(\.(gz|zst|bz2|xz|snappy))?$', 1)) = 'log'`},
	}
}

// modifiedFilter keeps objects modified from fromDays up to beforeDays days before
// the run, and modifiedWhere is the same range in SQL.
func modifiedFilter(fromDays, beforeDays int) Filter {
	return Filter{Modified: &Range[time.Time]{
		GTE: pointer(published.AddDate(0, 0, -fromDays)),
		LT:  pointer(published.AddDate(0, 0, -beforeDays)),
	}}
}

func modifiedWhere(fromDays, beforeDays int) string {
	from := published.AddDate(0, 0, -fromDays).UnixMicro()
	before := published.AddDate(0, 0, -beforeDays).UnixMicro()

	return fmt.Sprintf("age_days >= 0 AND epoch_us(last_modified) >= %d AND epoch_us(last_modified) < %d", from, before)
}

// TestDuckDBParity proves the SQL in this package's comments and the Go agree. It
// needs the duckdb command-line tool, which is a developer aid and not a dependency
// of Varve, and it skips without it.
//
// To check a real run as well, set VARVE_USAGE_PARITY_RUN to a run directory,
// and optionally VARVE_USAGE_PARITY_RECORD to a JSON array of registrations and
// VARVE_USAGE_PARITY_SCOPE to a prefix.
func TestDuckDBParity(t *testing.T) {
	if _, err := exec.LookPath("duckdb"); err != nil {
		t.Skip("duckdb is not installed")
	}

	queries := commentQueries(t)

	input := parityFixture(t)
	for _, view := range parityCases() {
		t.Run(view.name, func(t *testing.T) {
			compareResult(t, input, view, queries)
		})
	}
	t.Run("tag", func(t *testing.T) {
		view := parityCase{
			filter: Filter{Tags: []TagFilter{{Key: "kind", Value: "log"}}},
			where:  "starts_with(key, 'logs/') AND NOT starts_with(key, 'logs/app-01/')",
		}
		compareResult(t, input, view, queries)
	})

	t.Run("filesystem", func(t *testing.T) {
		input := openRealRun(t, filepath.Join("..", "swathtest", "testdata", "local-entries"))
		// A directory and its nested child, a file, and "di", which must not
		// govern "dir/".
		input.registrations = []Registration{
			{Path: "dir", Tags: map[string]string{"kind": "data"}},
			{Path: "dir/nested", Tags: map[string]string{"kind": "binary"}},
			{Path: "a.txt", Tags: map[string]string{"kind": "note"}},
			{Path: "di", Tags: map[string]string{"kind": "wrong"}},
		}
		// The SQL counts files. Without a filter a Filesystem's place-based
		// figures also hold directories' and other entries' blocks, by a
		// refresh's rules, which internal/service's usage report tests check
		// against a refresh; a filter that keeps every file of the fixture,
		// all written before the run, leaves the files alone here.
		everyFile := parityCase{filter: Filter{Modified: &Range[time.Time]{LT: pointer(input.run.PublishedAt.Add(time.Microsecond))}}, where: "age_days >= 0"}
		for _, scope := range []string{"", "dir/"} {
			everyFile.scope = scope
			compareResult(t, input, everyFile, queries)
		}
	})

	if directory := os.Getenv("VARVE_USAGE_PARITY_RUN"); directory != "" {
		compareRealRun(t, directory, queries)
	}
}

// BenchmarkComputeRealRun times one usage report of the run named by
// VARVE_USAGE_PARITY_RUN. Set GOMAXPROCS to see how it scales.
func BenchmarkComputeRealRun(b *testing.B) {
	directory := os.Getenv("VARVE_USAGE_PARITY_RUN")
	if directory == "" {
		b.Skip("VARVE_USAGE_PARITY_RUN is not set")
	}

	input := openRealRun(b, directory)
	for b.Loop() {
		request := Request{Parts: AllParts, Scope: os.Getenv("VARVE_USAGE_PARITY_SCOPE"), Registrations: input.registrations}
		if _, err := Compute(context.Background(), input.run, request); err != nil {
			b.Fatal(err)
		}
	}
}

func compareRealRun(t *testing.T, directory string, queries map[string]string) {
	t.Helper()

	input := openRealRun(t, directory)
	view := parityCase{name: "real", scope: os.Getenv("VARVE_USAGE_PARITY_SCOPE")}
	t.Run("real", func(t *testing.T) {
		started := time.Now()
		if _, err := Compute(context.Background(), input.run, Request{Parts: AllParts, Scope: view.scope, Registrations: input.registrations}); err != nil {
			t.Fatal(err)
		}
		t.Logf("Compute took %v", time.Since(started))

		compareResult(t, input, view, queries)
	})
}

func openRealRun(t testing.TB, directory string) parityRun {
	t.Helper()

	dataset, err := reader.OpenDir(context.Background(), directory, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataset.Close() })
	inventory, err := view.Open(dataset)
	if err != nil {
		t.Fatal(err)
	}

	published := dataset.Metadata().PublishedAt
	if published == nil {
		t.Fatalf("%s has no swath publication time", directory)
	}

	input := parityRun{
		glob:    filepath.Join(directory, "data", "*.parquet"),
		run:     Run{Objects: Walked(inventory), ID: "real", PublishedAt: *published},
		entries: dataset.Metadata().SchemaID == reader.LocalV1,
	}
	if record := os.Getenv("VARVE_USAGE_PARITY_RECORD"); record != "" {
		text, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(text, &input.registrations); err != nil {
			t.Fatal(err)
		}
	}

	return input
}
