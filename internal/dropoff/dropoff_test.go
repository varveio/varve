// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/dropoff"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/testtemp"
)

var (
	lake = extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	disk = extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}}
)

// errStorageGone stands for the record's refusal of a missing storage.
var errStorageGone = apierr.New(apierr.CodeStorageNotFound, "no such storage", nil)

// clock is a controllable test clock.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (clock *clock) now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.at
}

func (clock *clock) pass(by time.Duration) {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.at = clock.at.Add(by)
}

// home is a drop-offs folder served by independent DropOffs instances, as
// separate server processes would.
type home struct {
	folder string
	clock  *clock
	limits dropoff.Limits

	// recorded holds commit keys reported as already recorded.
	recorded map[string]bool
}

func newHome(t *testing.T) home {
	t.Helper()
	limits := dropoff.ContractLimits()
	limits.Step = 1
	return home{
		folder: filepath.Join(t.TempDir(), "drop-offs"),
		clock:  &clock{at: time.Date(2026, 11, 27, 10, 21, 34, 120044999, time.UTC)},
		limits: limits,

		recorded: map[string]bool{},
	}
}

// serve constructs a DropOffs instance offering 100-byte uploads and
// 1,000-byte server folders.
func (home home) serve(t *testing.T) *dropoff.DropOffs {
	t.Helper()
	drops := dropoff.NewLimited(dropoff.Options{
		Folder: home.folder,
		Offers: []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: 100}, {Kind: dropoff.ServerFolder, MaxBytes: 1000}},
		Now:    home.clock.now,
		Over:   func(_ context.Context, _ extid.StorageID, key string) (bool, error) { return home.recorded[key], nil },
	}, home.limits)
	t.Cleanup(drops.Close)
	return drops
}

func there(context.Context) error { return nil }

// reserve waits for the background cleanup triggered by Reserve so tests can
// inspect or modify the folder deterministically.
func reserve(t *testing.T, drops *dropoff.DropOffs, storage extid.StorageID, kind dropoff.Kind) dropoff.DropOff {
	t.Helper()
	made, err := drops.Reserve(t.Context(), dropoff.Reservation{Storage: storage, Kind: kind, Origin: "client", Check: there})
	if err != nil {
		t.Fatalf("Reserve = %v", err)
	}
	dropoff.WaitCleanups(drops)
	return made
}

func put(t *testing.T, drops *dropoff.DropOffs, handle, name, content string) (dropoff.Stored, error) {
	t.Helper()
	return drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: handle, Name: name, Body: strings.NewReader(content), Check: there})
}

func mustPut(t *testing.T, drops *dropoff.DropOffs, handle, name, content string) {
	t.Helper()
	if stored, err := put(t, drops, handle, name, content); err != nil || stored.SizeBytes != int64(len(content)) {
		t.Fatalf("Put %s = %+v, %v", name, stored, err)
	}
}

// refusal captures the client-visible fields of an *apierr.Error.
type refusal struct {
	code          apierr.Code
	status        int
	field, reason string
	limit         int64
}

var (
	busy        = refusal{code: "UNAVAILABLE", status: 503}
	badHandle   = refusal{code: "INVALID_REQUEST", status: 400, field: "handle", reason: "handle_not_valid"}
	fileExists  = refusal{code: "INVALID_REQUEST", status: 400, field: "name", reason: "file_exists"}
	tooMany     = refusal{code: "INVALID_REQUEST", status: 400, field: "name", reason: "too_many_files"}
	badName     = refusal{code: "INVALID_REQUEST", status: 400, field: "name"}
	tooLarge    = refusal{code: "INVALID_REQUEST", status: 413, limit: 100}
	storageGone = refusal{code: "STORAGE_NOT_FOUND", status: 404}
)

func wantRefusal(t *testing.T, err error, want refusal) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		t.Fatalf("error = %v, want %+v", err, want)
	}
	got := refusal{code: failure.Code(), status: failure.HTTPStatus()}
	got.field, _ = failure.Details()["field"].(string)
	got.reason, _ = failure.Details()["reason"].(string)
	got.limit, _ = failure.Details()["limit_bytes"].(int64)
	if got != want {
		t.Fatalf("refusal = %+v (%v), want %+v", got, err, want)
	}
}

