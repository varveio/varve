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
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
)

const (
	// maxNameBytes is the longest allowed file path in bytes.
	maxNameBytes = 1024

	// maxComponentBytes is the longest allowed path component in bytes.
	maxComponentBytes = 255

	// maxReadBuffer caps the per-upload in-memory read buffer while allowing
	// larger disk reservation steps.
	maxReadBuffer = 256 << 10
)

var errFileExists = refused("name", "file_exists", "the drop-off has a file of that name with other bytes, or one whose name clashes with it")

// File is one file uploaded to an Upload drop-off.
type File struct {
	Storage extid.StorageID
	Handle  string
	Name    string // Slash-separated path inside the drop-off.
	Body    io.Reader

	// Check refuses a missing storage. It is called again after Body arrives.
	Check func(context.Context) error
}

// Stored describes a file stored in a drop-off.
type Stored struct {
	SizeBytes int64
	SHA256    string // Lowercase hexadecimal digest.
}

// Put receives file and stores it in its Upload drop-off after running
// validation checks in order. Stored files survive process restarts, but are
// not fsynced for power-loss durability.
//
// Refusals return an *apierr.Error and leave no file behind. Body read errors
// are returned directly, and context cancellation returns context.Cause(ctx).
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
	// Once the body has arrived, finish publishing regardless of client cancellation.
	if err := receiving.keep(context.WithoutCancel(ctx), stored); err != nil {
		// The drop-off may have ended while this upload held it.
		ended = true
		return Stored{}, err
	}
	return stored, nil
}

// CheckName validates a drop-off file path using the same cross-platform rules
// on every operating system.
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
	// Accept only names that are also valid on Windows servers.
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

// reception tracks an in-flight upload. It holds a receiving turn and a shared
// lock on the drop-off so neither cleanup nor commit can claim it.
type reception struct {
	drops *DropOffs
	file  File
	top   *localfs.Folder
	place *localfs.Folder
	files *localfs.Folder
	state state
	name  string // STORAGE-ID/NAME identifying the drop-off.
	turn  turn

	// shared holds the shared drop-off lock.
	shared *os.File

	// earlier is an existing file with the exact same path; others is the
	// combined byte size of the drop-off's other files.
	earlier fs.FileInfo
	others  int64
}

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

// checkRoom refuses name clashes or file-count overflows, records earlier if
// the exact path already exists, and returns current usage.
func (receiving *reception) checkRoom() (used, error) {
	var err error
	if receiving.earlier, err = named(receiving.files, receiving.file.Name); err != nil {
		return used{}, err
	}
	has, err := readUsed(receiving.place)
	if err == nil && receiving.earlier == nil && has.Files >= receiving.drops.limits.Files {
		err = refused("name", "too_many_files", "the drop-off has as many files as it may hold")
	}
	return has, err
}

// inParent calls use with the parent folder of name under files and its final
// component. When createDirs is true, missing intermediate folders are created
// and removed if use fails.
func inParent(files *localfs.Folder, name string, createDirs bool, use func(parent *localfs.Folder, last string) error) error {
	first, rest, deeper := strings.Cut(name, "/")
	if !deeper {
		return use(files, first)
	}
	made := false
	if createDirs {
		err := files.MakeFolder(first)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		made = err == nil
	}
	folder, err := files.Folder(first)
	if err == nil {
		err = errors.Join(inParent(folder, rest, createDirs, use), folder.Close())
	}
	if err != nil && made {
		// Remove empty folders created on a failed upload so they cannot clash later.
		return errors.Join(err, files.RemoveEmptyFolder(first))
	}
	return err
}

// named returns the regular file at name under files, or nil if absent. It
// refuses clashes with non-regular entries, directories, files along the path,
// or case-only spelling mismatches on case-insensitive filesystems.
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
	exact, err := exactSpelling(files, name)
	if err != nil {
		return nil, err
	}
	if !exact {
		return nil, errFileExists
	}
	return found, nil
}

// exactSpelling reports whether every component of name matches the exact
// on-disk spelling under files, catching case-insensitive repeat mismatches.
func exactSpelling(files *localfs.Folder, name string) (bool, error) {
	first, rest, deeper := strings.Cut(name, "/")
	entries, err := files.Entries()
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(entries, func(entry fs.DirEntry) bool { return entry.Name() == first }) {
		return false, nil
	}
	if !deeper {
		return true, nil
	}
	next, err := files.Folder(first)
	if err != nil {
		return false, err
	}
	defer next.Close()
	return exactSpelling(next, rest)
}

