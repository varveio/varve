// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/testtemp"
)

// TestWindowsLiveReadKeepsHeldRoot exercises held-root browse and walk through the live adapter.
func TestWindowsLiveReadKeepsHeldRoot(t *testing.T) {
	ctx := context.Background()
	parent := t.TempDir()
	rootPath := filepath.Join(parent, "root")
	relative := strings.Repeat("ordinary-long-component/", 12)
	deep := filepath.Join(rootPath, filepath.FromSlash(relative))
	outside := filepath.Join(parent, "outside")
	for _, path := range []string{deep, outside} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(deep, "inside"), filepath.Join(outside, "escape")} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(deep, "inside"), filepath.Join(deep, "second")); err != nil {
		t.Fatal(err)
	}
	updated := strings.Repeat("changed through the second name", 512)
	if err := os.WriteFile(filepath.Join(deep, "second"), []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("cmd.exe", "/c", "mklink", "/J", filepath.Join(rootPath, "junction"), outside).CombinedOutput(); err != nil {
		t.Fatalf("make junction: %v: %s", err, output)
	}

	root, err := OpenDirectory(ctx, rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	lister, err := swathsource.Open(ctx, swathsource.Request{Root: root})
	if err != nil {
		t.Fatalf("open held lister: %v", err)
	}
	defer lister.Close()

	if err := os.Rename(rootPath, filepath.Join(parent, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(rootPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "replacement"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	page, err := lister.Page(ctx, listing.PageRequest{Prefix: []byte(relative), Limit: 1})
	if err != nil || len(page.Entries) != 1 || string(page.Entries[0].Key) != relative+"inside" {
		t.Fatalf("deep page after rename = %+v, %v", page, err)
	}
	if _, err := lister.Page(ctx, listing.PageRequest{Prefix: []byte("junction/"), Limit: 1}); !errors.Is(err, listing.ErrNotDirectory) {
		t.Fatalf("page through junction = %v, want ErrNotDirectory", err)
	}
	var inode *uint64
	files := 0
	_, err = lister.Walk(ctx, listing.WalkRequest{}, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			if entry.Kind != listing.KindFile {
				continue
			}
			key := string(entry.Key)
			if key != relative+"inside" && key != relative+"second" {
				t.Errorf("walk reached unexpected file %q", key)
			}
			if entry.Size == nil || *entry.Size != int64(len(updated)) {
				t.Errorf("walk entry %q did not report the current hard-link size: %+v", key, entry)
			}
			if entry.Device == nil || entry.Inode == nil || entry.Links == nil || *entry.Links != 2 || entry.AllocatedBytes == nil {
				t.Errorf("walk entry %q is missing allocation or hard-link identity: %+v", key, entry)
			} else if inode == nil {
				inode = entry.Inode
			} else if *inode != *entry.Inode {
				t.Errorf("two names of the same file had different IDs")
			}
			files++
		}
		return nil
	})
	if err != nil || files != 2 {
		t.Fatalf("walk after rename found %d files: %v", files, err)
	}

	found, err := lister.Lookup(ctx, []byte("replacement"))
	if err != nil || found.State != listing.LookupAbsent {
		t.Fatalf("lookup in replacement = %+v, %v", found, err)
	}
}

// TestWindowsLiveRootFacts checks that a held NTFS root supplies both required facts.
func TestWindowsLiveRootFacts(t *testing.T) {
	root, err := OpenDirectory(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	facts, err := swathlocal.ReadRootFacts(t.Context(), root)
	if err != nil || facts.Device == nil || facts.AllocatedBytes == nil || *facts.AllocatedBytes < 0 {
		t.Fatalf("held root facts = %+v, %v, want a volume and known allocation", facts, err)
	}
}

// TestWindowsLiveRefreshMeasuresOutsideTargetLinkItself checks both the link
// row and the root observation that consumes it.
func TestWindowsLiveRefreshMeasuresOutsideTargetLinkItself(t *testing.T) {
	ctx := t.Context()
	rootDisk := testtemp.NewDisk(t)
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.bin")
	const outsideSize = 1 << 20
	if err := os.WriteFile(outside, make([]byte, outsideSize), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(rootDisk.Path, "link")
	testtemp.Symlink(t, outside, link)
	testtemp.Unreadable(t, outside)
	testtemp.UnreadableTree(t, outsideDir, outside)

	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	linkFile := os.NewFile(uintptr(handle), link)
	defer linkFile.Close()

	linkFacts, err := liveFileMetadata(handle)
	if err != nil {
		t.Fatal(err)
	}
	linkOwn, err := swathlocal.ReadRootFacts(ctx, linkFile)
	if err != nil {
		t.Fatal(err)
	}
	linkAllocation := linkOwn.AllocatedBytes
	if linkFacts.Mode != modeSymlink || linkFacts.Size == outsideSize || linkAllocation == nil || *linkAllocation >= outsideSize {
		t.Fatalf("fixture link must have its own size and known allocation: %+v, allocation %v", linkFacts, linkAllocation)
	}

	root, err := OpenDirectory(ctx, rootDisk.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	rootFacts, err := swathlocal.ReadRootFacts(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	rootAllocation := rootFacts.AllocatedBytes
	if rootAllocation == nil {
		t.Fatal("root allocation is unknown")
	}

	lister, err := swathsource.Open(ctx, swathsource.Request{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	defer lister.Close()

	rows := 0
	_, err = lister.Walk(ctx, listing.WalkRequest{}, func(batch listing.WalkBatch) error {
		for _, row := range batch.Entries {
			rows++
			if string(row.Key) != "link" || row.Kind != listing.KindSymlink {
				t.Fatalf("walk reached unexpected row %q of kind %v", row.Key, row.Kind)
			}
			if row.Size == nil || *row.Size != linkFacts.Size || row.AllocatedBytes == nil || *row.AllocatedBytes != *linkAllocation {
				t.Fatalf("walk row %q did not report the link's own size %d and allocation %d: %+v",
					row.Key, linkFacts.Size, *linkAllocation, row)
			}
		}
		return nil
	})
	if err != nil || rows != 1 {
		t.Fatalf("walk returned %d rows: %v", rows, err)
	}

	source, err := NewSource("test").Bind(rootDisk.Address.String())
	if err != nil {
		t.Fatal(err)
	}
	results, err := source.ObserveMany(ctx, observation.Target{}, []string{"", "link"}, observation.Limits{})
	if err != nil || len(results) != 2 {
		t.Fatalf("root refresh returned %d results: %v", len(results), err)
	}
	if link := results[1]; link.Path != "link" || !link.Meaningful || link.Result.Kind != observation.KindSymlink {
		t.Fatalf("registered link refresh = %+v, want symbolic link", link)
	}

	result := results[0]
	stats := result.Result.Stats
	if !result.Meaningful || result.Result.Coverage != observation.CoverageFull || result.Result.Exclusions.Symlink != 1 ||
		stats == nil || stats.Count != 0 || stats.SizeBytes == nil || *stats.SizeBytes != 0 ||
		stats.UnmeasuredEntries != 0 || stats.Bytes != *rootAllocation+*linkAllocation {
		t.Fatalf("root refresh = %+v, stats = %+v, want full coverage and only the root and link allocation", result, stats)
	}
}
