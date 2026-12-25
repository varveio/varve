// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// ErrNotFolder is a name that is a link, anything but a folder, or another
// folder than the one held.
var ErrNotFolder = errors.New("not a folder, or a link to one")

// noStep does nothing. It is the step that an exported method takes between a
// check of a name and the act on it.
func noStep() {}

// Folder is an open folder of Varve's own. A name given to it is one component,
// looked up in the open folder whatever becomes of its path. A name that is a
// link is never followed.
type Folder struct {
	// One of the two has the folder open. A folder opened by a name in another
	// has no root: os.Root follows links that stay inside it.
	root *os.Root
	dir  *os.File
}

// OpenFolder opens the folder at path, which the caller trusts: links in
// path are followed.
func OpenFolder(path string) (*Folder, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &Folder{root: root}, nil
}

// OpenUnlinkedFolder opens the folder at the absolute path. A link anywhere in
// path, or a component that is no folder, fails with ErrNotFolder. On Windows a
// mounted volume on the way is no link (OpenDirectory).
func OpenUnlinkedFolder(ctx context.Context, path string) (*Folder, error) {
	dir, err := OpenDirectory(ctx, path)
	if errors.Is(err, listing.ErrLink) || errors.Is(err, listing.ErrNotDirectory) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: ErrNotFolder}
	}
	if err != nil {
		return nil, err
	}
	return &Folder{dir: dir}, nil
}

// FolderOf is the folder that root has open. Closing either closes both.
func FolderOf(root *os.Root) *Folder { return &Folder{root: root} }

// Close closes the folder.
func (folder *Folder) Close() error {
	if folder.root != nil {
		return folder.root.Close()
	}
	return folder.dir.Close()
}

func (folder *Folder) reopen() (opened *os.File, err error) {
	if folder.root != nil {
		return folder.root.Open(".")
	}
	conn, err := folder.dir.SyscallConn()
	if err != nil {
		return nil, err
	}
	// Control keeps the folder open while the call runs.
	controlErr := conn.Control(func(handle uintptr) { opened, err = reopenAt(int(handle)) })
	if err := errors.Join(controlErr, err); err != nil {
		return nil, err
	}
	return opened, nil
}