// read receives the upload body and returns its size and digest. Repeats are
// hashed without writing a temporary part file.
func (receiving *reception) read(ctx context.Context) (Stored, error) {
	if receiving.earlier != nil {
		return receiving.copyBody(ctx, func(size int64, _ []byte, _ bool) error {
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
	// Close part even if the body reader panics, before end removes it.
	defer part.Close()
	var reserved int64
	stored, err := receiving.copyBody(ctx, func(size int64, next []byte, done bool) error {
		if size > reserved {
			var reserveErr error
			reserved, reserveErr = receiving.reserve(ctx, part, size, reserved, done)
			if reserveErr != nil {
				return reserveErr
			}
		}
		if _, err := part.Write(next); err != nil {
			return notStored(err)
		}
		return nil
	})
	if err != nil {
		return Stored{}, err
	}
	if reserved > stored.SizeBytes {
		if err := part.Truncate(stored.SizeBytes); err != nil {
			return Stored{}, notStored(err)
		}
	}
	if err := part.Close(); err != nil {
		return Stored{}, notStored(err)
	}
	return stored, nil
}

// copyBody reads the upload body into a bounded buffer and passes each chunk
// to keep with the cumulative byte count and whether EOF has been reached.
func (receiving *reception) copyBody(ctx context.Context, keep func(size int64, next []byte, done bool) error) (Stored, error) {
	var size int64
	digest := sha256.New()
	bufSize := min(max(receiving.drops.limits.Step, 1), maxReadBuffer)
	buffer := make([]byte, bufSize)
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
			if err := keep(size, buffer[:filled], readErr == io.EOF); err != nil {
				return Stored{}, err
			}
			digest.Write(buffer[:filled])
		}
		if readErr == io.EOF {
			return Stored{SizeBytes: size, SHA256: hex.EncodeToString(digest.Sum(nil))}, nil
		}
	}
}

// reserve extends part to cover at least size bytes before writing so other
// requests count them against limits. It reserves in Step-sized chunks while
// staying within MaxBytes and HeldBytes.
func (receiving *reception) reserve(ctx context.Context, part *os.File, size, reserved int64, exact bool) (int64, error) {
	drops, top := receiving.drops, receiving.top
	unlock, err := drops.lock(ctx, top)
	if err != nil {
		return reserved, err
	}
	defer unlock()
	has, err := readUsed(receiving.place)
	if err != nil {
		return reserved, err
	}
	maxForDropOff := receiving.state.MaxBytes - has.Bytes
	if size > maxForDropOff {
		return reserved, receiving.tooLarge()
	}
	_, ofPlace, err := drops.arriving(top, receiving.turn.name, receiving.name)
	if err != nil {
		return reserved, err
	}
	availForDropOff := maxForDropOff - ofPlace
	if size > availForDropOff {
		return reserved, unavailable("another file being sent to the drop-off leaves no room for this one; send it again later")
	}
	others, err := drops.holds(top, receiving.turn.name)
	if err != nil {
		return reserved, err
	}
	availForServer := drops.limits.HeldBytes - others
	if size > availForServer {
		return reserved, unavailable("the server holds as many bytes of drop-offs as it may; send the file again later")
	}
	target := size
	if !exact {
		step := min(int64(drops.limits.Step), max(1, receiving.state.MaxBytes/4))
		target = min(max(size, reserved+step), availForDropOff, availForServer)
	}
	if err := part.Truncate(target); err != nil {
		return reserved, notStored(err)
	}
	return target, nil
}

func (receiving *reception) tooLarge() error {
	most := receiving.state.MaxBytes
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("the drop-off's files together are longer than %d bytes", most),
		map[string]any{"limit_bytes": most}).WithHTTPStatus(http.StatusRequestEntityTooLarge)
}

// keep publishes the received part into the drop-off or verifies an identical
// repeat upload. Concurrent uploads may have finished meanwhile, so room and
// state are re-checked under the folder lock.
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
			// A case-insensitive disk matched another file with the same name.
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
		return nil
	}
	return receiving.publish(used{Files: has.Files + 1, Bytes: has.Bytes + stored.SizeBytes})
}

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

// publish moves the temporary part into the drop-off without replacing any
// existing file. Usage is written first; if the process stops before publish
// finishes, turn.recover removes used so files are recounted.
func (receiving *reception) publish(has used) error {
	if err := writeUsed(receiving.place, has); err != nil {
		return err
	}
	err := inParent(receiving.files, receiving.file.Name, true, func(parent *localfs.Folder, last string) error {
		return receiving.top.Publish(partOf(receiving.turn.name), parent, last)
	})
	if err != nil {
		return notStored(errors.Join(err, removeIfThere(receiving.place, usedName)))
	}
	return nil
}

func (receiving *reception) end() {
	if receiving.shared != nil {
		_ = release(receiving.shared)
	}
	if receiving.turn.held != nil {
		// Anything that cannot be removed now is cleared by the next turn holder.
		_ = receiving.turn.release()
	}
	for _, folder := range []*localfs.Folder{receiving.files, receiving.place, receiving.top} {
		if folder != nil {
			_ = folder.Close()
		}
	}
}
