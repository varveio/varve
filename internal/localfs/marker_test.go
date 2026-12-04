// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/testtemp"
)

const markerFilesystemID = "fs_00000000000000000000"

// topsAt is a locator that takes every directory in tops for the top of a
// mount and every other one for a folder inside the mount at "/".
func topsAt(tops ...string) OpenedLocator {
	return func(_ context.Context, _ *os.File, directory string) (mounts.Location, error) {
		for _, top := range tops {
			if directory == top {
				return mounts.Location{Point: top, Mount: top}, nil
			}
		}
		return mounts.Location{Point: "/", Path: strings.TrimPrefix(directory, "/"), Mount: "/"}, nil
	}
}

func TestParseMarkerContentAcceptsOnlyOneQualifiedID(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    string
	}{
		{name: "exact", content: markerFilesystemID, want: markerFilesystemID},
		{name: "trailing newline and spaces", content: markerFilesystemID + "  \n", want: markerFilesystemID},
		{name: "leading blank line", content: "\n" + markerFilesystemID + "\n", want: markerFilesystemID},
		{name: "uppercase payload", content: "FS_01000000000000000000\n", want: "fs_01000000000000000000"},
		{name: "empty", content: ""},
		{name: "blank lines only", content: "\n \n"},
		{name: "unqualified id", content: "00000000000000000000\n"},
		{name: "bucket id", content: "bk_00000000000000000000\n"},
		{name: "leading content", content: "  " + markerFilesystemID + "\n"},
		{name: "second non-empty line", content: markerFilesystemID + "\nextra\n"},
		{name: "oversized", content: markerFilesystemID + "\n" + strings.Repeat("\n", markerReadLimit)},
	} {
		t.Run(test.name, func(t *testing.T) {
			id, ok := parseMarkerContent([]byte(test.content))
			if test.want == "" {
				if ok {
					t.Fatalf("parsed %q = %q, want a parse failure", test.content, id)
				}
				return
			}
			if !ok || id != test.want {
				t.Fatalf("parsed %q = (%q, %t)", test.content, id, ok)
			}
		})
	}
}

func TestReadTopReadsTheMarkerOnlyAtTheTopOfAMount(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "copy")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	writeMarkerFile(t, folder, markerFilesystemID)
	disk := MarkerDisk{Locate: topsAt(root)}

	top, err := disk.ReadTop(context.Background(), folder)
	if err != nil || top.Top() || top.State != storage.MarkerAbsent || top.ID != "" {
		t.Fatalf("a marker in a plain folder = (%+v, %v), want it unread", top, err)
	}

	top, err = disk.ReadTop(context.Background(), root)
	if err != nil || !top.Top() || top.State != storage.MarkerAbsent {
		t.Fatalf("a top with no marker = (%+v, %v), want absent", top, err)
	}

	writeMarkerFile(t, root, markerFilesystemID)
	top, err = disk.ReadTop(context.Background(), root)
	if err != nil || top.State != storage.MarkerNamed || top.ID != markerFilesystemID {
		t.Fatalf("a marked top = (%+v, %v)", top, err)
	}

	opened, err := disk.OpenTop(context.Background(), root)
	if err != nil {
		t.Fatalf("open a marked top: %v", err)
	}
	defer opened.Close()
	if id := opened.Marker().ID; id != markerFilesystemID {
		t.Fatalf("OpenTop marker ID = %q, want %q", id, markerFilesystemID)
	}
}