// Folder opens the folder name. A link, or anything but a folder, fails with
// ErrNotFolder.
func (folder *Folder) Folder(name string) (*Folder, error) {
	var dir *os.File
	err := folder.at("open", name, func(handle int) (err error) {
		dir, err = openFolderAt(handle, name)
		if isSymlink(err) || isNotDirectory(err) {
			return ErrNotFolder
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &Folder{dir: dir}, nil
}

// FS reads the folder and what is under it, and follows no link: a link is told
// as itself. Its Open opens a file as OpenPath does, and no folder. fs.ReadDir
// lists one.
func (folder *Folder) FS() fs.FS { return folderFS{folder} }

type folderFS struct{ top *Folder }

func (system folderFS) Open(name string) (fs.File, error) {
	file, err := system.top.OpenPath(name)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func (system folderFS) ReadDir(name string) (entries []fs.DirEntry, err error) {
	err = system.top.under(name, func(folder *Folder) error {
		entries, err = folder.Entries()
		return err
	})
	return entries, err
}

func (system folderFS) Stat(name string) (info fs.FileInfo, err error) {
	parent, last := path.Split(name)
	if last == "." {
		opened, err := system.top.reopen()
		if err != nil {
			return nil, err
		}
		info, err := opened.Stat()
		return info, errors.Join(err, opened.Close())
	}
	err = system.top.under(path.Clean(parent), func(folder *Folder) error {
		info, err = folder.Look(last)
		return err
	})
	return info, err
}

// under calls use with the folder at name, whose components are joined by "/".
// "." is folder itself.
func (folder *Folder) under(name string, use func(*Folder) error) error {
	if name == "." {
		return use(folder)
	}
	first, rest, deeper := strings.Cut(name, "/")
	if !deeper {
		rest = "."
	}
	next, err := folder.Folder(first)
	if err != nil {
		return err
	}
	defer next.Close()
	return next.under(rest, use)
}

// Look is what name is, and not what a link there leads to. os.SameFile does
// not take it.
func (folder *Folder) Look(name string) (info fs.FileInfo, err error) {
	err = folder.at("look at", name, func(handle int) error {
		info, err = lookAt(handle, name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return info, nil
}

// Entries are the names in the folder, sorted, each told as Look tells it.
func (folder *Folder) Entries() ([]fs.DirEntry, error) {
	var entries []fs.DirEntry
	opened, err := folder.reopen()
	if err == nil {
		entries, err = entriesOf(opened)
		err = errors.Join(err, opened.Close())
		slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	}
	if err == nil && len(entries) == 0 && folder.leaving("") {
		return nil, &fs.PathError{Op: "read", Path: ".", Err: fs.ErrNotExist}
	}
	return entries, folder.absent("", err)
}

// MakeFolder makes the folder name for its owner. On Windows it has the access
// of the folder it is in. A name that is there is an error matching
// fs.ErrExist.
func (folder *Folder) MakeFolder(name string) error {
	return folder.at("make", name, func(handle int) error { return nameTaken(makeFolderAt(handle, name)) })
}

// MakePrivateFolder makes the folder name, which only this process's account
// can open, and so what is made in it. The folder returned is the one whose
// access was checked, and the caller closes it. A name that is there is an
// error matching fs.ErrExist.
//
// It fails where the disk cannot keep that access. On macOS it fails for a
// folder with an access control list, as one it inherits. The check does not
// see:
//
//   - a macOS volume mounted with ownership ignored, as an external disk can be.
//     The system reports any caller as the owner there.
//   - a network or FUSE volume whose server enforces access lists that macOS does
//     not report.
func (folder *Folder) MakePrivateFolder(name string) (*Folder, error) {
	if err := folder.withHandle(name, func(handle int) error { return nameTaken(makePrivateAt(handle, name)) }); err != nil {
		return nil, err
	}
	made, err := folder.Folder(name)
	if err != nil {
		return nil, err
	}
	if err := made.settlePrivate(); err != nil {
		return nil, errors.Join(err, folder.RemoveFolder(name, made), made.Close())
	}
	return made, nil
}

// settlePrivate clears what the folder, just made, inherited. It then refuses
// the folder unless this process's account alone can open it.
func (folder *Folder) settlePrivate() error {
	opened, err := folder.reopen()
	if err != nil {
		return err
	}
	if err := clearInherited(opened); err != nil {
		return errors.Join(err, opened.Close())
	}
	return errors.Join(checkPrivateFile(opened), opened.Close())
}

// OpenFile opens the regular file name to read it. Anything else there is
// refused as OpenMember refuses it.
func (folder *Folder) OpenFile(name string) (file *os.File, err error) {
	err = folder.withHandle(name, func(handle int) error {
		file, err = openMemberFileAt(handle, name)
		return err
	})
	return file, folder.absent(name, err)
}

// OpenPath opens the regular file at name to read it, its components joined by
// "/". A link anywhere, or anything but a file at the end, is an error matching
// ErrNotRegularFile. One matching fs.ErrNotExist is a name that nothing has,
// that a file is on the way to, or that no file of this system can have.
func (folder *Folder) OpenPath(name string) (*os.File, error) {
	first, rest, deeper := strings.Cut(name, "/")
	if checkMember(context.Background(), first) != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if !deeper {
		file, err := folder.OpenFile(first)
		if err == nil {
			return file, nil
		}
		return nil, folder.refusedPath(first, err)
	}
	next, err := folder.Folder(first)
	if err != nil {
		return nil, folder.refusedPath(first, err)
	}
	defer next.Close()
	return next.OpenPath(rest)
}

func (folder *Folder) refusedPath(name string, err error) error {
	if namesNoFile(err) {
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	is, lookErr := folder.Look(name)
	if lookErr != nil {
		return err
	}
	// Windows shows a junction as an irregular file.
	link := is.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
	switch {
	case link, !errors.Is(err, ErrNotFolder) && !is.Mode().IsRegular():
		return &fs.PathError{Op: "open", Path: name, Err: ErrNotRegularFile}
	case errors.Is(err, ErrNotFolder):
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return err
}

// CreateFile makes the file name, for its owner, and opens it to write. A name
// that is there is an error matching fs.ErrExist.
func (folder *Folder) CreateFile(name string) (file *os.File, err error) {
	err = folder.at("create", name, func(handle int) error {
		file, err = createMemberAt(handle, name)
		return nameTaken(err)
	})
	return file, err
}

// CreatePath is CreateFile of the file at name, its components joined by "/".
// It makes each missing folder on the way, and follows no link.
func (folder *Folder) CreatePath(name string) (*os.File, error) {
	return folder.createPath(name, noStep)
}

// createPath is CreatePath. It calls beforeOpen once the first folder is made,
// before it is opened.
func (folder *Folder) createPath(name string, beforeOpen func()) (*os.File, error) {
	first, rest, deeper := strings.Cut(name, "/")
	if !deeper {
		return folder.CreateFile(first)
	}
	if err := folder.MakeFolder(first); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	beforeOpen()
	next, err := folder.Folder(first)
	if err != nil {
		return nil, err
	}
	defer next.Close()
	return next.CreatePath(rest)
}

// Rename gives the file name the name to in the same folder, where it replaces
// a file.
func (folder *Folder) Rename(name, to string) error {
	if err := checkMember(context.Background(), to); err != nil {
		return err
	}
	return folder.at("rename", name, func(handle int) error { return replaceAt(handle, name, to) })
}

// RenameFolder gives the folder name the name to in the same folder. held is
// that folder, opened from it. A name to that is there is an error matching
// fs.ErrExist, and is not replaced.
//
// Some disks on Linux and macOS have no rename that replaces nothing. An empty
// folder is then made at to, and the folder is renamed onto it. A process of an
// account that may write in the folder can act between those two calls. An
// empty folder that it puts at to is replaced. A file or link there is replaced
// only when it has put one at name too. Nothing else is replaced.
//
// It fails with ErrNotFolder when name is not held, checked before the rename
// and after it. Between a check and the rename, such a process can still put
// another in its place, which is then renamed. That one is given its name back.
// When the name was taken again it keeps the name to, and the error matches
// fs.ErrExist too.
func (folder *Folder) RenameFolder(name string, held *Folder, to string) error {
	return folder.renameFolder(name, held, to, noStep)
}

// renameFolder is RenameFolder. It calls between once after the first check, and
// again after the rename.
func (folder *Folder) renameFolder(name string, held *Folder, to string, between func()) error {
	if err := folder.checkHeld(name, held); err != nil {
		return err
	}
	between()
	if err := folder.renameNew(name, to); err != nil {
		return err
	}
	between()
	if err := folder.checkHeld(to, held); err != nil {
		return errors.Join(err, folder.renameNew(to, name))
	}
	return nil
}

// renameNew gives the folder name the name to, and fails when that is there.
// RenameFolder says what it can replace all the same.
func (folder *Folder) renameNew(name, to string) error {
	if err := checkMember(context.Background(), to); err != nil {
		return err
	}
	return folder.at("rename", name, func(handle int) error { return nameTaken(renameFolderAt(handle, name, to)) })
}

// at is withHandle, whose failure says what was done to name. A refusal that
// comes of another removal of name matches fs.ErrNotExist.
func (folder *Folder) at(op, name string, use func(handle int) error) error {
	return folder.absent(name, folder.try(op, name, use))
}

// try is at, but leaves such a refusal as it is, for settled.
func (folder *Folder) try(op, name string, use func(handle int) error) error {
	if err := checkMember(context.Background(), name); err != nil {
		return err
	}
	return folder.withHandle(name, func(handle int) error {
		if err := use(handle); err != nil {
			return &fs.PathError{Op: op, Path: name, Err: err}
		}
		return nil
	})
}

func (folder *Folder) checkHeld(name string, held *Folder) error {
	var named, opened fileMetadata
	err := folder.at("look at", name, func(handle int) (err error) {
		named, err = statFileAt(handle, name)
		return err
	})
	if err != nil {
		return err
	}
	err = held.withHandle("", func(handle int) (err error) {
		opened, err = statFile(handle)
		return err
	})
	if err != nil {
		return err
	}
	if !sameFolder(named, opened) {
		return &fs.PathError{Op: "open", Path: name, Err: ErrNotFolder}
	}
	return nil
}

func sameFolder(named, opened fileMetadata) bool {
	return named.Mode == modeDirectory && named.Device == opened.Device && named.Inode == opened.Inode
}

// Publish gives the file name the name to in the folder other. A name that is
// there is an error matching fs.ErrExist, and is not replaced. Where the disk
// has no such rename, the file keeps its first name too.
func (folder *Folder) Publish(name string, other *Folder, to string) error {
	return folder.withHandle(name, func(from int) error {
		return other.withHandle(to, func(target int) error { return publishAt(from, name, target, to) })
	})
}

// RemoveFolder removes the empty folder name. held is that folder, opened from
// it. When name is another, or it cannot be told, it fails with ErrNotFolder.
// Between that check and the removal, a process of an account that may write in
// the folder can still put another in its place. Only an empty folder is
// removed even then, never a file, a link or a folder with anything in it.
func (folder *Folder) RemoveFolder(name string, held *Folder) error {
	return folder.removeFolder(name, held, noStep, time.Sleep)
}

// removeFolder is RemoveFolder. It calls between after each check, before the
// removal, and waits with pause.
func (folder *Folder) removeFolder(name string, held *Folder, between func(), pause func(time.Duration)) error {
	err := folder.settled(pause, func() error {
		if err := folder.checkHeld(name, held); err != nil {
			return err
		}
		between()
		return folder.removeEmpty(name)
	})
	if beingRemoved(err) {
		return fmt.Errorf("%w: %w", ErrNotFolder, err)
	}
	return err
}

// RemoveEmptyFolder removes the empty folder that has the name, whichever it
// is. One with anything in it stays. Anything but a folder stays too, and is an
// error matching ErrNotFolder.
func (folder *Folder) RemoveEmptyFolder(name string) error {
	return folder.settled(time.Sleep, func() error { return folder.removeEmpty(name) })
}

func (folder *Folder) removeEmpty(name string) error {
	return folder.try("remove", name, func(handle int) error {
		err := removeFolderAt(handle, name)
		if isNotDirectory(err) {
			return ErrNotFolder
		}
		return err
	})
}

// settled is what remove comes to once every other removal that meets it has
// ended. On Windows a name that another removes is refused for a moment
// (beingRemoved). A refusal that lasts for about a second is the answer. In a
// folder that is itself removed every name is gone. pause waits before a
// refused removal is tried again.
func (folder *Folder) settled(pause func(time.Duration), remove func() error) error {
	for wait := time.Millisecond; ; wait *= 2 {
		err := remove()
		if !beingRemoved(err) || wait > 512*time.Millisecond {
			return err
		}
		if folder.leaving("") {
			return fs.ErrNotExist
		}
		pause(wait)
	}
}

// absent is err, or an error matching fs.ErrNotExist when another removal of
// name is what refused it. "" is the folder.
func (folder *Folder) absent(name string, err error) error {
	if beingRemoved(err) && folder.leaving(name) {
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return err
}

// leaving reports whether name, or the folder itself, is removed or about to
// be. A folder that cannot be opened again is: it was opened to be read.
func (folder *Folder) leaving(name string) bool {
	opened, err := folder.reopen()
	if err != nil {
		return beingRemoved(err) || errors.Is(err, fs.ErrNotExist)
	}
	defer opened.Close()
	return leavingAt(int(opened.Fd()), name)
}

// Remove removes the file or link name. A folder there stays, and is an error.
func (folder *Folder) Remove(name string) error {
	return folder.remove(name, time.Sleep)
}

// remove is Remove, which waits with pause.
func (folder *Folder) remove(name string, pause func(time.Duration)) error {
	return folder.settled(pause, func() error { return folder.removeFile(name) })
}

func (folder *Folder) removeFile(name string) error {
	return folder.try("remove", name, func(handle int) error { return removeFileAt(handle, name) })
}

// RemoveAll removes name and, when it is a folder, what is in it. It follows no
// link, and a name that is not there is no error.
//
// It holds a descriptor for each folder on the way down. A tree deeper than the
// process has descriptors is an error, and what is below that depth stays.
func (folder *Folder) RemoveAll(name string) error {
	return folder.removeTree(name, noStep, time.Sleep)
}

// removeTree is RemoveAll. It calls beforeOpen once name was not removed as a
// file, before it is opened as a folder, and waits with pause.
func (folder *Folder) removeTree(name string, beforeOpen func(), pause func(time.Duration)) error {
	err := folder.settled(pause, func() error { return folder.removeAll(name, beforeOpen) })
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (folder *Folder) removeAll(name string, beforeOpen func()) error {
	err := folder.removeFile(name)
	if err == nil || errors.Is(err, fs.ErrNotExist) || beingRemoved(err) {
		return err
	}
	beforeOpen()
	held, openErr := folder.Folder(name)
	if errors.Is(openErr, ErrNotFolder) {
		return err // It is a file, which cannot be removed.
	}
	// An empty folder is removed even when it cannot be read.
	err = openErr
	if openErr == nil {
		err = errors.Join(held.empty(), held.Close())
	}
	if removeErr := folder.removeEmpty(name); err == nil || removeErr == nil || errors.Is(removeErr, fs.ErrNotExist) {
		return removeErr
	}
	return err
}

// removeBatch is how many names of a folder RemoveAll reads at once.
const removeBatch = 128

// empty removes what is in the folder, as far as it can. A system may leave
// names out of a listing while others are removed, so it lists until nothing
// more goes. The error is what the last listing met.
func (folder *Folder) empty() error {
	for {
		removed, err := folder.emptyOnce()
		if !removed {
			return err
		}
	}
}

// emptyOnce lists the folder once and removes each name. It reports whether it
// removed any. It lists by the descriptor held, and opens no second one.
func (folder *Folder) emptyOnce() (removed bool, err error) {
	if _, err := folder.dir.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	for {
		names, readErr := folder.dir.Readdirnames(removeBatch)
		for _, name := range names {
			removeErr := folder.removeAll(name, noStep)
			if removeErr == nil {
				removed = true
			} else if !errors.Is(removeErr, fs.ErrNotExist) {
				err = errors.Join(err, removeErr)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return removed, err
		}
		if readErr != nil {
			return removed, errors.Join(err, readErr)
		}
	}
}

// Sync asks the system to write the names in the folder to the disk. Nothing is
// promised after a loss of power: that is up to the system and the disk. On
// Windows it does nothing.
func (folder *Folder) Sync() error {
	return folder.withHandle("", syncDirectoryAt)
}

// withHandle calls use with a handle of the folder, once name is one component.
// "" is no name.
func (folder *Folder) withHandle(name string, use func(handle int) error) error {
	if name != "" {
		if err := checkMember(context.Background(), name); err != nil {
			return err
		}
	}
	opened, err := folder.reopen()
	if err != nil {
		return folder.absent("", err)
	}
	return errors.Join(use(int(opened.Fd())), opened.Close())
}
