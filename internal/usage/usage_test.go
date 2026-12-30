// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
)

// testRow is one object of a run: its key, size, modification time in Unix
// microseconds, and storage class, or a Filesystem entry with its kind and,
// when it is one of a hard-linked file's names, that file's inode.
type testRow struct {
	Key          string
	Size         *int64
	LastModified *int64
	StorageClass *string
	Kind         string
	Inode        uint64
}

var published = time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

func row(key string, size int64, age time.Duration, class string) testRow {
	modified := published.Add(-age).UnixMicro()
	result := testRow{Key: key, Size: &size, LastModified: &modified}
	if class != "" {
		result.StorageClass = &class
	}

	return result
}

func writeRun(t *testing.T, parts ...[]testRow) Run {
	t.Helper()

	var rows []testRow
	for _, part := range parts {
		rows = append(rows, part...)
	}
	slices.SortStableFunc(rows, func(left, right testRow) int {
		return strings.Compare(left.Key, right.Key)
	})

	return Run{Objects: memoryRun(rows), ID: "run", PublishedAt: published}
}

// memoryRun is a Scanner over rows held in memory, in key order. Like the
// reader, it splits the rows under the prefix into shards scanned by up to
// workers goroutines at once, and hands each shard's rows over in key order
// in batches of at most 1,024. It lends each batch's keys, kinds and storage classes
// and overwrites them once fn returns, so a tally that keeps a borrowed byte,
// or two callbacks sharing a tally, shows up as a wrong result.
type memoryRun []testRow

