// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
)

const (
	// maxNameBytes is the longest name of a file.
	maxNameBytes = 1024

	// maxComponentBytes is the longest component of one.
	maxComponentBytes = 255
)

// errFileExists refuses a name for the file the drop-off has already.
var errFileExists = refused("name", "file_exists", "the drop-off has a file of that name with other bytes, or one whose name clashes with it")

// File is one file a client sends to an Upload drop-off.
type File struct {
	Storage extid.StorageID
	Handle  string
	Name    string // Its path in the drop-off, components joined by "/".
	Body    io.Reader

	// Check refuses a storage that is not there. It is called again once
	// Body has arrived.
	Check func(context.Context) error
}

// Stored is a file a drop-off has.
type Stored struct {
	SizeBytes int64
	SHA256    string // In lowercase hexadecimal.
}

// Put receives file and keeps it. Before it reads Body it checks the name, the
// storage, the handle, that a turn is free and that the drop-off takes one
// more file of that name. It counts the bytes as they arrive. A file it
// returns is on the disk, and stays when the process stops. Nothing is
// promised of its name after a loss of power (localfs.Folder.Sync).
// A refusal is an *apierr.Error and keeps nothing of the file; a failure
// to read Body is returned as Body gave it, and the end of ctx as its cause.
func (drops *DropOffs) Put(ctx context.Context, file File) (Stored, error) {
	if err := CheckName(file.Name); err != nil {
		return Stored{}, err
	}
	if err := file.Check(ctx); err != nil {
		return Stored{}, err
	}
	receiving, err := drops.receive(ctx, file)
	if err != nil {
		return Stored{}, err
	}
	ended := false
	defer func() {
		receiving.end()
		if ended {
			drops.cleanBehind()
		}
	}()

	stored, err := receiving.read(ctx)
	if err != nil {
		return Stored{}, err
	}
	// The body has arrived: neither its deadline nor its client ends the call.
	if err := receiving.keep(context.WithoutCancel(ctx), stored); err != nil {
		// The drop-off can have ended while this held it.
		ended = true
		return Stored{}, err
	}
	return stored, nil
}

// CheckName refuses a name that no drop-off takes. The rule is the same
// on every system.
func CheckName(name string) error {
	invalid := func(problem string) error {
		return apierr.New(apierr.CodeInvalidRequest, `"name" `+problem, map[string]any{"field": "name"})
	}
	switch {
	case name == "" || len(name) > maxNameBytes:
		return invalid(fmt.Sprintf("is not 1 to %d bytes long", maxNameBytes))
	case !utf8.ValidString(name):
		return invalid("is not UTF-8")
	case strings.ContainsAny(name, "\\\x00"):
		return invalid(`holds "\" or NUL`)
	}
	// A listing taken here is one that a server on Windows takes too.
	if !fileuri.ValidWindowsComponents(name) {
		return invalid("is not a name that Windows takes for a file")
	}
	for component := range strings.SplitSeq(name, "/") {
		switch {
		case component == "" || component == "." || component == "..":
			return invalid(`has a component that is empty, "." or ".."`)
		case len(component) > maxComponentBytes:
			return invalid(fmt.Sprintf("has a component longer than %d bytes", maxComponentBytes))
		}
	}
	return nil
}

// reception is one file being received. It holds a turn, and its drop-off
// open and shared, so that no cleanup and no commit takes that from it.
type reception struct {
	drops *DropOffs
	file  File
	top   *localfs.Folder
	place *localfs.Folder
	files *localfs.Folder
	state state
	name  string // STORAGE-ID/NAME, the drop-off's.
	turn  turn

	// shared is the drop-off's lock.
	shared *os.File

	// earlier is the file of this name that the drop-off has already, and
	// others the bytes of its other files, when there is one.
	earlier fs.FileInfo
	others  int64
}

// receive makes the checks that come before the body.
func (drops *DropOffs) receive(ctx context.Context, file File) (*reception, error) {
	top, err := drops.open(false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errHandle
	}
	if err != nil {
		return nil, err
	}
	receiving := &reception{drops: drops, file: file, top: top, name: path.Join(file.Storage.String(), nameOf(file.Handle))}
	if err := receiving.begin(ctx); err != nil {
		receiving.end()
		return nil, err
	}
	return receiving, nil
}

