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

// The names inside a drop-off, and lockName also at the top of the folder.
const (
	stateName     = "state"
	endedName     = "ended"
	usedName      = "used"
	lockName      = "lock"
	recordingName = "recording"
	filesName     = "files"
)

// lockRetry is how long a request that found the folder's lock held waits
// before it tries again.
const lockRetry = 5 * time.Millisecond

// maxRecordBytes is more than any file the package writes about a drop-off.
const maxRecordBytes = 64 << 10

// isPlaceName reports whether a folder of a storage's is a drop-off: its
// name is nameOf some handle.
var isPlaceName = regexp.MustCompile(`\A[0-9a-f]{32}\z`).MatchString

// newHandle is an unguessable handle: 128 random bits.
func newHandle() string {
	var random [16]byte
	rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

// nameOf is the name, in its storage's folder, of the drop-off that handle
// names.
func nameOf(handle string) string {
	digest := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(digest[:16])
}

// state is what a drop-off's state file says, written once.
type state struct {
	Kind      Kind      `json:"kind"`
	Origin    string    `json:"origin"`
	MaxBytes  int64     `json:"max_bytes"`
	ExpiresAt time.Time `json:"expires_at"`

	// CommitKey is what the record knows a commit of the drop-off by.
	CommitKey string `json:"commit_key"`
}

func (state state) expired(now time.Time) bool {
	return !now.Before(state.ExpiresAt)
}

// open opens the folder. One that is missing is made, for its owner, when
// create, and is an error matching fs.ErrNotExist otherwise.
func (drops *DropOffs) open(create bool) (*localfs.Folder, error) {
	name := filepath.Base(drops.options.Folder)
	home, err := localfs.OpenFolder(filepath.Dir(drops.options.Folder))
	if err != nil {
		return nil, err
	}
	defer home.Close()
	if create {
		err := home.MakeFolder(name)
		if err == nil {
			err = home.Sync()
		}
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, notStored(err)
		}
	}
	return home.Folder(name)
}

// openLock opens the lock file name in folder, made when missing.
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

// release gives back the lock of file and closes it.
func release(file *os.File) error {
	return errors.Join(localfs.Unlock(file), file.Close())
}

// lock takes the folder's lock, which every process takes for as long as
// it decides something about the folder: no body is waited for under it.
// One not free within limits.lockWait is UNAVAILABLE.
func (drops *DropOffs) lock(ctx context.Context, top *localfs.Folder) (unlock func(), err error) {
	file, err := openLock(top, lockName)
	if err != nil {
		return nil, err
	}
	expired := time.NewTimer(drops.limits.lockWait)
	defer expired.Stop()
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
		case <-time.After(lockRetry):
		case <-expired.C:
			_ = file.Close()
			return nil, unavailable("the drop-offs are busy; send the request again in a moment")
		}
	}
}

// openPlace opens the drop-off name, STORAGE-ID/NAME, below top.
func openPlace(top *localfs.Folder, name string) (*localfs.Folder, error) {
	storage, err := top.Folder(path.Dir(name))
	if err != nil {
		return nil, err
	}
	defer storage.Close()
	return storage.Folder(path.Base(name))
}

// makePlace makes the drop-off name of storage. Its state is written last,
// so one that could not be made whole is none. The folder that a client
// writes in is closed to every other account, and so is all in it.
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
			// What cannot be removed now has no state, and a cleanup does.
			err = notStored(errors.Join(err, emptyPlace(place), parent.RemoveFolder(name, place)))
		}
	}()
	if err := place.MakeFolder(filesName); err != nil {
		return err
	}
	if err := create(place, lockName, nil); err != nil {
		return err
	}
	if err := create(place, stateName, content); err != nil {
		return err
	}
	return errors.Join(place.Sync(), parent.Sync(), top.Sync())
}

// newPlace makes the folder of a drop-off of kind, and holds it.
func newPlace(parent *localfs.Folder, name string, kind Kind) (*localfs.Folder, error) {
	if kind == ServerFolder {
		return parent.MakePrivateFolder(name)
	}
	if err := parent.MakeFolder(name); err != nil {
		return nil, err
	}
	return parent.Folder(name)
}

// create makes the file name with content and syncs it.
func create(folder *localfs.Folder, name string, content []byte) error {
	file, err := folder.CreateFile(name)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

// read is what the file name says, a file that create made.
func read(folder *localfs.Folder, name string) ([]byte, error) {
	file, err := folder.OpenFile(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxRecordBytes))
}

// removeIfThere removes name, whose absence is no error.
func removeIfThere(folder *localfs.Folder, name string) error {
	if err := folder.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// readState is the state of a drop-off kept in name, and whether it is
// there and can be read as one.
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

// find opens the open drop-off of storage that handle names, or fails with
// errHandle. The caller closes it.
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

// findOpen is find of a drop-off that is not over (isOver). One that is over
// is ended, and fails as one that is not there. It is called under the
// folder's lock.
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

// isOver reports whether place, of storage and open by its state, is over all
// the same. A commit that stopped left its mark (commit.Recording), or the
// record has no more use for it (Options.Over). It is called under the folder's lock.
func (drops *DropOffs) isOver(ctx context.Context, place *localfs.Folder, storage extid.StorageID, commitKey string) (bool, error) {
	_, err := place.Look(recordingName)
	if err == nil {
		// The commit that made the mark can still run.
		if left, err := isFree(place); err != nil || left {
			return left, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return drops.options.Over(ctx, storage, commitKey)
}

// openState is the state of place while it is open, and errHandle after.
func openState(place *localfs.Folder, now time.Time) (state, error) {
	found, there, err := readState(place, stateName)
	if err == nil && (!there || found.expired(now)) {
		err = errHandle
	}
	return found, err
}

// errKept is what a visit of eachPlace returns that keeps the place.
var errKept = errors.New("the place is kept")

// storages are the names of the folders that hold the drop-offs of a
// storage: its ID.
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

// eachPlace calls visit for each drop-off below top, over or not, while it
// is open. A visit that keeps place returns errKept, and place is then its to
// close. It is called under the folder's lock.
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
			continue // A removal does not hold the lock to its end.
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