func (rows memoryRun) ScanBatches(ctx context.Context, prefix []byte, workers int, fn func(Batch) error) error {
	var selected []testRow
	for _, item := range rows {
		if bytes.HasPrefix([]byte(item.Key), prefix) {
			selected = append(selected, item)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	shard := max(1, (len(selected)+max(workers, 1)-1)/max(workers, 1))
	var wait sync.WaitGroup
	var failed sync.Once
	var first error
	for start := 0; start < len(selected); start += shard {
		part := selected[start:min(start+shard, len(selected))]
		wait.Go(func() {
			if err := scanShard(ctx, part, fn); err != nil {
				failed.Do(func() {
					first = err
					cancel()
				})
			}
		})
	}
	wait.Wait()

	if first != nil {
		return first
	}
	return ctx.Err()
}

// scanShard hands rows to fn in batches, reusing one buffer for the bytes it
// lends and overwriting it after each call.
func scanShard(ctx context.Context, rows []testRow, fn func(Batch) error) error {
	var buffer []byte
	for start := 0; start < len(rows); start += 1024 {
		if err := ctx.Err(); err != nil {
			return err
		}

		batch := lendBatch(rows[start:min(start+1024, len(rows))], buffer)
		err := fn(batch)
		buffer = batch.buffer
		for index := range buffer {
			buffer[index] = 0xff
		}
		if err != nil {
			return err
		}
	}

	return nil
}

// memoryBatch is one batch of memoryRun's rows, with its keys and storage
// classes lent from one buffer.
type memoryBatch struct {
	rows    []testRow
	keys    [][]byte
	classes [][]byte
	kinds   [][]byte
	buffer  []byte
}

// lendBatch copies the rows' keys and classes into buffer, growing it once
// so that every lent slice shares the buffer the scan later overwrites.
func lendBatch(rows []testRow, buffer []byte) memoryBatch {
	needed := 0
	for _, item := range rows {
		needed += len(item.Key) + len(item.Kind)
		if item.StorageClass != nil {
			needed += len(*item.StorageClass)
		}
	}
	if cap(buffer) < needed {
		buffer = make([]byte, 0, needed)
	}

	batch := memoryBatch{rows: rows, keys: make([][]byte, len(rows)), classes: make([][]byte, len(rows)), kinds: make([][]byte, len(rows))}
	buffer = buffer[:0]
	for index, item := range rows {
		batch.keys[index], buffer = lend(buffer, item.Key)
		batch.kinds[index], buffer = lend(buffer, item.Kind)
		if item.StorageClass != nil {
			batch.classes[index], buffer = lend(buffer, *item.StorageClass)
		}
	}
	batch.buffer = buffer

	return batch
}

// lend appends value to buffer, which has room for it, and returns the
// appended bytes.
func lend(buffer []byte, value string) ([]byte, []byte) {
	start := len(buffer)
	buffer = append(buffer, value...)
	return buffer[start:len(buffer):len(buffer)], buffer
}

func (batch memoryBatch) Len() int { return len(batch.rows) }

func (batch memoryBatch) Key(i int) []byte { return batch.keys[i] }

func (batch memoryBatch) Size(i int) int64 { return *batch.rows[i].Size }

func (batch memoryBatch) Kind(i int) ([]byte, bool) {
	if batch.rows[i].Kind == "" {
		return nil, false
	}
	return batch.kinds[i], true
}

func (batch memoryBatch) Identity(i int) Identity {
	if inode := batch.rows[i].Inode; inode != 0 {
		return Identity{Counted: true, Linked: true, ID: FileID{Device: 1, Inode: inode}}
	}
	return Identity{Counted: true}
}

func (batch memoryBatch) LastModified(i int) (int64, bool) {
	if batch.rows[i].LastModified == nil {
		return 0, false
	}
	return *batch.rows[i].LastModified, true
}

func (batch memoryBatch) StorageClass(i int) ([]byte, bool) {
	if batch.rows[i].StorageClass == nil {
		return nil, false
	}
	return batch.classes[i], true
}

func folderGroups(folders []Folder) []Group {
	groups := make([]Group, len(folders))
	for index, folder := range folders {
		groups[index] = folder.Group
	}

	return groups
}

func group(t *testing.T, groups []Group, label string) Measure {
	t.Helper()

	for _, candidate := range groups {
		if candidate.Label == label {
			return candidate.Measure
		}
	}
	t.Fatalf("no group %q in %+v", label, groups)

	return Measure{}
}

func TestFilesystemRootAllocationFromManifest(t *testing.T) {
	for _, test := range []struct {
		name       string
		extensions string
		allocation Allocation
	}{
		{"absent", `{"swath":{"version":1}}`, Allocation{Missing: 1}},
		{"recorded", `{"swath":{"version":1,"root_directory":{"allocated_bytes":4096}}}`, Allocation{Bytes: 4096, Known: 1}},
		{"zero", `{"swath":{"version":1,"root_directory":{"allocated_bytes":0}}}`, Allocation{Known: 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata, err := reader.ParseMetadata(seekparquet.Metadata{Extensions: []byte(test.extensions)})
			if err != nil {
				t.Fatal(err)
			}

			run := writeRun(t, []testRow{row("file", 17, 0, "")})
			if metadata.RootDirectory != nil {
				run.RootAllocatedBytes = metadata.RootDirectory.AllocatedBytes
			}
			result, err := Compute(t.Context(), run, Request{Parts: AllParts, FilesystemMeasures: true})
			if err != nil {
				t.Fatal(err)
			}
			want := Measure{Bytes: 17, Objects: 1, Allocation: test.allocation}
			if result.Scoped != want {
				t.Errorf("root figure = %+v, want %+v", result.Scoped, want)
			}
		})
	}
}

func TestComputeCountsEveryObjectOnceInEachBreakdown(t *testing.T) {
	day := 24 * time.Hour
	run := writeRun(t,
		[]testRow{
			row("a/one", 0, day, "STANDARD"),
			row("a/two", 100, 10*day, "STANDARD"),
			row("b/deep/three", 1<<20, 40*day, "GLACIER"),
		},
		[]testRow{
			row("b/four", 64<<20, 400*day, ""),
			row("top", 5, -day, "STANDARD"),
		},
	)

	result, err := Compute(context.Background(), run, Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}

	wantBytes := int64(100 + 1<<20 + 64<<20 + 5)
	if result.Total != (Measure{Objects: 5, Bytes: wantBytes}) {
		t.Fatalf("Total = %+v", result.Total)
	}
	if result.Direct != (Measure{Objects: 1, Bytes: 5}) {
		t.Fatalf("Direct = %+v", result.Direct)
	}
	if got := group(t, folderGroups(result.Children), "b/"); got.Objects != 2 {
		t.Fatalf("b/ = %+v", got)
	}

	for name, groups := range map[string][]Group{"sizes": result.Sizes, "ages": result.Ages, "classes": classGroups(result.Classes)} {
		var sum Measure
		for _, candidate := range groups {
			sum.merge(candidate.Measure)
		}
		if sum != result.Total {
			t.Fatalf("%s sum to %+v, want %+v", name, sum, result.Total)
		}
	}

	if got := group(t, result.Sizes, "0 B"); got.Objects != 1 {
		t.Fatalf("0 B = %+v", got)
	}
	if got := group(t, result.Sizes, ">=64 MiB"); got.Objects != 1 {
		t.Fatalf(">=64 MiB = %+v", got)
	}
	if got := group(t, result.Ages, "future"); got.Objects != 1 {
		t.Fatalf("future = %+v", got)
	}
	if got := group(t, result.Ages, ">=180 days"); got.Objects != 1 {
		t.Fatalf(">=180 days = %+v", got)
	}
	if got := group(t, classGroups(result.Classes), ""); got.Objects != 1 {
		t.Fatalf("missing class = %+v", got)
	}
}

// classGroups is the plain groups of a class breakdown.
func classGroups(classes []ClassGroup) []Group {
	groups := make([]Group, len(classes))
	for index, class := range classes {
		groups[index] = class.Group
	}

	return groups
}

func TestComputeBillsEachObjectAtLeastItsClassMinimum(t *testing.T) {
	run := writeRun(t, []testRow{
		row("a", 10, 0, "STANDARD_IA"),
		row("b", 500, 0, "STANDARD_IA"),
		row("c", 10, 0, "STANDARD"),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, ClassMinimums: map[string]int64{"STANDARD_IA": 128}})
	if err != nil {
		t.Fatal(err)
	}

	billable := map[string]int64{}
	for _, class := range result.Classes {
		billable[class.Label] = class.Billable
	}
	if billable["STANDARD_IA"] != 628 || billable["STANDARD"] != 10 {
		t.Fatalf("billable = %v, want STANDARD_IA 628 and STANDARD 10", billable)
	}
	if got := group(t, classGroups(result.Classes), "STANDARD_IA"); got.Bytes != 510 {
		t.Fatalf("STANDARD_IA bytes = %+v, want its stored 510", got)
	}
}

// classesOf indexes class rows by label.
func classesOf(rows []ClassGroup) map[string]ClassGroup {
	classes := map[string]ClassGroup{}
	for _, row := range rows {
		classes[row.Label] = row
	}

	return classes
}

func TestMergedTalliesSplitEachGroupByClass(t *testing.T) {
	request := Request{
		Parts:         AllParts,
		TopChildren:   1,
		ClassMinimums: map[string]int64{"STANDARD_IA": 128},
		Registrations: []Registration{tagged("a/", "raw"), tagged("b/", "derived")},
	}
	plan := newScanPlan(Run{PublishedAt: published}, request, newRegistry(request.Registrations, false, false), "")
	left, right := newTally(plan), newTally(plan)
	add := func(counts *tally, key string, size int64, class string) {
		counts.add(object{key: []byte(key), size: size, class: []byte(class)})
	}
	// The tallies meet the classes in different orders, so their indexes differ.
	add(left, "a/one", 10, "STANDARD_IA")
	add(left, "a/two", 1000, "STANDARD")
	add(left, "top", 5, "STANDARD_IA")
	add(right, "a/three", 500, "GLACIER")
	add(right, "a/four", 20, "STANDARD_IA")
	add(right, "b/five", 7, "STANDARD")
	add(right, "c/six", 3, "STANDARD_IA")

	left.merge(right)
	result := left.result(request, "")
	_, result.Tags = left.owned()

	total := classesOf(result.Classes)
	if got := total["STANDARD_IA"]; got.Objects != 4 || got.Bytes != 38 || got.Billable != 512 || got.AtMinimum != 4 {
		t.Fatalf("total STANDARD_IA = %+v, want 4 objects, 38 bytes, 512 billable, 4 at the minimum", got)
	}

	if len(result.Children) != 1 || result.Children[0].Label != "a/" {
		t.Fatalf("children = %+v, want a/ alone", result.Children)
	}
	child := classesOf(result.Children[0].Classes)
	if len(child) != 3 || child["STANDARD_IA"].Billable != 256 || child["STANDARD_IA"].AtMinimum != 2 || child["GLACIER"].Bytes != 500 || child["STANDARD"].Billable != 1000 {
		t.Fatalf("a/ classes = %+v", result.Children[0].Classes)
	}
	other := classesOf(result.OtherClasses)
	if result.OtherChildren != 2 || len(other) != 2 || other["STANDARD"].Objects != 1 || other["STANDARD_IA"].Billable != 128 {
		t.Fatalf("other = %d children, classes %+v", result.OtherChildren, result.OtherClasses)
	}
	if direct := classesOf(result.DirectClasses); len(direct) != 1 || direct["STANDARD_IA"].Billable != 128 || direct["STANDARD_IA"].Bytes != 5 {
		t.Fatalf("direct classes = %+v", result.DirectClasses)
	}

	if len(result.Tags) != 1 {
		t.Fatalf("tags = %+v", result.Tags)
	}
	values := map[string]TagValue{}
	for _, value := range result.Tags[0].Values {
		values[value.Label] = value
	}
	if raw := classesOf(values["raw"].Classes); len(raw) != 3 || raw["STANDARD_IA"].AtMinimum != 2 || raw["GLACIER"].Objects != 1 {
		t.Fatalf("raw classes = %+v", values["raw"].Classes)
	}
	if derived := classesOf(values["derived"].Classes); len(derived) != 1 || derived["STANDARD"].Bytes != 7 {
		t.Fatalf("derived classes = %+v", values["derived"].Classes)
	}
	if none := classesOf(result.Tags[0].NoneClasses); len(none) != 1 || none["STANDARD_IA"].Objects != 2 || none["STANDARD_IA"].Billable != 256 {
		t.Fatalf("no value classes = %+v", result.Tags[0].NoneClasses)
	}
}

func TestComputeSplitsTagOtherByClass(t *testing.T) {
	var rows []testRow
	var registrations []Registration
	for index := range tagValueRows + 2 {
		folder := fmt.Sprintf("f%d/", index)
		rows = append(rows, row(folder+"x", int64(100-index), 0, "STANDARD"), row(folder+"y", 1, 0, "STANDARD_IA"))
		registrations = append(registrations, tagged(folder, fmt.Sprint(index)))
	}

	request := Request{Parts: AllParts, Registrations: registrations, ClassMinimums: map[string]int64{"STANDARD_IA": 128}}
	result, err := Compute(context.Background(), writeRun(t, rows), request)
	if err != nil {
		t.Fatal(err)
	}

	breakdown := result.Tags[0]
	other := classesOf(breakdown.OtherClasses)
	if breakdown.Other.Objects != 4 || other["STANDARD"].Objects != 2 || other["STANDARD_IA"].Billable != 256 || other["STANDARD_IA"].AtMinimum != 2 {
		t.Fatalf("other = %+v, classes %+v", breakdown.Other, breakdown.OtherClasses)
	}
	for _, value := range breakdown.Values {
		if classes := classesOf(value.Classes); classes["STANDARD"].Objects+classes["STANDARD_IA"].Objects != value.Objects {
			t.Fatalf("value %s classes %+v do not hold its %d objects", value.Label, value.Classes, value.Objects)
		}
	}
}

func TestComputeScopeIsLiteral(t *testing.T) {
	run := writeRun(t, []testRow{
		row("a/", 1, 0, ""),
		row("a//x", 2, 0, ""),
		row("a/b/c", 4, 0, ""),
		row("ab/c", 8, 0, ""),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, Scope: "a/"})
	if err != nil {
		t.Fatal(err)
	}

	if result.Total != (Measure{Objects: 3, Bytes: 7}) {
		t.Fatalf("Total = %+v", result.Total)
	}
	if result.Direct != (Measure{Objects: 1, Bytes: 1}) {
		t.Fatalf("marker object should be direct: %+v", result.Direct)
	}
	if got := group(t, folderGroups(result.Children), "/"); got.Bytes != 2 {
		t.Fatalf("empty component child = %+v", got)
	}
}

func TestComputeOtherIsExact(t *testing.T) {
	run := writeRun(t, []testRow{
		row("a/x", 30, 0, ""),
		row("b/x", 20, 0, ""),
		row("c/x", 1, 0, ""),
		row("c/y", 1, 0, ""),
		row("c/z", 1, 0, ""),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, TopChildren: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Children) != 1 || result.Children[0].Label != "a/" {
		t.Fatalf("Children = %+v", result.Children)
	}
	if result.Other != (Measure{Objects: 4, Bytes: 23}) || result.OtherChildren != 2 {
		t.Fatalf("Other = %+v, %d", result.Other, result.OtherChildren)
	}

	result, err = Compute(context.Background(), run, Request{Parts: AllParts, TopChildren: 1, Ranking: RankByObjects})
	if err != nil {
		t.Fatal(err)
	}
	if result.Children[0].Label != "c/" {
		t.Fatalf("ranked by objects = %+v", result.Children)
	}
}

func TestComputeKeepsMissingFactsVisible(t *testing.T) {
	size := int64(9)
	run := writeRun(t, []testRow{{Key: "a/x", Size: &size}})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}

	if got := group(t, result.Ages, "unknown"); got.Objects != 1 {
		t.Fatalf("unknown age = %+v", got)
	}
	if len(result.Timeline.Bins) != 0 || result.Timeline.Older != (Measure{}) {
		t.Fatalf("Timeline = %+v", result.Timeline)
	}
}

// TestComputeCountsFolderMarkers counts as files the objects of 0 bytes
// whose key ends in "/", with keys under them or none, and says how many
// of Scoped's and of Total's objects they are. An object of bytes so
// named and an empty object of another name are no markers; a filter
// counts the markers it keeps.
func TestComputeCountsFolderMarkers(t *testing.T) {
	rows := []testRow{
		row("a/", 0, 0, ""), row("a/b.txt", 5, 0, ""), row("c/", 0, 0, ""),
		row("d/", 3, 0, ""), row("d/_SUCCESS", 0, 0, ""),
	}

	result := compute(t, Request{Parts: AllParts}, rows...)
	if result.Scoped.Objects != 5 || result.Total.Objects != 5 || result.ScopedMarkers != 2 || result.TotalMarkers != 2 {
		t.Fatalf("scoped %+v with %d markers, total %+v with %d: want 5 objects and 2 markers", result.Scoped, result.ScopedMarkers, result.Total, result.TotalMarkers)
	}

	filtered := compute(t, Request{Parts: AllParts, Filter: Filter{FileSize: &Range[int64]{GTE: pointer(int64(1))}}}, rows...)
	if filtered.ScopedMarkers != 2 || filtered.Total.Objects != 2 || filtered.TotalMarkers != 0 {
		t.Fatalf("filtered: scoped markers %d, total %+v with %d markers: want 2, 2 objects and none", filtered.ScopedMarkers, filtered.Total, filtered.TotalMarkers)
	}
}

// TestComputeDatesYearOne checks that a modification time of exactly
// 0001-01-01T00:00:00Z is a real date, not a missing one.
func TestComputeDatesYearOne(t *testing.T) {
	size, yearOne := int64(9), time.Time{}.UnixMicro()
	result, err := Compute(context.Background(), writeRun(t, []testRow{{Key: "a/x", Size: &size, LastModified: &yearOne}}), Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Largest) != 1 || result.Largest[0].Modified == nil || !result.Largest[0].Modified.Equal(time.Time{}) {
		t.Fatalf("largest = %+v, want a/x dated year 1", result.Largest)
	}
	if len(result.Children) != 1 || result.Children[0].Newest == nil || !result.Children[0].Newest.Equal(time.Time{}) {
		t.Fatalf("children = %+v, want a/ newest in year 1", result.Children)
	}
}

// TestEntryTimeOutsideRFC3339IsUnknown checks that a modification time
// outside the years 1 to 9999 counts as unknown, not as an error.
func TestEntryTimeOutsideRFC3339IsUnknown(t *testing.T) {
	modified := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	batch := entryBatch{entries: []listing.Entry{{Key: []byte("a"), Kind: listing.KindObject, LastModified: &modified}}}
	if micros, ok := batch.LastModified(0); ok {
		t.Fatalf("LastModified = %d, want unknown", micros)
	}
}

func TestComputeRejectsInvalidInput(t *testing.T) {
	run := writeRun(t, []testRow{row("a/x", 1, 0, "")})

	if _, err := Compute(context.Background(), run, Request{Parts: AllParts, Scope: "a"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("scope error = %v", err)
	}
}

func TestComputeHonorsCancellation(t *testing.T) {
	run := writeRun(t, []testRow{row("a/x", 1, 0, "")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := Compute(ctx, run, Request{Parts: AllParts}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v", err)
	}
}

// TestComputeHandlesManyPagesAcrossBatches spans several of the reader's
// batches of at most 1,024 objects.
func TestComputeHandlesManyPagesAcrossBatches(t *testing.T) {
	rows := make([]testRow, 3*1024+7)
	for index := range rows {
		rows[index] = row(fmt.Sprintf("k/%05d", index), 1, 0, "")
	}
	run := writeRun(t, rows)

	result, err := Compute(context.Background(), run, Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total.Objects != int64(len(rows)) || group(t, folderGroups(result.Children), "k/").Objects != int64(len(rows)) {
		t.Fatalf("Total = %+v, Children = %+v", result.Total, result.Children)
	}
}

func tagged(path, value string) Registration {
	return Registration{Path: path, Tags: map[string]string{"kind": value}}
}

// tagTotals returns bytes by value of the kind tag, with "" for no value.
func tagTotals(t *testing.T, rows []testRow, scope string, registrations ...Registration) map[string]int64 {
	t.Helper()

	result, err := Compute(context.Background(), writeRun(t, rows), Request{Parts: AllParts, Scope: scope, Registrations: registrations})
	if err != nil {
		t.Fatal(err)
	}

	totals := map[string]int64{}
	for _, breakdown := range result.Tags {
		if breakdown.Key != "kind" {
			continue
		}
		for _, value := range breakdown.Values {
			totals[value.Label] = value.Bytes
		}
		if breakdown.None.Objects > 0 {
			totals[""] = breakdown.None.Bytes
		}
	}

	return totals
}

func TestCollapseDescendsSingleChildLevels(t *testing.T) {
	run := writeRun(t, []testRow{
		row("buckets/team/a/x", 1, 0, ""),
		row("buckets/team/b/y", 2, 0, ""),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, CollapseSingleChild: true})
	if err != nil {
		t.Fatal(err)
	}

	if result.Scope != "buckets/team/" || len(result.Children) != 2 {
		t.Fatalf("scope %q, children %+v", result.Scope, result.Children)
	}
}

func TestCollapseStopsAtDirectObjects(t *testing.T) {
	run := writeRun(t, []testRow{
		row("a/b/x", 1, 0, ""),
		row("a/y", 2, 0, ""),
	})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, CollapseSingleChild: true})
	if err != nil {
		t.Fatal(err)
	}

	if result.Scope != "a/" {
		t.Fatalf("scope = %q", result.Scope)
	}
}

func TestCollapseStopsAtItsLimit(t *testing.T) {
	deep := strings.Repeat("x/", collapseLimit+10)
	run := writeRun(t, []testRow{row(deep+"f", 1, 0, ""), row(deep+"g", 2, 0, "")})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts, CollapseSingleChild: true})
	if err != nil {
		t.Fatal(err)
	}

	if want := strings.Repeat("x/", collapseLimit); result.Scope != want {
		t.Fatalf("scope = %q, want %q", result.Scope, want)
	}
}

// A report that descends single-child levels found by their names in a
// Bucket inventory is the one found by scanning each, field for field, and
// reads the objects once for both scopes, unless a filter or an object keeps
// it from the names.
func TestCollapseByNamesMatchesScans(t *testing.T) {
	day := 24 * time.Hour
	deep := func(levels int) []testRow {
		folder := strings.Repeat("x/", levels)
		return []testRow{row(folder+"f.log", 1, day, "IA"), row(folder+"g/h", 2, 2*day, ""), row(folder+"g/i", 3, 3*day, "")}
	}
	team := []testRow{
		row("a/b/", 0, day, ""), row("a/b/c/big.csv", 1<<20, 400*day, "IA"), row("a/b/c/d/x", 5, 40*day, ""), row("a/b/e/y.log", 7, day, "IA"),
	}
	registrations := []Registration{
		{Path: "", Description: "all", Tags: map[string]string{"owner": "root"}},
		{Path: "a/", Tags: map[string]string{"owner": "one"}},
		{Path: "a/b/c/", Description: "nested", Tags: map[string]string{"owner": "two"}},
		{Path: "a/b/e/y.log", Tags: map[string]string{"stage": "raw"}},
		{Path: "x/x/", Description: "deep", Tags: map[string]string{"owner": "x"}},
	}
	for name, test := range map[string]struct {
		rows   []testRow
		scope  string
		filter Filter
		want   string
		scans  int
	}{
		"empty":                            {want: "", scans: 1},
		"branching at the root":            {rows: []testRow{row("a/x", 1, 0, ""), row("b/x", 2, 0, "")}, want: "", scans: 1},
		"an object beside the child":       {rows: []testRow{row("a/x", 1, 0, ""), row("b", 2, 0, "")}, want: "", scans: 1},
		"nested to an object of its own":   {rows: team, want: "a/b/", scans: 1},
		"from below the root":              {rows: append(slices.Clone(team), row("z", 1, 0, "")), scope: "a/", want: "a/b/", scans: 1},
		"a filtered-out sibling":           {rows: []testRow{row("a/b/x.log", 1, 0, ""), row("a/c", 2, 0, "")}, filter: Filter{Types: []string{"log"}}, want: "a/", scans: 2},
		"filtered single children":         {rows: team[1:3], filter: Filter{Types: []string{"csv"}}, want: "a/b/c/", scans: 4},
		"a lone empty marker":              {rows: []testRow{row("a/", 0, 0, "")}, want: "a/", scans: 1},
		"a lone slash-ending object":       {rows: []testRow{row("a/", 9, 0, "")}, want: "a/", scans: 1},
		"an empty marker with descendants": {rows: []testRow{row("a/", 0, 0, ""), row("a/b/c", 1, 0, "")}, want: "a/", scans: 1},
		"a slash-ending one with objects":  {rows: []testRow{row("a/", 9, 0, ""), row("a/b/c", 1, 0, "")}, want: "a/", scans: 1},
		"an empty name":                    {rows: []testRow{row("a//b", 1, 0, ""), row("a//c", 2, 0, "")}, want: "a//", scans: 1},
		"a sibling on the next page":       {rows: []testRow{row("a/b/x", 1, 0, ""), row("a/c/x", 2, 0, "")}, want: "a/", scans: 1},
		"seventeen levels":                 {rows: deep(17), want: strings.Repeat("x/", collapseLimit), scans: 1},
	} {
		for _, asked := range []Request{
			{Parts: AllParts, ChildDepth: 1},
			{Parts: PartTypes, TotalsOnly: true},
			{Parts: AllParts, ChildDepth: 3, Ranking: RankByBytes, TopChildren: 1, ClassMinimums: map[string]int64{"IA": 128}},
			{Parts: AllParts, Largest: true, DescribeRoot: true},
		} {
			asked.Scope, asked.Filter, asked.CollapseSingleChild, asked.Registrations = test.scope, test.filter, true, registrations
			want, err := Compute(t.Context(), writeRun(t, test.rows), asked)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			run, summaries := summarizedRun(writeRun(t, test.rows))
			scans := 0
			run.Objects = countedScans{Scanner: run.Objects, scans: &scans}
			got, err := Compute(t.Context(), run, asked)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, result := range []Result{got, want} {
				if result.RequestedTree != nil {
					sortNested(result.RequestedTree.Children)
				}
			}
			if got.Scope != test.want || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %+v: result\n%+v\nwant scope %q and\n%+v", name, asked, got, test.want, want)
			}
			if scans != test.scans || summaries.summaries != 0 {
				t.Errorf("%s: %d scans and %d summaries, want %d and none", name, scans, summaries.summaries, test.scans)
			}
		}
	}
}

// sortNested orders by label the folders under each of folders, which a
// requested tree holds in no order.
func sortNested(folders []Folder) {
	for index := range folders {
		slices.SortFunc(folders[index].Children, func(left, right Folder) int { return strings.Compare(left.Label, right.Label) })
		sortNested(folders[index].Children)
	}
}

// The figures of both scopes count toward a report's folder limit when one
// scan holds them; past it, each scope is scanned apart.
func TestCollapseByNamesKeepsToTheFolderLimit(t *testing.T) {
	for limit, wantScans := range map[int]int{4: 1, 2: 3} {
		run, _ := summarizedRun(writeRun(t, []testRow{row("a/b/x", 1, 0, ""), row("a/c/y", 2, 0, "")}))
		scans := 0
		run.Objects = countedScans{Scanner: run.Objects, scans: &scans}
		result, err := Compute(t.Context(), run, Request{CollapseSingleChild: true, ChildDepth: 1, FolderLimit: limit})
		if err != nil || result.Scope != "a/" || len(result.Children) != 2 || len(result.RequestedTree.Children) != 1 {
			t.Fatalf("limit %d: %+v, %v; want a/ with 2 children", limit, result, err)
		}
		if scans != wantScans {
			t.Errorf("limit %d: %d scans, want %d", limit, scans, wantScans)
		}
	}
}

// A level whose names cannot be read is decided by the objects counted.
func TestCollapseWithoutNamesScans(t *testing.T) {
	run, _ := summarizedRun(writeRun(t, []testRow{row("a/b/x", 1, 0, ""), row("a/b/y", 2, 0, "")}))
	run.Levels = failingPages{}
	result, err := Compute(t.Context(), run, Request{CollapseSingleChild: true})
	if err != nil || result.Scope != "a/b/" || result.Scoped.Bytes != 3 {
		t.Fatalf("scope %q of %+v, %v; want a/b/ of 3 bytes", result.Scope, result.Scoped, err)
	}
}

type failingPages struct{}

func (failingPages) Page(context.Context, listing.PageRequest) (listing.Page, error) {
	return listing.Page{}, errors.New("no names")
}

func TestComputeDoesNotCollapseUnlessAsked(t *testing.T) {
	run := writeRun(t, []testRow{row("a/b/x", 1, 0, "")})

	result, err := Compute(context.Background(), run, Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}

	if result.Scope != "" {
		t.Fatalf("scope = %q", result.Scope)
	}
}

func TestTagGroupsUseNearestAssignment(t *testing.T) {
	rows := []testRow{
		row("a/b/c", 1, 0, ""),
		row("a/x", 2, 0, ""),
		row("z", 4, 0, ""),
	}

	got := tagTotals(t, rows, "",
		tagged("a/", "outer"),
		tagged("a/b/", "inner"),
	)

	if got["inner"] != 1 || got["outer"] != 2 || got[""] != 4 {
		t.Fatalf("tags = %v", got)
	}
}

func TestTagGroupsInheritFromAboveTheScope(t *testing.T) {
	rows := []testRow{
		row("a/b/c", 1, 0, ""),
		row("a/d", 2, 0, ""),
	}

	got := tagTotals(t, rows, "a/b/", tagged("a/", "outer"))

	if got["outer"] != 1 || len(got) != 1 {
		t.Fatalf("tags = %v", got)
	}
}

func TestTagGroupsRootAppliesToEverything(t *testing.T) {
	rows := []testRow{row("x", 1, 0, ""), row("a/y", 2, 0, "")}

	got := tagTotals(t, rows, "", tagged("", "all"))

	if got["all"] != 3 || len(got) != 1 {
		t.Fatalf("tags = %v", got)
	}
}

func TestTagOnExactObjectDoesNotGovernItsNamesake(t *testing.T) {
	rows := []testRow{
		row("a/b", 1, 0, ""),
		row("a/b/x", 2, 0, ""),
	}

	got := tagTotals(t, rows, "", tagged("a/b", "exact"))

	if got["exact"] != 1 || got[""] != 2 {
		t.Fatalf("tags = %v", got)
	}
}

func TestTagOnPrefixGovernsItsMarkerOnce(t *testing.T) {
	rows := []testRow{
		row("a/b/", 1, 0, ""),
		row("a/b/x", 2, 0, ""),
	}

	got := tagTotals(t, rows, "", tagged("a/b/", "prefix"))

	if got["prefix"] != 3 || len(got) != 1 {
		t.Fatalf("tags = %v", got)
	}
}

func TestTagGroupsKeepKeysLiteral(t *testing.T) {
	rows := []testRow{
		row("a//x", 1, 0, ""),
		row("./y", 2, 0, ""),
		row("/z", 4, 0, ""),
	}

	got := tagTotals(t, rows, "",
		tagged("a/", "slash"),
		tagged("./", "dot"),
		tagged("/", "lead"),
	)

	if got["slash"] != 1 || got["dot"] != 2 || got["lead"] != 4 {
		t.Fatalf("tags = %v", got)
	}
}

func TestNoRegistrationsMeansNoTags(t *testing.T) {
	result, err := Compute(context.Background(), writeRun(t, []testRow{row("a/x", 5, 0, "")}), Request{Parts: AllParts})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Tags) != 0 || result.Unregistered.Bytes != 5 {
		t.Fatalf("Tags = %+v, Unregistered = %+v", result.Tags, result.Unregistered)
	}
}

func TestUsageMultiNameLimitIdentifiesTheInput(t *testing.T) {
	previous := MaxLinkedFiles
	MaxLinkedFiles = 1
	t.Cleanup(func() { MaxLinkedFiles = previous })

	a := testRow{Key: "a", Kind: "file", Size: new(int64(4)), Inode: 7}
	b := testRow{Key: "b", Kind: "file", Size: new(int64(6)), Inode: 7}
	standalone := memoryRun{a, b}
	standalone[1].Inode = 8
	mounted := Mounted([]Mount{
		{Path: "", Objects: memoryRun{a}},
		{Path: "nested/", Objects: memoryRun{b}},
	})

	for _, tc := range []struct {
		name    string
		scanner Scanner
		input   int
	}{
		{"storage", standalone, 0},
		{"machine", mounted, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compute(t.Context(), Run{Objects: tc.scanner}, Request{Parts: AllParts})
			var limit interface{ InputIndex() int }
			if !errors.As(err, &limit) || limit.InputIndex() != tc.input {
				t.Fatalf("error = %v, want multi-name limit from input %d", err, tc.input)
			}
		})
	}
}