func (receiving *reception) begin(ctx context.Context) error {
	drops, file := receiving.drops, receiving.file
	unlock, err := drops.lock(ctx, receiving.top)
	if err != nil {
		return err
	}
	defer unlock()

	receiving.place, receiving.state, err = drops.findOpen(ctx, receiving.top, file.Storage, file.Handle)
	if err != nil {
		return err
	}
	if receiving.state.Kind != Upload {
		return errHandle
	}
	receiving.turn, err = drops.takeTurn(receiving.top, path.Join(receiving.name, file.Name))
	if err != nil {
		return err
	}
	if receiving.shared, err = openLock(receiving.place, lockName); err != nil {
		return err
	}
	free, err := localfs.TryLock(receiving.shared, false)
	if err != nil {
		return err
	}
	if !free {
		return unavailable("the drop-off is being committed; send the file again later")
	}
	if receiving.files, err = receiving.place.Folder(filesName); err != nil {
		return err
	}
	has, err := receiving.checkRoom()
	if receiving.earlier != nil {
		receiving.others = has.Bytes - receiving.earlier.Size()
	}
	return err
}

// checkRoom refuses a name that clashes or is one too many, sets earlier,
// and returns what the drop-off has. It is called under the folder's lock.
func (receiving *reception) checkRoom() (used, error) {
	var err error
	if receiving.earlier, err = named(receiving.files, receiving.file.Name); err != nil {
		return used{}, err
	}
	has, err := readUsed(receiving.place)
	if err == nil && receiving.earlier == nil && has.Files >= receiving.drops.limits.files {
		err = refused("name", "too_many_files", "the drop-off has as many files as it may hold")
	}
	return has, err
}

// inParent calls use with the folder in files that holds the file name, and
// name's last component. A missing folder on the way is made when make, and
// removed again when use fails. When use succeeds, the names on the way last.
func inParent(files *localfs.Folder, name string, make bool, use func(parent *localfs.Folder, last string) error) error {
	first, rest, deeper := strings.Cut(name, "/")
	if !deeper {
		if err := use(files, first); err != nil || !make {
			return err
		}
		return files.Sync()
	}
	made := false
	if make {
		err := files.MakeFolder(first)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		made = err == nil
	}
	folder, err := files.Folder(first)
	if err == nil {
		err = errors.Join(inParent(folder, rest, make, use), folder.Close())
	}
	switch {
	case err != nil && made:
		// It would clash with a later name.
		return errors.Join(err, files.RemoveEmptyFolder(first))
	case err == nil && make:
		return files.Sync()
	}
	return err
}

// named is the file name in files, or nil when there is none. It refuses a
// name that clashes with a file there: one of them would be a folder of the
// other. A link, or anything but a file, clashes too.
func named(files *localfs.Folder, name string) (found fs.FileInfo, err error) {
	err = inParent(files, name, false, func(parent *localfs.Folder, last string) error {
		found, err = parent.Look(last)
		if err == nil && !found.Mode().IsRegular() {
			return errFileExists
		}
		return err
	})
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case errors.Is(err, localfs.ErrNotFolder):
		return nil, errFileExists
	case err != nil:
		return nil, err
	}
	return found, nil
}

// read receives the body, and returns what it was. A repeat is not written:
// only its digest matters.
func (receiving *reception) read(ctx context.Context) (Stored, error) {
	if receiving.earlier != nil {
		return receiving.copyBody(ctx, func(size int64, _ []byte) error {
			if receiving.others+size > receiving.state.MaxBytes {
				return receiving.tooLarge()
			}
			return nil
		})
	}
	part, err := receiving.top.CreateFile(partOf(receiving.turn.name))
	if err != nil {
		return Stored{}, notStored(err)
	}
	// Whatever ends the body, a panic of its reader too, the file is closed
	// before the reception removes it. Once it is closed below, this does
	// nothing.
	defer part.Close()
	stored, err := receiving.copyBody(ctx, func(size int64, next []byte) error {
		if err := receiving.reserve(ctx, part, size); err != nil {
			return err
		}
		if _, err := part.Write(next); err != nil {
			return notStored(err)
		}
		return nil
	})
	if err != nil {
		return Stored{}, err
	}
	if err := errors.Join(part.Sync(), part.Close()); err != nil {
		return Stored{}, notStored(err)
	}
	return stored, nil
}

