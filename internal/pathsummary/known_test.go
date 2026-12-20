// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package pathsummary

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/usage"
)

type diskFile struct {
	key               string
	allocated, length int64
}

// diskScan replays files as a Filesystem's walk does: each a regular file
// of one name, counted in the tally and handed on.
func diskScan(files []diskFile) FilesystemScan {
	var entries []listing.Entry
	for _, f := range files {
		entry := listing.Entry{Key: []byte(f.key), Kind: listing.KindFile, Links: new(uint32(1))}
		if f.allocated != UnknownLength {
			entry.AllocatedBytes = &f.allocated
		}
		if f.length != UnknownLength {
			entry.Size = &f.length
		}
		entries = append(entries, entry)
	}
	return entryScan(entries)
}

// entryScan replays entries as a Filesystem's walk does: every entry
// counted in the tally, and each regular file handed on under the first of
// its names.
func entryScan(entries []listing.Entry) FilesystemScan {
	return func(recount bool, emit func(string, int64, int64) error) (ScopeFigures, error) {
		var tally *usage.Tally
		if recount {
			tally = usage.NewTally()
			if err := tally.AddEntries(entries, nil); err != nil {
				return ScopeFigures{}, err
			}
		}
		seen := map[uint64]bool{}
		for _, entry := range entries {
			if entry.Kind != listing.KindFile || entry.Inode != nil && seen[*entry.Inode] {
				continue
			}
			if entry.Inode != nil {
				seen[*entry.Inode] = true
			}
			allocated, length := UnknownLength, UnknownLength
			if entry.AllocatedBytes != nil {
				allocated = *entry.AllocatedBytes
			}
			if entry.Size != nil {
				length = *entry.Size
			}
			if err := emit(string(entry.Key), allocated, length); err != nil {
				return ScopeFigures{}, err
			}
		}
		if tally == nil {
			return ScopeFigures{}, nil
		}
		return usageScopeFigures(tally), nil
	}
}

func usageMeasureOnDisk(m usage.Measure) Measure {
	a := m.Allocation
	return Measure{Count: m.Objects, Size: a.Bytes, Unsized: a.Missing, Entries: a.Known + a.Missing, Length: m.Bytes, Unlengthed: m.Unsized}
}

func usageScopeFigures(tally *usage.Tally) ScopeFigures {
	figures := tally.Result()
	children := make([]ScopeFolder, len(figures.Children))
	for i, child := range figures.Children {
		children[i] = ScopeFolder{
			Label:      child.Label,
			Measure:    usageMeasureOnDisk(child.Measure),
			NonFiles:   usageMeasureOnDisk(child.NonFiles),
			SoleObject: child.SoleObject(),
		}
	}
	return ScopeFigures{
		Total:          usageMeasureOnDisk(figures.Total),
		Direct:         usageMeasureOnDisk(figures.Direct),
		Others:         usageMeasureOnDisk(figures.NonFiles),
		Children:       children,
		FoldersOverlap: tally.FoldersOverlap(),
	}
}