// files returns every staged file under files/ and any in-flight .part file.
func (home home) files(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(home.folder, func(name string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		relative, _ := filepath.Rel(home.folder, name)
		parts := strings.SplitN(filepath.ToSlash(relative), "/", 4)
		if len(parts) == 4 && parts[2] == "files" || strings.HasSuffix(name, ".part") {
			content, err := os.ReadFile(name)
			found[parts[len(parts)-1]] = string(content)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func (home home) wantFiles(t *testing.T, want map[string]string) {
	t.Helper()
	if got := home.files(t); !maps.Equal(got, want) {
		t.Fatalf("the drop-offs hold %q, want %q", got, want)
	}
}

// places returns the drop-off folders under storage.
func (home home) places(t *testing.T, storage extid.StorageID) []string {
	t.Helper()
	places, err := filepath.Glob(filepath.Join(home.folder, storage.String(), "*"))
	if err != nil {
		t.Fatal(err)
	}
	return places
}

func TestLimitsAreTheContracts(t *testing.T) {
	got := dropoff.ContractLimits()
	got.LockWait, got.Step = 0, 0
	want := dropoff.Limits{OpenOfStorage: 64, Open: 256, Files: 100_001, Receiving: 2, Committing: 2, HeldBytes: 137_438_953_472, Life: 24 * time.Hour}
	if got != want {
		t.Fatalf("limits = %+v, want %+v", got, want)
	}
}

func TestReserveUpload(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	first, second := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, lake, dropoff.Upload)
	if first.Handle == second.Handle || len(first.Handle) != 32 {
		t.Fatalf("handles %q and %q, want two of 128 bits", first.Handle, second.Handle)
	}
	first.Handle = ""
	want := dropoff.DropOff{MaxBytes: 100, ExpiresAt: time.Date(2026, 11, 28, 10, 21, 34, 120044000, time.UTC)}
	if first != want {
		t.Fatalf("drop-off = %+v, want %+v", first, want)
	}
}

// TestReserveServerFolder verifies Unix owner-only permissions regardless of
// parent directory mode.
func TestReserveServerFolder(t *testing.T) {
	t.Run("in a home of its owner's", func(t *testing.T) { reserveServerFolder(t, newHome(t)) })
	t.Run("in a setgid home open to all", func(t *testing.T) {
		home := newHome(t)
		in := filepath.Dir(home.folder)
		if err := os.Chmod(in, 0o777|fs.ModeSetgid); err != nil {
			t.Skipf("a folder is not made setgid here: %v", err)
		}
		info, err := os.Stat(in)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&fs.ModeSetgid == 0 {
			t.Skipf("the disk keeps no setgid bit, as on Windows: the mode is %v", info.Mode())
		}
		reserveServerFolder(t, home)
		// The drop-offs folder now exists and may have inherited setgid on Linux.
		reserveServerFolder(t, home)
	})
}

func reserveServerFolder(t *testing.T, home home) {
	t.Helper()
	made := reserve(t, home.serve(t), disk, dropoff.ServerFolder)
	if made.MaxBytes != 1000 || !filepath.IsAbs(made.PutAt) || !strings.HasPrefix(made.PutAt, home.folder+string(filepath.Separator)) {
		t.Fatalf("drop-off = %+v, want a folder under %s", made, home.folder)
	}
	if strings.Contains(made.PutAt, made.Handle) {
		t.Fatalf("put_at %s tells the handle", made.PutAt)
	}
	entries, err := os.ReadDir(made.PutAt)
	if err != nil || len(entries) != 0 {
		t.Fatalf("put_at holds %v, %v, want an empty folder", entries, err)
	}
	for _, folder := range []string{made.PutAt, filepath.Dir(made.PutAt)} {
		info, err := os.Stat(folder)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode() != fs.ModeDir|0o700 {
			t.Fatalf("%s has the mode %v, want 0700 and no other bit", folder, info.Mode())
		}
	}
}

func TestReserveRefusals(t *testing.T) {
	home := newHome(t)
	gone := func(context.Context) error { return errStorageGone }
	for _, test := range []struct {
		name  string
		kind  dropoff.Kind
		check func(context.Context) error
		want  refusal
	}{
		{"the storage before the kind", "shared_location", gone, storageGone},
		{"a kind not offered", "shared_location", there, refusal{code: "INVALID_REQUEST", status: 400, field: "kind", reason: "kind_not_offered"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := home.serve(t).Reserve(t.Context(), dropoff.Reservation{Storage: lake, Kind: test.kind, Check: test.check})
			wantRefusal(t, err, test.want)
			if _, err := os.Lstat(home.folder); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("the refusal left the folder: %v", err)
			}
		})
	}
}

// TestOpenDropOffsAreCountedAcrossProcesses reserves from two instances over
// one folder and verifies expired drop-offs do not count.
func TestOpenDropOffsAreCountedAcrossProcesses(t *testing.T) {
	for _, test := range []struct {
		name                string
		openOfStorage, open int
		third               extid.StorageID
	}{
		{"of one storage", 2, 9, lake},
		{"of the server", 9, 2, disk},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := newHome(t)
			home.limits.OpenOfStorage, home.limits.Open = test.openOfStorage, test.open
			one, other := home.serve(t), home.serve(t)
			reserve(t, one, lake, dropoff.Upload)
			reserve(t, other, lake, dropoff.ServerFolder)
			for _, drops := range []*dropoff.DropOffs{one, other} {
				_, err := drops.Reserve(t.Context(), dropoff.Reservation{Storage: test.third, Kind: dropoff.Upload, Check: there})
				wantRefusal(t, err, busy)
			}
			if test.openOfStorage == 2 {
				reserve(t, one, disk, dropoff.Upload)
			}
			home.clock.pass(24 * time.Hour)
			reserve(t, one, test.third, dropoff.Upload)
		})
	}
}