// copyBody reads the body in steps, and gives each to keep with the size of
// the body up to its end.
func (receiving *reception) copyBody(ctx context.Context, keep func(size int64, next []byte) error) (Stored, error) {
	var size int64
	digest := sha256.New()
	buffer := make([]byte, receiving.drops.limits.step)
	for {
		filled := 0
		var readErr error
		for filled < len(buffer) && readErr == nil {
			if ctx.Err() != nil {
				return Stored{}, context.Cause(ctx)
			}
			var n int
			n, readErr = receiving.file.Body.Read(buffer[filled:])
			filled += n
		}
		if readErr != nil && readErr != io.EOF {
			return Stored{}, readErr
		}
		if filled > 0 {
			size += int64(filled)
			if err := keep(size, buffer[:filled]); err != nil {
				return Stored{}, err
			}
			digest.Write(buffer[:filled])
		}
		if readErr == io.EOF {
			return Stored{SizeBytes: size, SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
		}
	}
}

// reserve makes part, the file being received, size bytes long before they
// are written, so that every other request counts them. It refuses what the
// drop-off, or the folder, has no room for. Removing part gives them back.
func (receiving *reception) reserve(ctx context.Context, part *os.File, size int64) error {
	drops, top := receiving.drops, receiving.top
	unlock, err := drops.lock(ctx, top)
	if err != nil {
		return err
	}
	defer unlock()
	has, err := readUsed(receiving.place)
	if err != nil {
		return err
	}
	if has.Bytes+size > receiving.state.MaxBytes {
		return receiving.tooLarge()
	}
	_, ofPlace, err := drops.arriving(top, receiving.turn.name, receiving.name)
	if err != nil {
		return err
	}
	if has.Bytes+ofPlace+size > receiving.state.MaxBytes {
		return unavailable("another file being sent to the drop-off leaves no room for this one; send it again later")
	}
	others, err := drops.holds(top, receiving.turn.name)
	if err != nil {
		return err
	}
	if others+size > drops.limits.heldBytes {
		return unavailable("the server holds as many bytes of drop-offs as it may; send the file again later")
	}
	if err := part.Truncate(size); err != nil {
		return notStored(err)
	}
	return nil
}

func (receiving *reception) tooLarge() error {
	most := receiving.state.MaxBytes
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("the drop-off's files together are longer than %d bytes", most),
		map[string]any{"limit_bytes": most}).WithHTTPStatus(http.StatusRequestEntityTooLarge)
}

// keep makes the file received one of the drop-off's, or answers for the
// one that is there. Other files can have come since the body began, so the
// name is checked again.
func (receiving *reception) keep(ctx context.Context, stored Stored) error {
	drops, file := receiving.drops, receiving.file
	repeat := receiving.earlier != nil
	if repeat {
		if err := receiving.checkSame(stored); err != nil {
			return err
		}
	}

	unlock, err := drops.lock(ctx, receiving.top)
	if err != nil {
		return err
	}
	defer unlock()
	var has used
	if !repeat {
		if has, err = receiving.checkRoom(); err != nil {
			return err
		}
		if receiving.earlier != nil {
			// A disk that ignores case took another name for this one.
			return errFileExists
		}
	}
	if err := file.Check(ctx); err != nil {
		return err
	}
	if _, err := openState(receiving.place, drops.options.Now()); err != nil {
		return err
	}
	if repeat {
		// The first answer can have been lost before the names were synced.
		return notStoredOrNil(inParent(receiving.files, file.Name, true, func(*localfs.Folder, string) error { return nil }))
	}
	return receiving.publish(used{Files: has.Files + 1, Bytes: has.Bytes + stored.SizeBytes})
}

// checkSame refuses a body that is not the earlier file's.
func (receiving *reception) checkSame(stored Stored) error {
	return inParent(receiving.files, receiving.file.Name, false, func(parent *localfs.Folder, last string) error {
		file, err := parent.OpenFile(last)
		if err != nil {
			return err
		}
		defer file.Close()
		digest := sha256.New()
		size, err := io.Copy(digest, file)
		if err != nil {
			return err
		}
		if size != stored.SizeBytes || hex.EncodeToString(digest.Sum(nil)) != stored.SHA256 {
			return errFileExists
		}
		return nil
	})
}

// publish gives the synced part its name in the drop-off, which then has
// what has says. The rename replaces nothing. The count is written first: a
// process that stops between the two leaves its turn's target, by which the
// next holder of the turn has the files counted again (turn.recover).
func (receiving *reception) publish(has used) error {
	if err := writeUsed(receiving.place, has); err != nil {
		return err
	}
	err := inParent(receiving.files, receiving.file.Name, true, func(parent *localfs.Folder, last string) error {
		if err := receiving.top.Publish(partOf(receiving.turn.name), parent, last); err != nil {
			return err
		}
		if err := parent.Sync(); err != nil {
			return errors.Join(err, parent.Remove(last))
		}
		return nil
	})
	if err != nil {
		return notStored(errors.Join(err, removeIfThere(receiving.place, usedName)))
	}
	return nil
}

func notStoredOrNil(err error) error {
	if err == nil {
		return nil
	}
	return notStored(err)
}

// end gives back all that the reception holds, and removes what has
// arrived of a file that was not kept.
func (receiving *reception) end() {
	if receiving.shared != nil {
		_ = release(receiving.shared)
	}
	if receiving.turn.held != nil {
		// What it cannot remove, the next holder of the turn does.
		_ = receiving.turn.release()
	}
	for _, folder := range []*localfs.Folder{receiving.files, receiving.place, receiving.top} {
		if folder != nil {
			_ = folder.Close()
		}
	}
}
