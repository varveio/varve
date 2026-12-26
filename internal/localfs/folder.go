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
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/varveio/swath/reader/listing"
)

// ErrNotFolder reports a name that is a link, not a folder, or a different
// folder than the one held open.
var ErrNotFolder = errors.New("not a folder, or a link to one")

// ErrNoRoot reports that a Folder has no backing os.Root for OpenRoot.
// Folders returned by OpenFolder, OpenUnlinkedFolder, and FolderOf support
// OpenRoot; child folders opened with Folder or MakePrivateFolder do not.
var ErrNoRoot = errors.New("folder has no root handle")

// Folder is an open folder owned by Varve. Every single-component name is
// resolved relative to the held descriptor, regardless of path renames.
// Links at member names are never followed.
type Folder struct {
	dir  *os.File
	root *os.Root
}

// OpenFolder opens the folder at path. The caller trusts path, so links in
// path itself are followed.
func OpenFolder(path string) (*Folder, error) {
	tmp, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	// Clone via tmp.OpenRoot(".") and close tmp so the retained Root handle
	// opens with FILE_SHARE_DELETE on Windows and does not pin path against
	// rename or deletion.
	root, err := tmp.OpenRoot(".")
	closeTmp := tmp.Close()
	if err != nil {
		return nil, errors.Join(err, closeTmp)
	}
	if closeTmp != nil {
		return nil, errors.Join(closeTmp, root.Close())
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return &Folder{dir: dir, root: root}, nil
}

// OpenUnlinkedFolder opens the folder at the absolute path. A link anywhere in
// path, or a non-folder component, fails with ErrNotFolder. On Windows a
// mounted volume along the way is not treated as a link (OpenDirectory).
func OpenUnlinkedFolder(ctx context.Context, path string) (*Folder, error) {
	dir, err := OpenDirectory(ctx, path)
	if errors.Is(err, listing.ErrLink) || errors.Is(err, listing.ErrNotDirectory) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: ErrNotFolder}
	}
	if err != nil {
		return nil, err
	}
	root, err := openCheckedRoot(dir, path)
	if err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	return &Folder{dir: dir, root: root}, nil
}

func openCheckedRoot(dir *os.File, path string) (*os.Root, error) {
	openPath := filepath.Clean(path)
	if runtime.GOOS != "windows" {
		if strings.HasSuffix(openPath, "/") {
			openPath += "."
		} else {
			openPath += "/."
		}
	}
	tmp, err := os.OpenRoot(openPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if errors.Is(err, syscall.ENOTDIR) || isNotDirectory(err) || isSymlink(err) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: ErrNotFolder}
	}
	if err != nil {
		return nil, err
	}
	// Clone via tmp.OpenRoot(".") and close tmp so the retained Root handle
	// opens with FILE_SHARE_DELETE on Windows.
	root, err := tmp.OpenRoot(".")
	closeTmp := tmp.Close()
	if err != nil {
		return nil, errors.Join(err, closeTmp)
	}
	if closeTmp != nil {
		return nil, errors.Join(closeTmp, root.Close())
	}
	dirInfo, err := dir.Stat()
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	if !os.SameFile(dirInfo, rootInfo) {
		return nil, errors.Join(&fs.PathError{Op: "open", Path: path, Err: ErrNotFolder}, root.Close())
	}
	return root, nil
}

// FolderOf opens a Folder for the directory that root holds open. The returned
// Folder owns its own descriptors and must be closed independently of root.
func FolderOf(root *os.Root) (*Folder, error) {
	cloned, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	dir, err := cloned.Open(".")
	if err != nil {
		return nil, errors.Join(err, cloned.Close())
	}
	return &Folder{dir: dir, root: cloned}, nil
}