func TestPutKeepsTheFile(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	stored, err := put(t, drops, made.Handle, "data/part-00000.parquet", "abc")
	want := dropoff.Stored{SizeBytes: 3, SHA256: "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"}
	if err != nil || stored != want {
		t.Fatalf("Put = %+v, %v, want %+v", stored, err, want)
	}
	mustPut(t, drops, made.Handle, "manifest.json", "")
	home.wantFiles(t, map[string]string{"data/part-00000.parquet": "abc", "manifest.json": ""})
}

// TestPutChunkedReservation verifies that pre-reserved part files are trimmed
// back to exact byte length on publish and leave room for subsequent files.
func TestPutChunkedReservation(t *testing.T) {
	home := newHome(t)
	home.limits.Step = 32
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	body := io.MultiReader(
		strings.NewReader(strings.Repeat("a", 20)),
		strings.NewReader(strings.Repeat("b", 20)),
		strings.NewReader(strings.Repeat("c", 30)),
	)
	stored, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "chunked", Body: body, Check: there})
	if err != nil || stored.SizeBytes != 70 {
		t.Fatalf("Put chunked = %+v, %v, want 70 bytes", stored, err)
	}
	_, err = put(t, drops, made.Handle, "over", strings.Repeat("d", 31))
	wantRefusal(t, err, tooLarge)
	mustPut(t, drops, made.Handle, "exact", strings.Repeat("d", 30))
	home.wantFiles(t, map[string]string{
		"chunked": strings.Repeat("a", 20) + strings.Repeat("b", 20) + strings.Repeat("c", 30),
		"exact":   strings.Repeat("d", 30),
	})
}

// TestARestartKeepsHandlesAndFiles serves the folder with a fresh instance.
func TestARestartKeepsHandlesAndFiles(t *testing.T) {
	home := newHome(t)
	before := home.serve(t)
	made := reserve(t, before, lake, dropoff.Upload)
	mustPut(t, before, made.Handle, "manifest.json", "{}")
	before.Close()

	after := home.serve(t)
	if err := after.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	mustPut(t, after, made.Handle, "manifest.json", "{}")
	mustPut(t, after, made.Handle, "data/a", "a")
	home.wantFiles(t, map[string]string{"manifest.json": "{}", "data/a": "a"})
}

func TestPutNames(t *testing.T) {
	drops := newHome(t).serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	deep := strings.Repeat("abcdefg/", 127) + "abcdefgh"
	for _, name := range []string{"manifest.json", "a/b/c", "données.parquet", ".hidden", deep, strings.Repeat("n", 255)} {
		mustPut(t, drops, made.Handle, name, "")
	}
	for _, name := range []string{"", "/a", "a/", "a//b", ".", "a/./b", "..", "a/../b", `a\b`, "a\x00b", "a\xff", deep + "i", strings.Repeat("n", 256),
		"a:b", "a*", "a?", `a"`, "a<", "a>", "a|b", "a\x1f", "a./b", "a /b", "con", "data/nul.txt", "LPT¹"} {
		_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: name, Body: unread{t},
			Check: func(context.Context) error { return errStorageGone }})
		wantRefusal(t, err, badName)
	}
}

