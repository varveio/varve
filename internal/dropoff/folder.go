// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
)

// Names inside a drop-off folder, plus lockName at the top of the folder.
const (
	stateName     = "state"
	endedName     = "ended"
	usedName      = "used"
	lockName      = "lock"
	recordingName = "recording"
	filesName     = "files"
)

const lockRetry = 5 * time.Millisecond

const maxRecordBytes = 64 << 10

var isPlaceName = regexp.MustCompile(`\A[0-9a-f]{32}\z`).MatchString

// newHandle generates an unguessable 128-bit lowercase hex handle.
func newHandle() string {
	var random [16]byte
	_, _ = rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

func nameOf(handle string) string {
	digest := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(digest[:16])
}

// state is the immutable metadata written once in a drop-off's state file.
type state struct {
	Kind            Kind      `json:"kind"`
	Origin          string    `json:"origin,omitempty"`
	PlanTokenDigest string    `json:"plan_token_digest,omitempty"`
	MaxBytes        int64     `json:"max_bytes"`
	ExpiresAt       time.Time `json:"expires_at"`

	// CommitKey identifies the drop-off's committed inventory in the record.
	CommitKey string `json:"commit_key"`
}

func (state state) expired(now time.Time) bool {
	return !now.Before(state.ExpiresAt)
}

// ErrNotOwned reports a drop-offs folder owned by another account.
//
// On Unix, drop-off opens enforce strict uid == os.Geteuid() ownership on the
// opened directory descriptor and surface mismatches as an internal fault
// (never downgraded to UNAVAILABLE). This prevents another account from
// pre-creating the drop-offs folder inside a shared writable parent such as a
// mode-2777 directory. It assumes the parent directory is not attacker-writable
// for arbitrary renames of victim-owned sibling directories, and requires the
// drop-offs directory to be owned by the serving account's effective UID.
var ErrNotOwned = errors.New("drop-offs folder is not owned by the current account")

func (drops *DropOffs) folderName() string {
	if drops.options.Folder == "" {
		return FolderName
	}
	return filepath.Base(drops.options.Folder)
}

// open opens the drop-offs folder. When create is true, a missing folder is
// created for its owner; otherwise a missing folder fails with fs.ErrNotExist.
func (drops *DropOffs) open(create bool) (*localfs.Folder, error) {
	if drops.options.Home != nil {
		return drops.openIn(drops.options.Home, create)
	}
	home, err := localfs.OpenFolder(filepath.Dir(drops.options.Folder))
	if err != nil {
		return nil, err
	}
	defer home.Close()
	return drops.openIn(home, create)
}

// openIn opens the drop-offs folder inside the held parent handle home without
// following links or blocking on a named pipe, and verifies ownership of the
// opened directory on Unix.
func (drops *DropOffs) openIn(home *localfs.Folder, create bool) (*localfs.Folder, error) {
	name := drops.folderName()
	if create {
		err := home.MakeFolder(name)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, notStored(err)
		}
	}
	top, err := home.Folder(name)
	if err != nil {
		return nil, err
	}
	if err := checkFolderOwner(top); err != nil {
		return nil, errors.Join(err, top.Close())
	}
	return top, nil
}

func openLock(folder *localfs.Folder, name string) (*os.File, error) {
	file, err := folder.CreateFile(name)
	if errors.Is(err, fs.ErrExist) {
		file, err = folder.OpenFile(name)
	}
	if err != nil {
		return nil, notStored(fmt.Errorf("open the lock %s: %w", name, err))
	}
	return file, nil
}

func release(file *os.File) error {
	return errors.Join(localfs.Unlock(file), file.Close())
}

// lock acquires the folder-wide advisory lock for a short metadata decision.
// Failing to acquire it within limits.LockWait returns UNAVAILABLE.
func (drops *DropOffs) lock(ctx context.Context, top *localfs.Folder) (unlock func(), err error) {
	file, err := openLock(top, lockName)
	if err != nil {
		return nil, err
	}
	expired := time.NewTimer(drops.limits.LockWait)
	defer expired.Stop()
	retry := time.NewTicker(lockRetry)
	defer retry.Stop()
	for {
		if ctx.Err() != nil {
			return nil, errors.Join(context.Cause(ctx), file.Close())
		}
		free, err := localfs.TryLock(file, true)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("lock the drop-offs: %w", err), file.Close())
		}
		if free {
			return func() { _ = release(file) }, nil
		}
		select {
		case <-ctx.Done():
		case <-retry.C:
		case <-expired.C:
			_ = file.Close()
			return nil, unavailable("the drop-offs are busy; send the request again in a moment")
		}
	}
}

func openPlace(top *localfs.Folder, name string) (*localfs.Folder, error) {
	storage, err := top.Folder(path.Dir(name))
	if err != nil {
		return nil, err
	}
	defer storage.Close()
	return storage.Folder(path.Base(name))
}