func TestReadTopClassifiesUnreadableMarkers(t *testing.T) {
	for _, test := range []struct {
		name  string
		write func(t *testing.T, root string)
	}{
		{name: "symlink", write: func(t *testing.T, root string) {
			target := filepath.Join(root, "identity")
			if err := os.WriteFile(target, []byte(markerFilesystemID+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			testtemp.Symlink(t, target, filepath.Join(root, MarkerName))
		}},
		{name: "directory", write: func(t *testing.T, root string) {
			if err := os.Mkdir(filepath.Join(root, MarkerName), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unparsable", write: func(t *testing.T, root string) {
			writeMarkerFile(t, root, "not an id")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			test.write(t, root)

			top, err := MarkerDisk{Locate: topsAt(root)}.ReadTop(context.Background(), root)
			if err != nil || top.State != storage.MarkerUnreadable || top.Problem == nil {
				t.Fatalf("read = (%+v, %v), want an unreadable marker", top, err)
			}
		})
	}
}

func TestReadTopTellsAnUninspectedMarkerFromAnAbsentOne(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, MarkerName), []byte(markerFilesystemID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testtemp.Unreadable(t, filepath.Join(root, MarkerName))

	top, err := MarkerDisk{Locate: topsAt(root)}.ReadTop(context.Background(), root)
	if err != nil || top.State != storage.MarkerNotInspected || top.Problem == nil {
		t.Fatalf("a marker that cannot be read = (%+v, %v), want not inspected", top, err)
	}
}

func TestReadTopReportsAMissingDirectoryAsUnreachable(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")

	_, err := MarkerDisk{Locate: topsAt(missing)}.ReadTop(context.Background(), missing)
	if !errors.Is(err, storage.ErrDirectoryUnreachable) {
		t.Fatalf("missing directory = %v, want ErrDirectoryUnreachable", err)
	}
}

func TestCreateMarkerIsExclusiveAndOnlyAtATop(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	disk := MarkerDisk{Locate: topsAt(root)}

	if _, err := disk.CreateMarker(context.Background(), folder, "", markerFilesystemID); !errors.Is(err, storage.ErrNotMountTop) {
		t.Fatalf("a write in a plain folder = %v, want ErrNotMountTop", err)
	}
	if _, err := os.Lstat(filepath.Join(folder, MarkerName)); !os.IsNotExist(err) {
		t.Fatalf("a plain folder holds a marker after the refusal: %v", err)
	}

	top, err := disk.CreateMarker(context.Background(), root, "", markerFilesystemID)
	if err != nil || top.ID != markerFilesystemID {
		t.Fatalf("first write = (%+v, %v)", top, err)
	}
	content, err := os.ReadFile(filepath.Join(root, MarkerName))
	if err != nil || string(content) != markerFilesystemID+"\n" {
		t.Fatalf("written marker = (%q, %v)", content, err)
	}

	other := "fs_01000000000000000000"
	top, err = disk.CreateMarker(context.Background(), root, "", other)
	if !errors.Is(err, storage.ErrMarkerExists) || top.ID != markerFilesystemID {
		t.Fatalf("second write = (%+v, %v), want ErrMarkerExists naming the first", top, err)
	}
	content, err = os.ReadFile(filepath.Join(root, MarkerName))
	if err != nil || string(content) != markerFilesystemID+"\n" {
		t.Fatalf("marker after a refused write = (%q, %v)", content, err)
	}
}

// TestCreateMarkerShowsItsNameOnlyWhenComplete stops a marker write after
// its file is written and before it takes the marker's name: the name does
// not exist yet and the complete marker, already synced, is staged, so a
// process killed there leaves nothing a later read takes for a marker.
// The top is synced once the marker has its name. A writer that takes the
// name first keeps it, and nothing staged stays.
func TestCreateMarkerShowsItsNameOnlyWhenComplete(t *testing.T) {
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}
	marker := filepath.Join(root, MarkerName)
	t.Cleanup(func() { beforeMarkerPublish = nil })
	syncs := recordSyncs(t)

	paused := false
	beforeMarkerPublish = func(staged string) {
		paused = true
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			t.Errorf("the marker's name exists before it is complete: %v", err)
		}
		content, err := readStagedMarker(t, root, staged)
		if err != nil || string(content) != markerFilesystemID+"\n" {
			t.Errorf("staged marker = (%q, %v), want it complete", content, err)
		}
		if got := strings.Join(*syncs, ","); got != "file" {
			t.Errorf("syncs before the marker takes its name = %q, want the file's only", got)
		}
	}
	if _, err := disk.CreateMarker(context.Background(), root, "", markerFilesystemID); err != nil {
		t.Fatal(err)
	}
	if !paused {
		t.Fatal("the marker took its name without a complete staged file first")
	}
	wantSyncs := "file,directory"
	if runtime.GOOS == "windows" {
		wantSyncs = "file,file"
	}
	if got := strings.Join(*syncs, ","); got != wantSyncs {
		t.Fatalf("syncs of a written marker = %q, want %q", got, wantSyncs)
	}
	assertOnlyMarker(t, root, markerFilesystemID)

	other := t.TempDir()
	disk = MarkerDisk{Locate: topsAt(other)}
	beforeMarkerPublish = func(string) { writeMarkerFile(t, other, "fs_01000000000000000000") }
	top, err := disk.CreateMarker(context.Background(), other, "", markerFilesystemID)
	if !errors.Is(err, storage.ErrMarkerExists) || top.ID != "fs_01000000000000000000" {
		t.Fatalf("a write that loses the name = (%+v, %v), want ErrMarkerExists naming the winner", top, err)
	}
	assertOnlyMarker(t, other, "fs_01000000000000000000")
}

// TestCreateMarkerNeverPublishesASwappedFile replaces the staged marker,
// between its write and its publication, with a file naming another
// Filesystem, as another user who may write the top of a mount could
// replace a temporary file there: the substitute never takes the marker's
// name, and nothing staged stays behind.
func TestCreateMarkerNeverPublishesASwappedFile(t *testing.T) {
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}
	t.Cleanup(func() { beforeMarkerPublish = nil })

	substituteID := "fs_01000000000000000000"
	beforeMarkerPublish = func(staged string) {
		substitute := filepath.Join(root, "substitute")
		if err := os.WriteFile(substitute, []byte(substituteID+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Root.Rename can replace the staged file while its handle is open.
		top, err := os.OpenRoot(root)
		if err != nil {
			t.Fatal(err)
		}
		defer top.Close()
		if err := top.Rename("substitute", staged); err != nil {
			t.Fatal(err)
		}
	}
	_, err := disk.CreateMarker(context.Background(), root, "", markerFilesystemID)

	content, readErr := os.ReadFile(filepath.Join(root, MarkerName))
	if readErr == nil && string(content) == substituteID+"\n" {
		t.Fatalf("the substituted file was published as the marker (CreateMarker = %v)", err)
	}
	if runtime.GOOS != "windows" {
		if err == nil || errors.Is(err, storage.ErrMarkerExists) {
			t.Fatalf("a write whose staged file was replaced = %v, want a failure", err)
		}
		if !os.IsNotExist(readErr) {
			t.Fatalf("a marker was published after the staged file was replaced: (%q, %v)", content, readErr)
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("the top holds %v (%v) after the refused write, want nothing", entries, err)
		}
	}
}

// TestCreateMarkerStagesInAPrivateDirectory requires the staged marker to
// be in a directory of its own in the top that no one else may write, so
// another user who may write the top cannot replace it.
func TestCreateMarkerStagesInAPrivateDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows publishes through the handle held open instead")
	}
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}
	t.Cleanup(func() { beforeMarkerPublish = nil })

	beforeMarkerPublish = func(staged string) {
		directory := filepath.Dir(staged)
		if directory == "." || filepath.Dir(directory) != "." {
			t.Errorf("staged at %s, want a directory of its own in the top", staged)
			return
		}
		info, err := os.Lstat(filepath.Join(root, directory))
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("staging directory = (%v, %v), want a directory with mode 0700", info, err)
		}
	}
	if _, err := disk.CreateMarker(context.Background(), root, "", markerFilesystemID); err != nil {
		t.Fatal(err)
	}
	assertOnlyMarker(t, root, markerFilesystemID)
}