// OpenChildRoot opens the single-component child folder name inside parent as
// an os.Root without following links or blocking on a named pipe. A link,
// non-folder, or folder replaced during the open fails with ErrNotFolder. A
// missing entry fails with fs.ErrNotExist.
func OpenChildRoot(parent *os.Root, name string) (*os.Root, error) {
	if err := checkMember(context.Background(), name); err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	parentDir, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	parentFolder := &Folder{dir: parentDir}
	verified, err := parentFolder.Folder(name)
	closeParentErr := parentDir.Close()
	if err != nil {
		return nil, errors.Join(err, closeParentErr)
	}
	if closeParentErr != nil {
		return nil, errors.Join(closeParentErr, verified.Close())
	}
	defer verified.Close()

	verifiedInfo, err := verified.Stat()
	if err != nil {
		return nil, err
	}
	openName := name
	if runtime.GOOS != "windows" {
		// On Unix, os.Root opens the last component without O_DIRECTORY, which
		// would block on a FIFO swapped in after verified opened; appending
		// "/." forces O_DIRECTORY on name.
		openName = name + "/."
	}
	child, err := parent.OpenRoot(openName)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || isNotDirectory(err) || isSymlink(err) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: ErrNotFolder}
	}
	if err != nil {
		return nil, err
	}
	openedInfo, err := child.Stat(".")
	if err != nil {
		return nil, errors.Join(err, child.Close())
	}
	afterInfo, err := parent.Lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.Join(err, child.Close())
	}
	if err != nil || !afterInfo.IsDir() || !os.SameFile(verifiedInfo, openedInfo) || !os.SameFile(openedInfo, afterInfo) {
		return nil, errors.Join(&fs.PathError{Op: "open", Path: name, Err: ErrNotFolder}, child.Close())
	}
	return child, nil
}

// HasRoot reports whether folder holds a backing os.Root and therefore
// supports OpenRoot. Folders opened with OpenFolder, OpenUnlinkedFolder, or
// FolderOf return true; child folders opened with Folder or MakePrivateFolder
// return false.
func (folder *Folder) HasRoot() bool {
	return folder != nil && folder.root != nil
}

// OpenRoot returns an independent os.Root for folder without reopening it by
// path. The caller owns the returned Root and must close it.
//
// OpenRoot is supported on folders opened with OpenFolder, OpenUnlinkedFolder,
// or FolderOf; other folders fail with ErrNoRoot.
func (folder *Folder) OpenRoot() (*os.Root, error) {
	if folder == nil || folder.root == nil {
		return nil, &fs.PathError{Op: "open", Path: ".", Err: ErrNoRoot}
	}
	return folder.root.OpenRoot(".")
}

// Close closes the folder.
func (folder *Folder) Close() error {
	err := folder.dir.Close()
	if folder.root != nil {
		err = errors.Join(err, folder.root.Close())
	}
	return err
}

// Stat returns the FileInfo of the open folder itself.
func (folder *Folder) Stat() (fs.FileInfo, error) {
	return folder.dir.Stat()
}

