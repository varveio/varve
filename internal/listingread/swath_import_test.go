// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	seekparquet "github.com/varveio/seekparquet/go"
	"github.com/varveio/swath/command"
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"

	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// wholeWalk is a listing whose walk reaches its end.
type wholeWalk struct {
	reversedInventory
}

func (inventory wholeWalk) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	summary, err := inventory.reversedInventory.Walk(ctx, request, emit)
	summary.Complete = true
	return summary, err
}

// TestImportTallyKeepsRecordedRootAllocation checks a whole Filesystem's
// root allocation when its only child has no allocation.
func TestImportTallyKeepsRecordedRootAllocation(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(t.Context(), command.ListOptions{
		Source: root, Output: directory, Metadata: "names",
	}); err != nil {
		t.Fatal(err)
	}

	// The names walk supplies a child with null allocation on every
	// platform. Describe a stat listing that only measured its root.
	// On this platform, Swath's public writer cannot emit a stat-tier row without allocation alongside
	// recorded root facts, so edit the manifest directly.
	swathtest.EditManifest(t, directory, func(manifest map[string]any) {
		swath := swathtest.Extension(manifest)
		swath["collected"].(map[string]any)["metadata"] = "stat"
		swath["root_directory"] = map[string]any{"allocated_bytes": 4096}
	})

	dataset, err := reader.OpenDir(t.Context(), directory, seekparquet.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dataset.Close()
	figures, err := walkFigures(t.Context(), dataset, 0, true, nil, "", manifestRootAllocatedBytes(dataset.Metadata()), maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.allocated == nil || *figures.allocated != 4096 || figures.leftOut.UnmeasuredEntries != 1 {
		t.Fatalf("root tally = (%v bytes allocated, %d entries left out), want (4096, 1)",
			swathtest.Deref(figures.allocated), figures.leftOut.UnmeasuredEntries)
	}
}

// A Filesystem listing's figures are a refresh's of its root: the files'
// lengths only, every entry's blocks, no whole figure when a file lacks
// its space on disk, which the tally then leaves out, and no length when
// a file it counts lacks one.
func TestImportTallyCountsAFilesystemAsARefreshDoes(t *testing.T) {
	device := uint64(7)
	length := func(entry listing.Entry, size int64) listing.Entry {
		entry.Size = &size
		return entry
	}
	link := length(measuredEntry("l", 0, &device, 1, 3, false), 9)
	link.Kind = listing.KindSymlink
	entries := []listing.Entry{
		length(measuredEntry("d/", 4096, &device, 1, 1, false), 4096),
		length(measuredEntry("d/f", 4096, &device, 1, 2, false), 5),
		link,
	}

	figures, err := tallyListing(t.Context(), wholeWalk{reversedInventory{entries: entries}}, true, int64(len(entries)), nil, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.files != 1 || figures.size == nil || *figures.size != 5 || figures.allocated == nil || *figures.allocated != 8192 || !figures.whole {
		t.Fatalf("figures = %+v (size %v, allocated %v)", figures, figures.size, figures.allocated)
	}

	figures, err = tallyListing(t.Context(), wholeWalk{reversedInventory{entries: entries}}, true, int64(len(entries))+1, nil, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.whole {
		t.Fatalf("a walk that handed on fewer rows than the parts commit: figures = %+v", figures)
	}

	unallocated := length(measuredEntry("g", 0, &device, 1, 4, false), 3)
	unallocated.AllocatedBytes = nil
	figures, err = tallyListing(t.Context(), wholeWalk{reversedInventory{entries: append(entries, unallocated)}}, true, int64(len(entries))+1, nil, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.whole {
		t.Fatalf("a file left out of the tally: figures = %+v", figures)
	}

	unsized := measuredEntry("h", 8, &device, 1, 5, false)
	figures, err = tallyListing(t.Context(), wholeWalk{reversedInventory{entries: append(entries, unsized)}}, true, int64(len(entries))+1, nil, maxLinkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.files != 2 || figures.size == nil || figures.leftOut.UnsizedFiles != 1 || !figures.whole {
		t.Fatalf("a counted file without a length: figures = %+v (size %v), want 2 files, the other's length, 1 unsized, whole", figures, figures.size)
	}
}

// A listing with more hard-linked files than a refresh remembers is
// tallied as a refresh of its root reads it, in key order, and stopped
// where the limit stops that refresh: its figures are those of the files
// before the stop, and not whole, its space on disk the lower bound that
// refresh publishes without the file 0, whose space it cannot read, and
// their length that of the others once the file 00, which has none, is
// counted. The
// walk out of key order would stop elsewhere: at a, having counted d, c
// and b.
func TestImportTallyStopsAtTheLinkLimitAsARefreshDoes(t *testing.T) {
	linkedFiles := 2

	device := uint64(7)
	length := func(entry listing.Entry, size int64) listing.Entry {
		entry.Size = &size
		return entry
	}
	unmeasured := length(measuredEntry("0", 0, &device, 1, 9, false), 16)
	unmeasured.AllocatedBytes = nil
	entries := []listing.Entry{
		unmeasured,
		length(measuredEntry("a", 10, &device, 2, 1, false), 1),
		length(measuredEntry("b", 100, &device, 2, 2, false), 2),
		length(measuredEntry("c", 1000, &device, 2, 3, false), 4),
		length(measuredEntry("d", 10000, &device, 1, 4, false), 8),
	}

	figures, err := tallyListing(t.Context(), wholeWalk{reversedInventory{entries: entries}}, true, int64(len(entries)), nil, linkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.files != 2 || figures.size == nil || *figures.size != 3 || figures.allocated == nil || *figures.allocated != 110 || figures.whole {
		t.Fatalf("figures = %+v (size %v, allocated %v), want 2 files, 3 bytes long, 110 on disk, not whole", figures, figures.size, figures.allocated)
	}

	unsized := measuredEntry("00", 5, &device, 1, 8, false)
	entries = append(entries[:1], append([]listing.Entry{unsized}, entries[1:]...)...)
	figures, err = tallyListing(t.Context(), wholeWalk{reversedInventory{entries: entries}}, true, int64(len(entries)), nil, linkedFiles)
	if err != nil {
		t.Fatal(err)
	}
	if figures.files != 3 || figures.size == nil || *figures.size != 3 || figures.leftOut.UnsizedFiles != 1 || figures.allocated == nil || *figures.allocated != 115 || figures.whole {
		t.Fatalf("figures = %+v (size %v, allocated %v), want 3 files, 3 bytes long with 1 unsized, 115 on disk, not whole", figures, figures.size, figures.allocated)
	}
}

// canceledAtTheLimit is a listing whose context is canceled while its
// key-order walk's last batch is tallied, as swath's walk then returns
// the tally's error and not the cancellation.
type canceledAtTheLimit struct {
	wholeWalk
	cancel context.CancelFunc
}

func (inventory canceledAtTheLimit) Walk(ctx context.Context, request listing.WalkRequest, emit func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	return inventory.wholeWalk.Walk(ctx, request, func(batch listing.WalkBatch) error {
		err := emit(batch)
		if request.Workers == 1 && err != nil {
			inventory.cancel()
		}
		return err
	})
}

// A tally whose context is canceled as the link limit stops it is
// canceled, not settled with the figures taken before the stop.
func TestImportTallyAtTheLinkLimitHonorsCancellation(t *testing.T) {
	linkedFiles := 1

	device := uint64(7)
	entries := []listing.Entry{
		measuredEntry("a", 10, &device, 2, 1, false),
		measuredEntry("b", 100, &device, 2, 2, false),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	inventory := canceledAtTheLimit{wholeWalk{reversedInventory{entries: entries}}, cancel}
	figures, err := tallyListing(ctx, inventory, true, int64(len(entries)), nil, linkedFiles)
	if ctx.Err() == nil {
		t.Fatal("the key-order walk never met the limit")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("tally = %+v, %v, want context.Canceled", figures, err)
	}
}

// TestManagedListingLeftNothingOutOnlyByAnEmptyExclusionList reads the
// same complete listing with omitted, null, empty or nonempty exclusions.
// A real managed run verifies the exception for its own output key, read
// through ReadFolderListing as the lister reads its workspace; that the
// lister reads it so is listingrun's TestManagedListingReadsItsWorkspace.
func TestManagedListingLeftNothingOutOnlyByAnEmptyExclusionList(t *testing.T) {
	root := t.TempDir()
	source, err := filesystemInventorySource(fileuri.FromPath(root), true)
	if err != nil {
		t.Fatal(err)
	}

	for _, filtered := range []bool{false, true} {
		for _, test := range []struct {
			name       string
			exclusions any
			omitted    bool
			full       bool
		}{
			{"omitted", nil, true, false},
			{"null", nil, false, false},
			{"empty", []any{}, false, true},
			{"naming one", []any{"run/"}, false, false},
		} {
			dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
			swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
				coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
				if filtered {
					coverage["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
				}
				coverage["exclusions"] = test.exclusions
				if test.omitted {
					delete(coverage, "exclusions")
				}
			})

			opened, release, err := openFolderImport(t.Context(), dataset, seekparquet.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			read, err := readOpenedListing(t.Context(), opened, source, dataset, true, nil, maxLinkedFiles)
			release()
			if err != nil || read.Full != test.full {
				t.Errorf("kept to one filesystem %t, exclusions %s: full = %t (%v), want %t", filtered, test.name, read.Full, err, test.full)
			}
		}
	}
	t.Run("managed run inside the root", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		workspace, err := swathlist.OpenWorkspace(root, "inventories", "fs_one")
		if err != nil {
			t.Fatal(err)
		}
		defer workspace.Close()
		files := workspace.Files("inv_two")
		if err := workspace.MakeFolder(files); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "sibling"), []byte("hello"), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Chdir(filepath.Dir(files.Folder()))
		run := swathlist.FilesystemListing(root)
		run.Output = files.FolderName()
		var log bytes.Buffer
		if code := swathlist.RunListing(t.Context(), run, io.Discard, &log); code != 0 {
			t.Fatalf("listing exited %d: %s", code, &log)
		}

		locator := storage.FormatFilesystemLocator(root)
		binding, err := storage.NewFilesystemRefreshBinding(locator)
		if err != nil {
			t.Fatal(err)
		}
		readFolder := func() (storage.ImportedListing, error) {
			open := func() (*os.Root, error) { return workspace.OpenFolder(files) }
			return readFolderListing(t.Context(), binding, open, nil, nil, nil)
		}
		read, err := readFolder()
		if err != nil || !read.Full || read.FileCount != 1 || read.SizeBytes == nil || *read.SizeBytes != 5 {
			t.Fatalf("settled own output exclusion: full = %t, files = %d, size = %v, err = %v", read.Full, read.FileCount, read.SizeBytes, err)
		}

		dataset := files.Folder()
		source, err := filesystemInventorySource(locator, true)
		if err != nil {
			t.Fatal(err)
		}
		t.Run("rows and version", func(t *testing.T) {
			opened, release, err := openFolderImport(t.Context(), dataset, seekparquet.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			rows, err := swathsource.OpenInventory(opened.dataset)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			const outputKey = "inventories/fs_one/inv_two/"
			_, err = rows.Walk(t.Context(), listing.WalkRequest{}, func(batch listing.WalkBatch) error {
				for _, entry := range batch.Entries {
					if strings.HasPrefix(string(entry.Key), outputKey) {
						t.Errorf("the listing contains its output key or descendant %q", entry.Key)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			imported, err := readOpenedListing(t.Context(), opened, source, "", true, nil, maxLinkedFiles)
			if err != nil || imported.Full {
				t.Errorf("imported listing full = %t (%v), want truncated", imported.Full, err)
			}

			handle := storage.InventoryHandleRecord{Managed: true, Location: dataset}
			measure := versionMeasure{capture: &versionCapture{source: source, handle: handle}, next: opened.dataset, metadata: opened.Metadata()}
			var figures versionFigures
			if err := measure.walkTotals(t.Context(), &figures); err != nil || figures.coverage != storage.InventoryCoverageFull {
				t.Errorf("version recount coverage = %s (%v), want full", figures.coverage, err)
			}
		})

		swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
			coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
			coverage["complete"], coverage["unreadable"] = false, 1
		})
		read, err = readFolder()
		if err != nil || read.Full || read.UnreadEntriesOnly == nil || *read.UnreadEntriesOnly != 1 {
			t.Errorf("with an unread entry: full = %t, unread only = %v, err = %v", read.Full, read.UnreadEntriesOnly, err)
		}

		swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
			coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
			coverage["complete"], coverage["unreadable"] = true, 0
			coverage["exclusions"] = append(coverage["exclusions"].([]any), "unrelated/")
			coverage["own_output_exclusions"] = append(coverage["own_output_exclusions"].([]any), "unrelated/")
		})
		read, err = readFolder()
		if err != nil || read.Full {
			t.Errorf("with an unrelated exclusion: full = %t (%v), want truncated", read.Full, err)
		}
	})
}

func TestManagedListingChecksVolumeIDWithoutDevice(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	locator := storage.FormatFilesystemLocator(root)
	registration, err := (localfs.Inspector{}).InspectFilesystem(locator)
	if err != nil {
		t.Fatal(err)
	}
	if registration.CurrentLocator != locator {
		t.Fatalf("canonical locator = %q, want %q", registration.CurrentLocator, locator)
	}

	source, err := filesystemInventorySource(registration.CurrentLocator, true)
	if err != nil {
		t.Fatal(err)
	}
	if source.root != root {
		t.Fatalf("settlement source root = %q, want native root %q", source.root, root)
	}

	dataset := swathtest.LocalAt(t, swathtest.LocalEntries, root)
	swathtest.EditManifest(t, dataset, func(manifest map[string]any) {
		coverage := swathtest.Extension(manifest)["coverage"].(map[string]any)
		coverage["filters"] = []any{map[string]any{"filter": "one_file_system", "value": nil}}
		coverage["exclusions"] = []any{}
	})
	opened, release, err := openFolderImport(t.Context(), dataset, seekparquet.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	recorded := &storage.VolumeID{Kind: swathlocal.VolumeIDWindowsVolumeGUID, Value: "11111111-1111-4111-8111-111111111111"}
	different := &storage.VolumeID{Kind: recorded.Kind, Value: "22222222-2222-4222-8222-222222222222"}
	for _, test := range []struct {
		name string
		live *storage.VolumeID
		full bool
	}{
		{name: "different ID", live: different},
		{name: "absent ID", full: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			probed := false
			probe := rootVolumeReader{
				device: func(*os.File) (uint64, bool) { return 0, false },
				id: func(_ context.Context, opened *os.File) (*storage.VolumeID, error) {
					probed = true
					openedInfo, err := opened.Stat()
					if err != nil {
						t.Fatal(err)
					}
					if !os.SameFile(info, openedInfo) {
						t.Fatalf("settlement probed a directory other than %q", root)
					}
					return test.live, nil
				},
			}
			read, err := readOpenedListingWith(t.Context(), opened, source, dataset, true, recorded, maxLinkedFiles, probe)
			if !probed {
				t.Fatalf("settlement did not probe native root %q", root)
			}
			if err != nil || read.Full != test.full || read.UnreadEntriesOnly != nil {
				t.Fatalf("coverage with unknown device: full = %t, unread entries only = %v, error = %v, want full = %t, no unread count and no error",
					read.Full, read.UnreadEntriesOnly, err, test.full)
			}
		})
	}
}

// TestExternalInventoryReadsFirstManifestWithMalformedCurrent opens the
// first manifest on import and again when reopening the recorded listing.
func TestExternalInventoryReadsFirstManifestWithMalformedCurrent(t *testing.T) {
	directory := swathtest.Copy(t, swathtest.Dataset(t, swathtest.LocalEntries))
	manifest, err := os.ReadFile(filepath.Join(directory, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "CURRENT"), []byte("malformed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	opened, release, err := openFolderImport(t.Context(), directory, seekparquet.Limits{})
	if err != nil {
		t.Fatalf("import manifest.json beside malformed CURRENT: %v", err)
	}
	digest := ManifestSHA256(opened.dataset.Metadata())
	release()
	if want := fmt.Sprintf("%x", sha256.Sum256(manifest)); digest != want {
		t.Fatalf("import manifest digest = %q, want %q", digest, want)
	}

	handle := storage.InventoryHandleRecord{Location: directory, ManifestSHA256: digest}
	reopened, err := openRecordedDataset(t.Context(), handle, nil, DatasetReads{})
	if err != nil {
		t.Fatalf("reopen manifest.json beside malformed CURRENT: %v", err)
	}
	defer reopened.Close()
}

// TestStatedFiguresRequiresManifestRowsAreFiles verifies that statedFigures
// only accepts schemas whose manifest row count equals the count of regular
// files or current objects, and that remote importFigures walks rows when
// ManifestRowsAreFiles is false rather than counting directories and links as
// files.
func TestStatedFiguresRequiresManifestRowsAreFiles(t *testing.T) {
	part := []seekparquet.PartEntry{{Rows: 5}}
	for _, tc := range []struct {
		schema reader.SchemaID
		wantOK bool
	}{
		{reader.S3ObjectsV1, true},
		{reader.GCSObjectsV1, true},
		{reader.AzureObjectsV1, true},
		{reader.VercelObjectsV1, true},
		{reader.S3VersionsV1, false},
		{reader.GCSGenerationsV1, false},
		{reader.AzureVersionsV1, false},
		{reader.LocalV1, false},
		{reader.HDFSEntriesV1, false},
		{reader.ExternalV1, false},
		{"swath/unknown/v1", false},
	} {
		t.Run(string(tc.schema), func(t *testing.T) {
			meta := reader.Metadata{
				SchemaID: tc.schema,
				Manifest: seekparquet.Metadata{Parts: part},
			}
			figures, ok := statedFigures(meta)
			if ok != tc.wantOK {
				t.Fatalf("statedFigures(%s) ok = %t, want %t (figures %+v)", tc.schema, ok, tc.wantOK, figures)
			}
			if ok && figures.files != 5 {
				t.Errorf("statedFigures(%s).files = %d, want 5", tc.schema, figures.files)
			}
		})
	}

	t.Run("remote importFigures walks rows when ManifestRowsAreFiles is false", func(t *testing.T) {
		directory := swathtest.Dataset(t, swathtest.LocalEntries)
		swathtest.ServeS3(t, directory)

		opened, release, err := openImportListing(t.Context(), "s3://datasets/run/", seekparquet.Limits{})
		if err != nil {
			t.Fatal(err)
		}
		defer release()

		manifest := importedManifest{
			taken:    true,
			metadata: opened.dataset.Metadata(),
			source:   inventorySource{kind: "tree", schema: reader.LocalV1},
		}
		figures, err := opened.importFigures(t.Context(), manifest, filesystemImportScope{}, maxLinkedFiles, rootVolumeReader{})
		if err != nil {
			t.Fatalf("importFigures() = %v", err)
		}
		// LocalEntries commits 12 rows (6 regular files summing to 5+10+100+3+2+9=129
		// logical bytes, 4 directories, 1 symlink, 1 fifo). Walking counts only
		// the 6 regular files and sums their logical sizes instead of taking
		// statedFigures' 12 rows with nil size.
		const wantBytes int64 = 5 + 10 + 100 + 3 + 2 + 9
		if figures.entries != 12 || figures.files != 6 || figures.size == nil || *figures.size != wantBytes || !figures.whole {
			t.Fatalf("importFigures() = %+v (size %v), want 12 entries, 6 files, size %d, whole",
				figures, swathtest.Deref(figures.size), wantBytes)
		}
	})
}

// TestImportTallyHandlesKindHardlink verifies that listing.KindHardlink is
// visible in entry counts without adding regular files, logical bytes, or
// triggering errors in tallyListing and countNames.
func TestImportTallyHandlesKindHardlink(t *testing.T) {
	device := uint64(7)
	zero := int64(0)
	fileSize := int64(123)
	fileAlloc := int64(4096)
	one := uint32(1)
	inode := uint64(10)

	entries := []listing.Entry{
		{Key: []byte("d/"), Kind: listing.KindDir, AllocatedBytes: &fileAlloc, Device: &device, Links: &one, Inode: new(uint64(9))},
		{Key: []byte("d/file"), Kind: listing.KindFile, Size: &fileSize, AllocatedBytes: &fileAlloc, Device: &device, Links: &one, Inode: &inode},
		{Key: []byte("d/hardlink"), Kind: listing.KindHardlink, Size: &zero, LinkTarget: []byte("d/file")},
	}

	figures, err := tallyListing(t.Context(), wholeWalk{reversedInventory{entries: entries}}, true, int64(len(entries)), nil, maxLinkedFiles)
	if err != nil {
		t.Fatalf("tallyListing(filesystem) = %v", err)
	}
	if figures.files != 1 || figures.size == nil || *figures.size != 123 || figures.allocated == nil || *figures.allocated != 8192 || !figures.whole {
		t.Fatalf("tallyListing(filesystem) = %+v (size %v, allocated %v), want 1 file, size 123, allocated 8192, whole",
			figures, swathtest.Deref(figures.size), swathtest.Deref(figures.allocated))
	}

	treeEntries := []listing.Entry{
		{Key: []byte("d/"), Kind: listing.KindDir},
		{Key: []byte("d/file"), Kind: listing.KindFile, Size: &fileSize},
		{Key: []byte("d/unsized"), Kind: listing.KindFile},
		{Key: []byte("d/symlink"), Kind: listing.KindSymlink, LinkTarget: []byte("d/file")},
		{Key: []byte("d/hardlink"), Kind: listing.KindHardlink, Size: &zero, LinkTarget: []byte("d/file")},
	}
	treeFigures, err := tallyListing(t.Context(), wholeWalk{reversedInventory{entries: treeEntries}}, false, int64(len(treeEntries)), nil, maxLinkedFiles)
	if err != nil {
		t.Fatalf("tallyListing(tree) = %v", err)
	}
	if treeFigures.entries != 5 || treeFigures.files != 2 || treeFigures.size == nil || *treeFigures.size != 123 ||
		treeFigures.leftOut != (storage.LeftOut{UnsizedFiles: 1}) || !treeFigures.whole {
		t.Fatalf("tallyListing(tree) = %+v (size %v), want 5 entries, 2 files, size 123, 1 unsized file, 0 unmeasured, whole",
			treeFigures, swathtest.Deref(treeFigures.size))
	}

	nameFigures, err := countNames(t.Context(), wholeWalk{reversedInventory{entries: entries}}, int64(len(entries)), false)
	if err != nil {
		t.Fatalf("countNames() = %v", err)
	}
	if nameFigures.files != 1 || !nameFigures.whole {
		t.Fatalf("countNames() = %+v, want 1 file, whole", nameFigures)
	}
}