// unread fails the test if a refusal reads the request body prematurely.
type unread struct{ t *testing.T }

func (body unread) Read([]byte) (int, error) {
	body.t.Error("the body was read")
	return 0, io.EOF
}

func TestHandlesThatAreNotValid(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	unmade := newHome(t)
	open, folder := reserve(t, drops, lake, dropoff.Upload), reserve(t, drops, lake, dropoff.ServerFolder)
	elsewhere := reserve(t, drops, disk, dropoff.Upload)
	refused := func(drops *dropoff.DropOffs, handle string) {
		t.Helper()
		_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: handle, Name: "a", Body: unread{t}, Check: there})
		wantRefusal(t, err, badHandle)
	}
	for _, handle := range []string{"never", strings.ToUpper(open.Handle), "../" + open.Handle, elsewhere.Handle, folder.Handle} {
		refused(drops, handle)
	}
	refused(unmade.serve(t), open.Handle)

	home.clock.pass(24*time.Hour - time.Microsecond)
	mustPut(t, drops, open.Handle, "a", "")
	home.clock.pass(time.Microsecond)
	refused(drops, open.Handle)
}

func TestPutAgain(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	full := strings.Repeat("x", 100)
	mustPut(t, drops, made.Handle, "a", full)
	mustPut(t, drops, made.Handle, "a", full)
	for _, other := range []string{strings.Repeat("y", 100), "x", ""} {
		_, err := put(t, drops, made.Handle, "a", other)
		wantRefusal(t, err, fileExists)
	}
	home.wantFiles(t, map[string]string{"a": full})
}

func TestNamesThatClash(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "data/deep/a", "1")
	mustPut(t, drops, made.Handle, "b", "2")
	for _, name := range []string{"data", "data/deep", "data/deep/a/b", "b/c/d"} {
		_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: name, Body: unread{t}, Check: there})
		wantRefusal(t, err, fileExists)
	}
	home.wantFiles(t, map[string]string{"data/deep/a": "1", "b": "2"})
}

// TestNamesThatDifferOnlyInCase verifies case-sensitive and case-insensitive
// disks, including rejecting identical-byte repeats with mismatched case.
func TestNamesThatDifferOnlyInCase(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	place := home.places(t, lake)[0]
	state, err := os.ReadFile(filepath.Join(place, "state"))
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"Data.parquet": "1", "data/a": "2", "STATE": "3", "Ended": "4", "USED": "5", "Lock": "6", "Recording": "7", "FILES": "8"}
	for name, content := range want {
		mustPut(t, drops, made.Handle, name, content)
	}
	second := map[string]string{"data.parquet": "1", "DATA/a": "2", "data/A": "y", "state": "z"}
	if ignoresCase(t) {
		t.Log("this disk ignores case: the second name is refused even with identical bytes")
		for name, content := range second {
			_, err := put(t, drops, made.Handle, name, content)
			wantRefusal(t, err, fileExists)
		}
	} else {
		t.Log("this disk minds case: both files are kept")
		for name, content := range second {
			mustPut(t, drops, made.Handle, name, content)
			want[name] = content
		}
	}
	home.wantFiles(t, want)

	if now, err := os.ReadFile(filepath.Join(place, "state")); err != nil || !slices.Equal(now, state) {
		t.Errorf("the drop-off's state = %q, %v, want %q", now, err, state)
	}
	entries, err := os.ReadDir(place)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if own := []string{"files", "lock", "state", "used"}; !slices.Equal(names, own) {
		t.Errorf("the drop-off's folder holds %q, want %q", names, own)
	}
}

// ignoresCase reports whether the test filesystem resolves "a" as "A".
func ignoresCase(t *testing.T) bool {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "a")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(probe), "A"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestTooManyFiles(t *testing.T) {
	home := newHome(t)
	home.limits.Files = 2
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", "1")
	mustPut(t, drops, made.Handle, "b", "2")
	_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "c", Body: unread{t}, Check: there})
	wantRefusal(t, err, tooMany)
	_, err = put(t, drops, made.Handle, "a/c", "")
	wantRefusal(t, err, fileExists)
	mustPut(t, drops, made.Handle, "b", "2")
}

func TestMoreBytesThanADropOffTakes(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", strings.Repeat("x", 60))
	_, err := put(t, drops, made.Handle, "b/c", strings.Repeat("y", 41))
	wantRefusal(t, err, tooLarge)
	home.wantFiles(t, map[string]string{"a": strings.Repeat("x", 60)})
	mustPut(t, drops, made.Handle, "b", strings.Repeat("y", 40))
}