// recordSyncs records each sync of a marker's file and directory, which
// still happen, in the order they happen.
func recordSyncs(t *testing.T) *[]string {
	t.Helper()
	var syncs []string
	file, directory := syncFile, syncDirectory
	t.Cleanup(func() { syncFile, syncDirectory = file, directory })

	syncFile = func(opened *os.File) error {
		syncs = append(syncs, "file")
		return file(opened)
	}
	syncDirectory = func(fd int) error {
		syncs = append(syncs, "directory")
		return directory(fd)
	}
	return &syncs
}

// TestSyncMarkerSyncsOnlyTheMarkerItNames syncs a marker found in place,
// its file and then its directory, and refuses one naming another
// Filesystem without syncing anything.
func TestSyncMarkerSyncsOnlyTheMarkerItNames(t *testing.T) {
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}
	ctx := context.Background()
	syncs := recordSyncs(t)

	if err := disk.SyncMarker(ctx, root, markerFilesystemID); err == nil {
		t.Fatal("a sync where there is no marker succeeded")
	}
	writeMarkerFile(t, root, "fs_01000000000000000000")
	if err := disk.SyncMarker(ctx, root, markerFilesystemID); !errors.Is(err, storage.ErrMarkerChanged) {
		t.Fatalf("a sync of a marker naming another Filesystem = %v, want ErrMarkerChanged", err)
	}
	if len(*syncs) != 0 {
		t.Fatalf("syncs of refused markers = %v, want none", *syncs)
	}

	writeMarkerFile(t, root, markerFilesystemID)
	if err := disk.SyncMarker(ctx, root, markerFilesystemID); err != nil {
		t.Fatal(err)
	}
	wantSyncs := "file,directory"
	if runtime.GOOS == "windows" {
		wantSyncs = "file"
	}
	if got := strings.Join(*syncs, ","); got != wantSyncs {
		t.Fatalf("syncs of a found marker = %q, want %q", got, wantSyncs)
	}
}