// folderView is the folders view of s.
func folderView(t *testing.T, s Summary) string {
	t.Helper()
	var out strings.Builder
	if err := WriteTable(&out, s, "fixture:", "fixture", TableOptions{Width: 200, View: ViewFolders}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// TestBranchOfFolderSpace measures a folder by the files the layouts leave
// out, as the outside line does, and not by its folders' own blocks: runs/,
// half of it the blocks of its folders and every file of it in the layout,
// is not named, and notes/ is named with its files' bytes alone. Without
// notes/, nothing is outside, and the report names no folder and no next
// summary.
func TestBranchOfFolderSpace(t *testing.T) {
	folder := func(key string) listing.Entry {
		return listing.Entry{Key: []byte(key), Kind: listing.KindDir, AllocatedBytes: new(int64(4096))}
	}
	file := func(key string) listing.Entry {
		return listing.Entry{Key: []byte(key), Kind: listing.KindFile, Size: new(int64(10)), AllocatedBytes: new(int64(4096)), Links: new(uint32(1))}
	}
	runs := []listing.Entry{folder("runs/")}
	for i := range 20 {
		runs = append(runs, folder(fmt.Sprintf("runs/run-%04d/", i)), file(fmt.Sprintf("runs/run-%04d/metrics.json", i)))
	}
	notes := []listing.Entry{folder("notes/"), file("notes/alpha.txt"), file("notes/beta.md"), file("notes/gamma.csv"), file("notes/delta.log")}
	r, err := ComputeFilesystem(context.Background(), entryScan(slices.Concat(runs, notes)))
	if err != nil {
		t.Fatal(err)
	}
	if r.Abstain || r.Outside.Measure.Count != 4 || r.Outside.Measure.Size != 16384 {
		t.Fatalf("abstained %t, outside %+v: want the runs/ layout shown and the 4 notes outside", r.Abstain, r.Outside.Measure)
	}
	if len(r.UncoveredBranches) != 1 || r.UncoveredBranches[0].Name != "notes" || r.UncoveredBranches[0].UnexplainedBytes != 16384 {
		t.Errorf("uncovered branches = %+v, want notes/ alone with its files' 16,384 bytes unexplained", r.UncoveredBranches)
	}

	alone, err := ComputeFilesystem(context.Background(), entryScan(runs))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := WriteTable(&out, alone, "fixture:", "fixture", TableOptions{Width: 200}); err != nil {
		t.Fatal(err)
	}
	if report := out.String(); !strings.Contains(report, "Outside the pattern: 0 files · 0 B\n") || strings.Contains(report, "largest share") || strings.Contains(report, "Next:") {
		t.Errorf("report:\n%s\nwant nothing outside, and no folder or next summary named", report)
	}
}

// TestSummaryRefusesOverflowingSizes refuses sizes that add up past the
// largest figure, though the layout and the file outside it each fit.
func TestSummaryRefusesOverflowingSizes(t *testing.T) {
	var rows []Example
	for i := range 4 {
		rows = append(rows, Example{Key: fmt.Sprintf("run-%02d.bin", i), Size: 1})
	}
	rows = append(rows, Example{Key: "README.md", Size: math.MaxInt64})
	r, err := Compute(context.Background(), fromRows(rows))
	if !errors.Is(err, ErrSizeOverflow) {
		t.Errorf("err = %v, total = %+v: want ErrSizeOverflow", err, r.Total)
	}
}

// TestBucketMarkerIsDirect counts a folder marker alone, "a/", directly in
// the path as getUsage does, and the report still shows it in its folder.
func TestBucketMarkerIsDirect(t *testing.T) {
	r, err := Compute(context.Background(), fromRows([]Example{{Key: "a/", Size: 0}}))
	if err != nil {
		t.Fatal(err)
	}
	if r.Direct.Count != 1 || len(r.Folders) != 1 || r.Folders[0].Name != "a" || r.Folders[0].Measure.Count != 1 {
		t.Errorf("direct = %+v, folders = %+v: want the marker direct and a/ of 1 file", r.Direct, r.Folders)
	}
	if got := folderView(t, r); !strings.Contains(got, "  a/\n") || strings.Contains(got, "directly") {
		t.Errorf("folders view:\n%s\nwant a/ and no file directly in the folder", got)
	}
}

// TestBucketNameTooLongIsDirectInReport reports a file under a folder
// whose name is too long to show as directly in the path, as before; the
// answer's direct is getUsage's, which has it in its folder.
func TestBucketNameTooLongIsDirectInReport(t *testing.T) {
	r, err := Compute(context.Background(), fromRows([]Example{{Key: strings.Repeat("é", 513) + "/x", Size: 1}}))
	if err != nil {
		t.Fatal(err)
	}
	if r.Direct.Count != 0 || len(r.Folders) != 0 {
		t.Errorf("direct = %+v, folders = %+v: want neither", r.Direct, r.Folders)
	}
	if got := folderView(t, r); !strings.Contains(got, "All 1 file is directly in this folder, in no folder under it.") {
		t.Errorf("folders view:\n%s\nwant the file directly in the folder", got)
	}
}

// TestDirectFileWithNameBelow does not say a file is in no folder when a
// folder holds another of its names: f and a/f are one file.
func TestDirectFileWithNameBelow(t *testing.T) {
	file := func(key string) listing.Entry {
		return listing.Entry{Key: []byte(key), Kind: listing.KindFile, Size: new(int64(10)), AllocatedBytes: new(int64(4096)), Links: new(uint32(2)), Device: new(uint64(1)), Inode: new(uint64(7))}
	}
	r, err := ComputeFilesystem(context.Background(), entryScan([]listing.Entry{
		{Key: []byte("a/"), Kind: listing.KindDir, AllocatedBytes: new(int64(4096))}, file("a/f"), file("f"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	got := folderView(t, r)
	if r.Direct.Count != 1 || r.Total.Count != 1 || strings.Contains(got, "in no folder under it") || !strings.Contains(got, "1 file directly in this folder") {
		t.Errorf("direct %+v of %+v, folders view:\n%s\nwant the ordinary line of 1 file directly", r.Direct, r.Total, got)
	}
}

// TestSummaryAddsWhatIsKnown admits a file of no recorded length in any
// listing, a Bucket's among them, and counts it beside the known bytes; a
// size below zero that is not UnknownLength is still refused.
func TestSummaryAddsWhatIsKnown(t *testing.T) {
	r, err := Compute(context.Background(), fromRows([]Example{{Key: "a", Size: 7}, {Key: "b", Size: UnknownLength}}))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Measure{Count: 2, Size: 7, Unsized: 1}); r.Total != want {
		t.Errorf("total = %+v, want %+v", r.Total, want)
	}

	if _, err := Compute(context.Background(), fromRows([]Example{{Key: "a", Size: -2}})); err == nil {
		t.Error("a size of -2 succeeded")
	}
}

// TestFoldersOfOneCountRankByKnownBytes puts the folder of more known
// bytes first when two have as many files, though one of them has a file
// of no recorded length, and a folder of no known byte last.
func TestFoldersOfOneCountRankByKnownBytes(t *testing.T) {
	r, err := Compute(context.Background(), fromRows([]Example{
		{Key: "a/x", Size: 1}, {Key: "a/y", Size: 0},
		{Key: "b/x", Size: 100}, {Key: "b/y", Size: UnknownLength},
		{Key: "c/x", Size: UnknownLength}, {Key: "c/y", Size: UnknownLength},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, folder := range r.Folders {
		names = append(names, folder.Name)
	}
	if fmt.Sprint(names) != "[b a c]" {
		t.Errorf("folders = %v, want [b a c]", names)
	}
}

// TestLayoutOfFewKnownBytesAbstains abstains from a layout that holds
// most of the files and fewer than a quarter of the known bytes, though a
// file outside it has no recorded length.
func TestLayoutOfFewKnownBytesAbstains(t *testing.T) {
	var rows []Example
	for i := range 9 {
		rows = append(rows, Example{Key: fmt.Sprintf("run/part-%04d.bin", i), Size: 1})
	}
	rows = append(rows, Example{Key: "big", Size: 100}, Example{Key: "lost", Size: UnknownLength})
	r, err := Compute(context.Background(), fromRows(rows))
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched.Count != 9 || r.Matched.Size != 9 || r.Total.Size != 109 {
		t.Fatalf("matched %+v of %+v, want a pattern of the 9 files of 9 bytes in 109", r.Matched, r.Total)
	}
	if !r.Abstain {
		t.Error("abstained = false, want true: 9 bytes are fewer than a quarter of 109")
	}
}

// TestFilesystemDecidesBySpaceOnDisk shows the layout of a folder whose
// files hold most of its space on disk, though a sparse file outside them
// is far longer, and puts the file that takes the most space first among
// the largest. The lengths are carried beside every figure.
func TestFilesystemDecidesBySpaceOnDisk(t *testing.T) {
	files := []diskFile{{"sparse.img", 4096, 1 << 30}, {"lost", UnknownLength, 3}}
	for i := range 4 {
		files = append(files, diskFile{fmt.Sprintf("run/part-%04d.bin", i), 4096 * int64(i+1), 10})
	}
	r, err := ComputeFilesystem(context.Background(), diskScan(files))
	if err != nil {
		t.Fatal(err)
	}

	if want := (Measure{Count: 6, Size: 45056, Unsized: 1, Length: 1<<30 + 43, Entries: 6}); !r.OnDisk || r.Total != want {
		t.Errorf("total = %+v (on disk %t), want %+v on disk", r.Total, r.OnDisk, want)
	}
	if r.Matched.Count != 4 || r.Matched.Size != 40960 || r.Matched.Length != 40 || r.Abstain {
		t.Errorf("matched %+v, abstained %t: want the pattern of 40,960 bytes on disk shown", r.Matched, r.Abstain)
	}
	if len(r.Largest) == 0 || r.Largest[0].Key != "run/part-0003.bin" || r.Largest[0].Length != 10 {
		t.Errorf("largest = %+v, want run/part-0003.bin first, of length 10", r.Largest)
	}
}

// TestFilesystemBranchesOfRecordedSpace names a folder outside every layout
// that holds a twentieth or more of the recorded space on disk, though
// another file's space is not recorded, and names no folder that has such a
// file itself. A Bucket with a file of unknown length names none.
func TestFilesystemBranchesOfRecordedSpace(t *testing.T) {
	files := []diskFile{
		{"lost", UnknownLength, 3},
		{"notes/alpha.txt", 12 << 10, 100},
		{"notes/beta.md", 8 << 10, 100},
		{"odd/gamma.dat", 20 << 10, 100},
		{"odd/delta.log", UnknownLength, 100},
	}
	for i := range 10 {
		files = append(files, diskFile{fmt.Sprintf("run/part-%04d.bin", i), 8 << 10, 8000})
	}
	r, err := ComputeFilesystem(context.Background(), diskScan(files))
	if err != nil {
		t.Fatal(err)
	}

	if r.Total.Size != 120<<10 || !r.Total.Partial() || r.Abstain {
		t.Fatalf("total %+v, abstained %t: want 120 KiB recorded, one file unrecorded, the pattern shown", r.Total, r.Abstain)
	}
	if len(r.UncoveredBranches) != 1 || r.UncoveredBranches[0].Name != "notes" || r.UncoveredBranches[0].UnexplainedBytes != 20<<10 || r.UncoveredBranches[0].Total.Partial() {
		t.Errorf("uncovered branches = %+v, want notes/ alone, 20 KiB unexplained", r.UncoveredBranches)
	}

	b, err := Compute(context.Background(), func(emit func(string, int64) error) error {
		_, err := diskScan(files)(false, func(key string, allocated, _ int64) error { return emit(key, allocated) })
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.UncoveredBranches) != 0 {
		t.Errorf("bucket uncovered branches = %+v, want none where a length is unknown", b.UncoveredBranches)
	}

	// The summary abstains by file count, but the repeated row holds 60% of
	// the recorded space, so it counts and run/ is fully explained.
	abstained := []diskFile{
		{"run/part-0000.bin", 20 << 10, 100},
		{"run/part-0001.bin", 20 << 10, 100},
		{"run/part-0002.bin", 20 << 10, 100},
		{"alpha.txt", 10 << 10, 100},
		{"beta.md", 10 << 10, 100},
		{"gamma.csv", 10 << 10, 100},
		{"delta.json", 10 << 10, 100},
		{"lost", UnknownLength, 3},
	}
	a, err := ComputeFilesystem(context.Background(), diskScan(abstained))
	if err != nil {
		t.Fatal(err)
	}
	if a.Total.Size != 100<<10 || !a.Total.Partial() || !a.Abstain {
		t.Fatalf("total %+v, abstained %t: want 100 KiB recorded, one file unrecorded, abstained", a.Total, a.Abstain)
	}
	if i := a.StandaloneFamily(); i < 0 || a.Top[i].Measure.Size != 60<<10 {
		t.Errorf("standalone family = %d, want the run/ row of 60 KiB", i)
	}
	if len(a.UncoveredBranches) != 0 {
		t.Errorf("abstained uncovered branches = %+v, want none: the run/ row explains run/", a.UncoveredBranches)
	}
}