// TestBytesHeldAreCountedAcrossDropOffs enforces HeldBytes across instances
// while excluding files written into server_folder drop-offs.
func TestBytesHeldAreCountedAcrossDropOffs(t *testing.T) {
	home := newHome(t)
	home.limits.HeldBytes = 150
	one, other := home.serve(t), home.serve(t)
	first, second := reserve(t, one, lake, dropoff.Upload), reserve(t, other, lake, dropoff.Upload)
	folder := reserve(t, one, lake, dropoff.ServerFolder)
	if err := os.WriteFile(filepath.Join(folder.PutAt, "manifest.json"), make([]byte, 500), 0o600); err != nil {
		t.Fatal(err)
	}
	mustPut(t, one, first.Handle, "a", strings.Repeat("x", 100))
	_, err := put(t, other, second.Handle, "b", strings.Repeat("y", 51))
	wantRefusal(t, err, busy)
	mustPut(t, other, second.Handle, "b", strings.Repeat("y", 50))
	mustPut(t, other, second.Handle, "b", strings.Repeat("y", 50))
}

// TestABodyThatBreaksOffKeepsNothing returns the reader's error directly and
// cleans up any partial file or folder.
func TestABodyThatBreaksOffKeepsNothing(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	made := reserve(t, drops, lake, dropoff.Upload)
	broken := errors.New("connection reset")
	body := io.MultiReader(strings.NewReader("abc"), failing{broken})
	_, err := drops.Put(t.Context(), dropoff.File{Storage: lake, Handle: made.Handle, Name: "data/a", Body: body, Check: there})
	if !errors.Is(err, broken) {
		t.Fatalf("Put = %v, want the body's error", err)
	}
	home.wantFiles(t, map[string]string{})
	mustPut(t, drops, made.Handle, "data", "abc")
}

type failing struct{ err error }

func (body failing) Read([]byte) (int, error) { return 0, body.err }

func TestCleanRemovesWhatIsOver(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatalf("Clean of no folder = %v", err)
	}
	old := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, old.Handle, "data/a", "1")
	folder := reserve(t, drops, disk, dropoff.ServerFolder)
	outside := filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(outside, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" { // Symlinks need extra privileges on Windows.
		if err := os.Symlink(filepath.Dir(outside), filepath.Join(folder.PutAt, "link")); err != nil {
			t.Fatal(err)
		}
	}
	home.clock.pass(23 * time.Hour)
	fresh := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, fresh.Handle, "b", "2")

	// Add an incomplete reservation, an abandoned part, and an unrelated folder.
	abandoned := filepath.Join(home.folder, lake.String(), strings.Repeat("0", 32))
	foreign := filepath.Join(home.folder, lake.String(), "notes")
	for _, made := range []string{abandoned, foreign} {
		if err := os.Mkdir(made, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home.folder, "receiving-2.part"), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}

	drops.Close() // Stop background cleanups before advancing the clock.
	home.clock.pass(time.Hour)
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatal(err)
	}
	home.wantFiles(t, map[string]string{"b": "2"})
	if got := home.places(t, lake); len(got) != 2 || !slices.Contains(got, foreign) || slices.Contains(got, abandoned) {
		t.Fatalf("the storage's folder holds %q, want the fresh drop-off and notes", got)
	}
	if _, err := os.Lstat(filepath.Join(home.folder, disk.String())); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the emptied folder of a storage: %v, want none", err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the file behind a link: %v", err)
	}
}