// reopen opens an independent handle to folder so directory reads use their own
// cursor.
func (folder *Folder) reopen() (opened *os.File, err error) {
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

// Folder opens the child folder name without following links. A link or
// non-folder fails with ErrNotFolder.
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

// Look inspects name without following links. os.SameFile does not accept the
// returned FileInfo.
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

// Entries returns the folder's entries sorted by name, inspected without
// following links.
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

// MakeFolder creates the folder name for its owner. On Windows it inherits the
// parent folder's access. An existing name fails with fs.ErrExist.
func (folder *Folder) MakeFolder(name string) error {
	return folder.at("make", name, func(handle int) error { return nameTaken(makeFolderAt(handle, name)) })
}

// MakePrivateFolder creates the folder name accessible only to the current
// account, returning the verified open folder. An existing name fails with
// fs.ErrExist.
//
// It fails if the filesystem cannot enforce owner-only access. On macOS it
// fails when the folder has an access control list, such as an inherited one.
// The check cannot detect:
//
//   - a macOS volume mounted with ownership ignored, where the kernel reports
//     every caller as the owner.
//   - a network or FUSE volume whose server enforces access lists not reported
//     by macOS.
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

// settlePrivate clears inherited permission bits on a newly created folder and
// verifies that only the current account can open it.
func (folder *Folder) settlePrivate() error {
	if err := clearInherited(folder.dir); err != nil {
		return err
	}
	return checkPrivateFile(folder.dir)
}

// OpenFile opens the regular file name for reading. Any non-regular entry is
// refused as OpenMember refuses it.
func (folder *Folder) OpenFile(name string) (file *os.File, err error) {
	err = folder.withHandle(name, func(handle int) error {
		file, err = openMemberFileAt(handle, name)
		return err
	})
	return file, folder.absent(name, err)
}

// OpenFileReadWrite opens the existing regular file name for reading and
// writing without following links or blocking on a named pipe. Any non-regular
// entry is refused as OpenMember refuses it.
func (folder *Folder) OpenFileReadWrite(name string) (file *os.File, err error) {
	err = folder.withHandle(name, func(handle int) error {
		file, err = openMemberFileRWAt(handle, name)
		return err
	})
	return file, folder.absent(name, err)
}

// OpenPath opens the regular file at slash-separated path name for reading. A
// link anywhere, or a non-regular entry at the end, fails with
// ErrNotRegularFile. Missing paths, files traversed as directories, or invalid
// system names fail with fs.ErrNotExist.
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
	// Windows reports a junction as an irregular file.
	link := is.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0
	switch {
	case link, !errors.Is(err, ErrNotFolder) && !is.Mode().IsRegular():
		return &fs.PathError{Op: "open", Path: name, Err: ErrNotRegularFile}
	case errors.Is(err, ErrNotFolder):
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return err
}

// CreateFile creates the owner-only file name and opens it for reading and
// writing. An existing name fails with fs.ErrExist.
func (folder *Folder) CreateFile(name string) (file *os.File, err error) {
	err = folder.at("create", name, func(handle int) error {
		file, err = createMemberAt(handle, name)
		return nameTaken(err)
	})
	return file, err
}

// CreatePath creates the file at slash-separated path name, creating missing
// intermediate folders without following links.
func (folder *Folder) CreatePath(name string) (*os.File, error) {
	first, rest, deeper := strings.Cut(name, "/")
	if !deeper {
		return folder.CreateFile(first)
	}
	if err := folder.MakeFolder(first); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	next, err := folder.Folder(first)
	if err != nil {
		return nil, err
	}
	defer next.Close()
	return next.CreatePath(rest)
}

// Rename renames the file name to to in the same folder, replacing an existing
// file at to.
func (folder *Folder) Rename(name, to string) error {
	if err := checkMember(context.Background(), to); err != nil {
		return err
	}
	return folder.at("rename", name, func(handle int) error { return replaceAt(handle, name, to) })
}

// RenameFolder renames the folder name to to in the same folder without
// replacing an existing entry. held must be the folder opened at name; if name
// refers to another entry, RenameFolder fails with ErrNotFolder. An existing to
// fails with fs.ErrExist.
func (folder *Folder) RenameFolder(name string, held *Folder, to string) error {
	if err := folder.checkHeld(name, held); err != nil {
		return err
	}
	if err := checkMember(context.Background(), to); err != nil {
		return err
	}
	return folder.at("rename", name, func(handle int) error { return nameTaken(renameFolderAt(handle, name, to)) })
}

// at calls use with the folder handle and wraps errors in *fs.PathError.
// Windows delete-pending refusals are translated to fs.ErrNotExist.
func (folder *Folder) at(op, name string, use func(handle int) error) error {
	return folder.absent(name, folder.try(op, name, use))
}

// try calls use with the folder handle without translating delete-pending
// refusals, for settled retry loops.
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

// Publish gives the file name the name to in other without replacing an
// existing entry, failing with fs.ErrExist if to exists. On filesystems without
// non-replacing rename, the file keeps its original name as a hard link.
func (folder *Folder) Publish(name string, other *Folder, to string) error {
	return folder.withHandle(name, func(from int) error {
		return other.withHandle(to, func(target int) error { return publishAt(from, name, target, to) })
	})
}

// RemoveFolder removes the empty folder name when it matches held. If name
// refers to a different entry, it fails with ErrNotFolder.
func (folder *Folder) RemoveFolder(name string, held *Folder) error {
	return folder.removeFolder(name, held, time.Sleep)
}

func (folder *Folder) removeFolder(name string, held *Folder, pause func(time.Duration)) error {
	err := folder.settled(func() error {
		if err := folder.checkHeld(name, held); err != nil {
			return err
		}
		return folder.removeEmpty(name)
	}, pause)
	if beingRemoved(err) {
		return fmt.Errorf("%w: %w", ErrNotFolder, err)
	}
	return err
}

// RemoveEmptyFolder removes the empty folder name. Non-empty folders fail, and
// non-folder entries fail with ErrNotFolder.
func (folder *Folder) RemoveEmptyFolder(name string) error {
	return folder.settled(func() error { return folder.removeEmpty(name) }, time.Sleep)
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

// settled retries remove across transient Windows delete-pending refusals up to
// about one second. If the parent folder itself was removed, it returns
// fs.ErrNotExist immediately.
func (folder *Folder) settled(remove func() error, pause func(time.Duration)) error {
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

// absent translates a Windows delete-pending error into fs.ErrNotExist when
// name (or the folder itself for "") is being removed.
func (folder *Folder) absent(name string, err error) error {
	if beingRemoved(err) && folder.leaving(name) {
		return &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return err
}

// leaving reports whether name, or the folder itself for "", is removed or
// pending deletion.
func (folder *Folder) leaving(name string) bool {
	conn, err := folder.dir.SyscallConn()
	if err != nil {
		return beingRemoved(err) || errors.Is(err, fs.ErrNotExist)
	}
	var gone bool
	controlErr := conn.Control(func(handle uintptr) {
		gone = leavingAt(int(handle), name)
	})
	if controlErr != nil {
		return beingRemoved(controlErr) || errors.Is(controlErr, fs.ErrNotExist)
	}
	return gone
}

// Remove removes the file or link name. Removing a folder fails.
func (folder *Folder) Remove(name string) error {
	return folder.remove(name, time.Sleep)
}

func (folder *Folder) remove(name string, pause func(time.Duration)) error {
	return folder.settled(func() error { return folder.removeFile(name) }, pause)
}

func (folder *Folder) removeFile(name string) error {
	return folder.try("remove", name, func(handle int) error { return removeFileAt(handle, name) })
}

// RemoveAll removes name and, if it is a folder, all of its contents without
// following links. A missing name returns nil.
//
// It holds one descriptor per directory depth while descending. Trees deeper
// than the process descriptor limit fail and leave deeper entries intact.
func (folder *Folder) RemoveAll(name string) error {
	return folder.removeAllSettled(name, time.Sleep)
}

func (folder *Folder) removeAllSettled(name string, pause func(time.Duration)) error {
	err := folder.settled(func() error { return folder.removeAll(name) }, pause)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (folder *Folder) removeAll(name string) error {
	err := folder.removeFile(name)
	if err == nil || errors.Is(err, fs.ErrNotExist) || beingRemoved(err) {
		return err
	}
	held, openErr := folder.Folder(name)
	if errors.Is(openErr, ErrNotFolder) {
		return err // It is a file that could not be removed.
	}
	// An empty folder can still be removed even if it cannot be read.
	err = openErr
	if openErr == nil {
		err = errors.Join(held.empty(), held.Close())
	}
	if removeErr := folder.removeEmpty(name); err == nil || removeErr == nil || errors.Is(removeErr, fs.ErrNotExist) {
		return removeErr
	}
	return err
}

// removeBatch is the number of names RemoveAll reads per batch.
const removeBatch = 128

// empty removes all entries in folder. Because directory iteration may skip
// entries while siblings are unlinked, it repeats until a full pass removes
// nothing.
func (folder *Folder) empty() error {
	for {
		removed, err := folder.emptyOnce()
		if !removed {
			return err
		}
	}
}

// emptyOnce scans folder once through its held descriptor and removes each
// entry, reporting whether any entry was removed.
func (folder *Folder) emptyOnce() (removed bool, err error) {
	if _, err := folder.dir.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	for {
		names, readErr := folder.dir.Readdirnames(removeBatch)
		for _, name := range names {
			removeErr := folder.removeAll(name)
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

// Sync flushes the folder's directory entries to disk. Power-loss durability
// depends on the operating system and storage device. On Windows it is a no-op.
func (folder *Folder) Sync() error {
	return folder.withHandle("", syncFolderAt)
}

// withHandle runs use with the folder's raw descriptor after validating name as
// a single path component (empty name skips validation).
func (folder *Folder) withHandle(name string, use func(handle int) error) error {
	if name != "" {
		if err := checkMember(context.Background(), name); err != nil {
			return err
		}
	}
	conn, err := folder.dir.SyscallConn()
	if err != nil {
		return folder.absent("", err)
	}
	var useErr error
	controlErr := conn.Control(func(handle uintptr) {
		useErr = use(int(handle))
	})
	if controlErr != nil {
		return folder.absent("", controlErr)
	}
	return useErr
}