// makePlace creates the drop-off folder for storage and name. The state file is
// written last so an incomplete drop-off is ignored until cleanup removes it.
func makePlace(top *localfs.Folder, storage, name string, made state) (err error) {
	content, err := json.Marshal(made)
	if err != nil {
		return err
	}
	if err := top.MakeFolder(storage); err != nil && !errors.Is(err, fs.ErrExist) {
		return notStored(err)
	}
	parent, err := top.Folder(storage)
	if err != nil {
		return notStored(err)
	}
	defer parent.Close()
	place, err := newPlace(parent, name, made.Kind)
	if err != nil {
		return notStored(err)
	}
	defer place.Close()
	defer func() {
		if err != nil {
			// Anything left behind has no state file and is removed by cleanup.
			err = notStored(errors.Join(err, emptyPlace(place), parent.RemoveFolder(name, place)))
		}
	}()
	if err := place.MakeFolder(filesName); err != nil {
		return err
	}
	if err := create(place, lockName, nil); err != nil {
		return err
	}
	if made.Kind == Upload {
		// Initialize used so empty drop-offs never trigger directory walks.
		if err := writeUsed(place, used{}); err != nil {
			return err
		}
	}
	return create(place, stateName, content)
}

// newPlace creates the drop-off folder for kind. ServerFolder drop-offs are
// created private to the current account so client writes stay owner-only.
func newPlace(parent *localfs.Folder, name string, kind Kind) (*localfs.Folder, error) {
	if kind == ServerFolder {
		return parent.MakePrivateFolder(name)
	}
	if err := parent.MakeFolder(name); err != nil {
		return nil, err
	}
	return parent.Folder(name)
}

func create(folder *localfs.Folder, name string, content []byte) error {
	file, err := folder.CreateFile(name)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	return errors.Join(err, file.Close())
}

func read(folder *localfs.Folder, name string) ([]byte, error) {
	file, err := folder.OpenFile(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxRecordBytes))
}

func removeIfThere(folder *localfs.Folder, name string) error {
	if err := folder.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// readState reads a drop-off state file from name and reports whether a valid
// state was present.
func readState(place *localfs.Folder, name string) (state, bool, error) {
	content, err := read(place, name)
	if errors.Is(err, fs.ErrNotExist) {
		return state{}, false, nil
	}
	if err != nil {
		return state{}, false, err
	}
	var read state
	if json.Unmarshal(content, &read) != nil {
		return state{}, false, nil
	}
	return read, true, nil
}

// find opens the non-expired drop-off for storage and handle, or returns
// errHandle. The caller closes the returned folder.
func find(top *localfs.Folder, storage extid.StorageID, handle string, now time.Time) (*localfs.Folder, state, error) {
	place, err := openPlace(top, path.Join(storage.String(), nameOf(handle)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, state{}, errHandle
	}
	if err != nil {
		return nil, state{}, err
	}
	found, err := openState(place, now)
	if err != nil {
		_ = place.Close()
		return nil, state{}, err
	}
	return place, found, nil
}

// findOpen opens a drop-off that is neither expired nor already over. A
// drop-off found to be over is ended and refused with errHandle.
func (drops *DropOffs) findOpen(ctx context.Context, top *localfs.Folder, storage extid.StorageID, handle string) (*localfs.Folder, state, error) {
	place, found, err := find(top, storage, handle, drops.options.Now())
	if err != nil {
		return nil, state{}, err
	}
	over, err := drops.isOver(ctx, place, storage, found.CommitKey)
	if err == nil && over {
		err = errors.Join(errHandle, endState(place))
	}
	if err != nil {
		_ = place.Close()
		return nil, state{}, err
	}
	return place, found, nil
}

// isOver reports whether an open drop-off is actually finished because an
// abandoned recording mark exists or Options.Over reports it over.
func (drops *DropOffs) isOver(ctx context.Context, place *localfs.Folder, storage extid.StorageID, commitKey string) (bool, error) {
	_, err := place.Look(recordingName)
	if err == nil {
		// The commit that created the mark may still be running.
		if left, err := isFree(place); err != nil || left {
			return left, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return drops.options.Over(ctx, storage, commitKey)
}

func openState(place *localfs.Folder, now time.Time) (state, error) {
	found, there, err := readState(place, stateName)
	if err == nil && (!there || found.expired(now)) {
		err = errHandle
	}
	return found, err
}

// errKept signals eachPlace that the visitor took ownership of place and will
// close it.
var errKept = errors.New("the place is kept")

func storages(top *localfs.Folder) ([]string, error) {
	entries, err := top.Entries()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if _, err := extid.ParseStorageID(entry.Name()); err == nil && entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// eachPlace visits every drop-off folder below top. A visitor that retains
// place returns errKept and becomes responsible for closing it.
func eachPlace(top *localfs.Folder, visit func(name string, place *localfs.Folder) error) error {
	names, err := storages(top)
	if err != nil {
		return err
	}
	for _, storage := range names {
		if err := eachPlaceOf(top, storage, visit); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func eachPlaceOf(top *localfs.Folder, storage string, visit func(name string, place *localfs.Folder) error) error {
	parent, err := top.Folder(storage)
	if err != nil {
		return err
	}
	defer parent.Close()
	entries, err := parent.Entries()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !isPlaceName(entry.Name()) {
			continue
		}
		place, err := parent.Folder(entry.Name())
		if errors.Is(err, fs.ErrNotExist) {
			continue // Concurrent cleanup removes folders without holding the lock.
		}
		if err != nil {
			return err
		}
		err = visit(path.Join(storage, entry.Name()), place)
		if errors.Is(err, errKept) {
			continue
		}
		if err := errors.Join(err, place.Close()); err != nil {
			return err
		}
	}
	return nil
}