// TestCleanInCleansTheFolderHeld cleans the held parent folder even after
// another folder takes its path.
func TestCleanInCleansTheFolderHeld(t *testing.T) {
	named := newHome(t)
	path := filepath.Join(filepath.Dir(named.folder), "home")
	named.folder = filepath.Join(path, "drop-offs")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	drops := named.serve(t)
	mustPut(t, drops, reserve(t, drops, lake, dropoff.Upload).Handle, "data/a", "1")
	drops.Close() // Stop background cleanups before advancing the clock.
	named.clock.pass(24 * time.Hour)

	held, err := localfs.OpenFolder(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	moved := home{folder: filepath.Join(path+"-moved", "drop-offs")}
	if err := os.Rename(path, path+"-moved"); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	if err := os.CopyFS(path, os.DirFS(path+"-moved")); err != nil {
		t.Fatal(err)
	}

	if err := drops.CleanIn(t.Context(), held); err != nil {
		t.Fatal(err)
	}
	moved.wantFiles(t, map[string]string{})
	if places := moved.places(t, lake); len(places) != 0 {
		t.Fatalf("the held folder keeps the drop-offs %q, want none", places)
	}
	named.wantFiles(t, map[string]string{"data/a": "1"})
}

func TestReserveRemovesWhatExpired(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	reserve(t, drops, disk, dropoff.Upload)
	home.clock.pass(24 * time.Hour)
	reserve(t, drops, lake, dropoff.Upload)
	if left := home.places(t, disk); len(left) != 0 {
		t.Fatalf("the expired drop-off is still there: %q", left)
	}
}

func TestRemoveStorageRemovesItsDropOffsAlone(t *testing.T) {
	home := newHome(t)
	drops := home.serve(t)
	if err := drops.RemoveStorage(t.Context(), lake); err != nil {
		t.Fatalf("RemoveStorage with no folder = %v", err)
	}
	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "a", "1")
	reserve(t, drops, lake, dropoff.ServerFolder)
	reserve(t, drops, disk, dropoff.ServerFolder)
	if err := drops.RemoveStorage(t.Context(), lake); err != nil {
		t.Fatal(err)
	}
	if left, others := home.places(t, lake), home.places(t, disk); len(left) != 0 || len(others) != 1 {
		t.Fatalf("left %q of the storage and %q of the other, want none and one", left, others)
	}
	_, err := put(t, drops, made.Handle, "b", "")
	wantRefusal(t, err, badHandle)
}

// TestALinkInPlaceOfTheFolderIsRefused ensures Reserve never follows a symlink
// standing at Options.Folder.
func TestALinkInPlaceOfTheFolderIsRefused(t *testing.T) {
	home := newHome(t)
	target := t.TempDir()
	testtemp.Symlink(t, target, home.folder)
	_, err := home.serve(t).Reserve(t.Context(), dropoff.Reservation{Storage: lake, Kind: dropoff.Upload, Check: there})
	if err == nil {
		t.Fatal("Reserve followed the link")
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("the link's target holds %v, %v", entries, err)
	}
}

// TestHeldHomeStaysBoundAfterRename verifies that DropOffs constructed with a
// held Options.Home stays bound to the held folder descriptor even after the
// parent directory is renamed and replaced by a symlink on disk.
func TestHeldHomeStaysBoundAfterRename(t *testing.T) {
	base := t.TempDir()
	homeDir := filepath.Join(base, "home")
	movedDir := filepath.Join(base, "home-moved")
	decoyDir := filepath.Join(base, "decoy")
	for _, dir := range []string{homeDir, decoyDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	held, err := localfs.OpenFolder(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	clk := &clock{at: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)}
	drops := dropoff.New(dropoff.Options{
		Folder: filepath.Join(homeDir, dropoff.FolderName),
		Home:   held,
		Offers: []dropoff.Offer{{Kind: dropoff.Upload, MaxBytes: 1024}},
		Now:    clk.now,
		Over:   func(context.Context, extid.StorageID, string) (bool, error) { return false, nil },
	})
	defer drops.Close()

	if err := os.Rename(homeDir, movedDir); err != nil {
		testtemp.SkipOpenFolderRename(t, err)
		t.Fatal(err)
	}
	testtemp.DirectoryLink(t, decoyDir, homeDir)

	made := reserve(t, drops, lake, dropoff.Upload)
	mustPut(t, drops, made.Handle, "data/part.parquet", "payload")

	// The uploaded file must exist under movedDir/drop-offs, not decoyDir.
	moved := home{folder: filepath.Join(movedDir, dropoff.FolderName)}
	moved.wantFiles(t, map[string]string{"data/part.parquet": "payload"})
	if entries, err := os.ReadDir(decoyDir); err != nil || len(entries) != 0 {
		t.Fatalf("decoy directory holds %v, %v; want empty", entries, err)
	}

	// Clean after expiry operates on the held folder without touching decoyDir.
	clk.pass(25 * time.Hour)
	if err := drops.Clean(t.Context()); err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if places := moved.places(t, lake); len(places) != 0 {
		t.Fatalf("moved folder still has places %q after Clean", places)
	}

	// Caller owns held: DropOffs.Close must leave held open for the caller.
	drops.Close()
	if _, err := held.Stat(); err != nil {
		t.Fatalf("held folder closed by DropOffs.Close: %v", err)
	}
}