// TestMarkerWhoseDirectorySyncFailsIsNotAdopted publishes a marker whose
// directory sync answers EINVAL, so its name may not last a power loss,
// and requires the retry that finds it there to fail its sync too rather
// than take it for written.
func TestMarkerWhoseDirectorySyncFailsIsNotAdopted(t *testing.T) {
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}
	ctx := context.Background()
	flush := syncPublishedMarker
	t.Cleanup(func() { syncPublishedMarker = flush })
	syncPublishedMarker = func(*os.File, int) error {
		return syscall.EINVAL
	}

	if _, err := disk.CreateMarker(ctx, root, "", markerFilesystemID); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("a write whose directory sync fails = %v, want EINVAL", err)
	}
	found, err := disk.CreateMarker(ctx, root, "", markerFilesystemID)
	if !errors.Is(err, storage.ErrMarkerExists) || found.State != storage.MarkerNamed || found.ID != markerFilesystemID {
		t.Fatalf("the retry's write = (%+v, %v), want its own marker found there", found, err)
	}
	if err := disk.SyncMarker(ctx, root, markerFilesystemID); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("the retry's sync of the found marker = %v, want EINVAL", err)
	}
}

// TestMarkerOnAFilesystemThatFailedReadOnlyIsNotAdopted publishes a marker
// whose directory sync answers EROFS, which a filesystem returns after it
// shut down on an error and may have lost unsynced writes, and requires
// the retry that finds the marker there to fail its sync too.
func TestMarkerOnAFilesystemThatFailedReadOnlyIsNotAdopted(t *testing.T) {
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}
	ctx := context.Background()
	flush := syncPublishedMarker
	t.Cleanup(func() { syncPublishedMarker = flush })
	syncPublishedMarker = func(*os.File, int) error {
		return syscall.EROFS
	}

	if _, err := disk.CreateMarker(ctx, root, "", markerFilesystemID); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("a write whose directory sync fails = %v, want EROFS", err)
	}
	found, err := disk.CreateMarker(ctx, root, "", markerFilesystemID)
	if !errors.Is(err, storage.ErrMarkerExists) || found.State != storage.MarkerNamed || found.ID != markerFilesystemID {
		t.Fatalf("the retry's write = (%+v, %v), want its own marker found there", found, err)
	}
	if err := disk.SyncMarker(ctx, root, markerFilesystemID); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("the retry's sync of the found marker = %v, want EROFS", err)
	}
}

// assertOnlyMarker requires directory to hold its marker naming id, and no
// other file.
func assertOnlyMarker(t *testing.T, directory, id string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 || entries[0].Name() != MarkerName {
		t.Fatalf("%s holds %v (%v), want only its marker", directory, entries, err)
	}
	content, err := os.ReadFile(filepath.Join(directory, MarkerName))
	if err != nil || string(content) != id+"\n" {
		t.Fatalf("marker = (%q, %v), want %s", content, err, id)
	}
}

func TestCreateMarkerOnlyOnTheMountItWasAskedFor(t *testing.T) {
	root := t.TempDir()
	disk := MarkerDisk{Locate: topsAt(root)}

	if _, err := disk.CreateMarker(context.Background(), root, "another mount", markerFilesystemID); !errors.Is(err, storage.ErrNotMountTop) {
		t.Fatalf("a write on another mount = %v, want ErrNotMountTop", err)
	}
	if _, err := os.Lstat(filepath.Join(root, MarkerName)); !os.IsNotExist(err) {
		t.Fatalf("the top holds a marker after the refusal: %v", err)
	}
	if _, err := disk.CreateMarker(context.Background(), root, root, markerFilesystemID); err != nil {
		t.Fatalf("a write on the mount asked for = %v", err)
	}
}

func TestCreateMarkerNeverWritesThroughASymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "identity")
	if err := os.WriteFile(target, []byte("untouched\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testtemp.Symlink(t, target, filepath.Join(root, MarkerName))

	if _, err := (MarkerDisk{Locate: topsAt(root)}).CreateMarker(context.Background(), root, "", markerFilesystemID); !errors.Is(err, storage.ErrMarkerExists) {
		t.Fatalf("write over a symlinked marker = %v, want ErrMarkerExists", err)
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "untouched\n" {
		t.Fatalf("symlink target = (%q, %v), want it untouched", content, err)
	}
}

func writeMarkerFile(t *testing.T, directory, id string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, MarkerName), []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
