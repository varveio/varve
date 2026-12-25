// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
)

// MarkerName is the Filesystem identity file at the top of a mount. It is
// never storage authority; the record's fs_… ID stays the sole identity
// authority.
const MarkerName = storage.MarkerFileName

// markerReadLimit bounds one marker read. A marker holds one short qualified
// ID, so a larger file is malformed rather than truncated.
const markerReadLimit = 4096

// markerPermissions are the ordinary readable-file permissions of a written
// marker before umask.
const markerPermissions = 0o644

// OpenedLocator finds the mount an opened directory is on, checking the
// answer on that opened directory.
type OpenedLocator func(ctx context.Context, opened *os.File, directory string) (mounts.Location, error)

// MarkerDisk reads and writes markers at the tops of mounts, each on one
// directory opened one component at a time without following a symlink.
type MarkerDisk struct {
	Locate OpenedLocator
}

// ReadTop opens directory, finds its mount, and reads its marker when it is
// the top of that mount.
func (disk MarkerDisk) ReadTop(ctx context.Context, directory string) (storage.TopMarker, error) {
	opened, top, err := disk.open(ctx, directory)
	if err != nil {
		return top, err
	}
	defer opened.Close()

	return readTop(ctx, opened, top)
}

// OpenReadTop inspects the mount and marker on a readable directory handle.
// Cancellation stops the wait for the root to open. If it returns a handle,
// the caller must close it even on inspection error.
func (disk MarkerDisk) OpenReadTop(ctx context.Context, directory string) (*os.File, storage.TopMarker, error) {
	opened, top, err := disk.openReadableTop(ctx, directory)
	if err != nil {
		return nil, top, err
	}

	top, err = disk.locateTop(ctx, opened, top)
	if err != nil {
		return opened, top, err
	}
	top, err = readTop(ctx, opened, top)
	return opened, top, err
}

// openReadableTop closes the root if a blocked open finishes after the
// caller has stopped waiting.
func (disk MarkerDisk) openReadableTop(ctx context.Context, directory string) (*os.File, storage.TopMarker, error) {
	type openedRoot struct {
		root *os.File
		top  storage.TopMarker
		err  error
	}
	done := make(chan openedRoot)
	go func() {
		root, top, err := disk.openUnlocated(ctx, directory, OpenDirectory)
		select {
		case done <- openedRoot{root: root, top: top, err: err}:
		case <-ctx.Done():
			if root != nil {
				root.Close()
			}
		}
	}()

	select {
	case result := <-done:
		return result.root, result.top, result.err
	case <-ctx.Done():
		return nil, storage.TopMarker{}, ctx.Err()
	}
}

func readTop(ctx context.Context, opened *os.File, top storage.TopMarker) (storage.TopMarker, error) {
	if !top.Top() {
		return top, nil
	}
	top = readMarkerAt(opened, top)
	var probe swathlocal.VolumeProbe
	volume, err := probe.ReadVolumeID(ctx, opened)
	top.VolumeID = volume
	return top, err
}

// CreateMarker opens directory, requires it to be the top of its mount,
// and of the mount identified by mount unless mount is "", and creates its
// marker relative to the opened directory and without following a
// symbolic link, so the file is on that mount. The marker is written and
// synced in a staging location in the top, then published under its own
// name without replacing any entry already there. The name only shows the
// complete marker this call wrote. Syncing the publication makes the name
// durable. A crash before publication can leave staging data behind,
// which nothing reads. A failed publication sync leaves the named marker,
// which a later call syncs before it takes it for the Filesystem's own.
func (disk MarkerDisk) CreateMarker(ctx context.Context, directory, mount, id string) (storage.TopMarker, error) {
	return disk.createMarker(ctx, directory, mount, id, markerOps{})
}

func (disk MarkerDisk) createMarker(ctx context.Context, directory, mount, id string, ops markerOps) (storage.TopMarker, error) {
	opened, top, err := disk.open(ctx, directory)
	if err != nil {
		return top, err
	}
	defer opened.Close()

	if !top.Top() || mount != "" && top.Location.Mount != mount {
		return top, storage.ErrNotMountTop
	}
	content, err := markerContent(id)
	if err != nil {
		return top, err
	}

	parent := int(opened.Fd())
	staged, err := stageMarker(parent, content, ops)
	if err != nil {
		return top, fmt.Errorf("write a temporary marker in %s: %w", top.Directory, err)
	}
	defer staged.remove()
	if ops.beforePublish != nil {
		ops.beforePublish(staged.path())
	}
	err = staged.publish(MarkerName)
	if errors.Is(err, fs.ErrExist) {
		return readMarkerAt(opened, top), storage.ErrMarkerExists
	}
	if err != nil {
		return top, fmt.Errorf("create %s: %w", top.Marker, err)
	}
	if err := ops.flushPublished(staged.file, parent); err != nil {
		return top, fmt.Errorf("sync %s: %w", top.Directory, err)
	}

	top.State = storage.MarkerNamed
	top.ID = strings.TrimSpace(content)
	return top, nil
}

// markerOps holds optional durability and publish-ordering seams for marker
// creation and syncing. The zero value uses the platform's own file and
// directory sync steps.
type markerOps struct {
	beforePublish func(staged string)
	syncFile      func(*os.File) error
	syncDirectory func(int) error
	syncPublished func(*os.File, int) error
}

func (ops markerOps) flushFile(file *os.File) error {
	if ops.syncFile != nil {
		return ops.syncFile(file)
	}
	return flushMarkerFile(file)
}

func (ops markerOps) flushDirectory(parent int) error {
	if ops.syncDirectory != nil {
		return ops.syncDirectory(parent)
	}
	return syncDirectoryAt(parent)
}

func (ops markerOps) flushPublished(file *os.File, parent int) error {
	if ops.syncPublished != nil {
		return ops.syncPublished(file, parent)
	}
	return flushPublishedMarker(file, parent, ops)
}

// SyncMarker opens directory, requires its marker to name id, and syncs
// its contents and publication, so that a marker another call
// published and did not sync lasts before the record requires it. A marker
// that names another ID, or is not one, is storage.ErrMarkerChanged. Every
// failed sync, EROFS included, is returned, so a marker whose name may not
// last is not adopted.
func (disk MarkerDisk) SyncMarker(ctx context.Context, directory, id string) error {
	return disk.syncMarker(ctx, directory, id, markerOps{})
}

func (disk MarkerDisk) syncMarker(ctx context.Context, directory, id string, ops markerOps) error {
	opened, _, err := disk.openUnlocated(ctx, directory, OpenSearchDirectory)
	if err != nil {
		return err
	}
	defer opened.Close()

	file, err := openMarkerForSync(int(opened.Fd()))
	if err != nil {
		return err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, markerReadLimit+1))
	if err != nil {
		return err
	}
	if named, ok := parseMarkerContent(content); !ok || named != id {
		return storage.ErrMarkerChanged
	}

	return syncExistingMarker(file, int(opened.Fd()), ops)
}

// OpenTop opens directory, finds its mount and reads its marker when it is
// the top of that mount, and keeps the inspected directory open.
func (disk MarkerDisk) OpenTop(ctx context.Context, directory string) (storage.OpenedTop, error) {
	opened, top, err := disk.open(ctx, directory)
	if err != nil {
		return nil, err
	}
	if top.Top() {
		top = readMarkerAt(opened, top)
	}

	return &openedTop{file: opened, top: top}, nil
}

// openedTop is a directory held open since its marker was inspected.
type openedTop struct {
	file *os.File
	top  storage.TopMarker
}

// Marker is what the inspection found.
func (opened *openedTop) Marker() storage.TopMarker {
	return opened.top
}

// Close closes the directory.
func (opened *openedTop) Close() error {
	return opened.file.Close()
}

// openUnlocated opens directory and identifies what it
// reached, without finding its mount. A directory that does not exist, or a
// path through something that is not a directory, is
// storage.ErrDirectoryUnreachable; any other failure is
// storage.ErrDirectoryNotInspected.
func (disk MarkerDisk) openUnlocated(ctx context.Context, directory string, open func(context.Context, string) (*os.File, error)) (*os.File, storage.TopMarker, error) {
	directory = filepath.Clean(directory)
	top := storage.TopMarker{Directory: directory, Marker: filepath.Join(directory, MarkerName)}
	opened, err := open(ctx, directory)
	if err != nil {
		if ctx.Err() != nil {
			return nil, top, ctx.Err()
		}
		if isGone(err) {
			return nil, top, fmt.Errorf("%w: %s: %v", storage.ErrDirectoryUnreachable, directory, err)
		}
		return nil, top, fmt.Errorf("%w: %s: %v", storage.ErrDirectoryNotInspected, directory, err)
	}
	info, err := statFile(int(opened.Fd()))
	if err != nil {
		opened.Close()
		return nil, top, fmt.Errorf("%w: %s: %v", storage.ErrDirectoryNotInspected, directory, err)
	}
	top.Device = info.Device
	top.Inode = info.Inode

	return opened, top, nil
}

// open opens directory for search only and finds the mount it is on, on
// what the open reached. A directory that does not exist, or a path through
// something that is not a directory, is storage.ErrDirectoryUnreachable;
// any other failure to open it is storage.ErrDirectoryNotInspected.
func (disk MarkerDisk) open(ctx context.Context, directory string) (*os.File, storage.TopMarker, error) {
	if disk.Locate == nil {
		return nil, storage.TopMarker{Directory: filepath.Clean(directory), Marker: filepath.Join(filepath.Clean(directory), MarkerName)}, mounts.ErrNoLookup
	}
	opened, top, err := disk.openUnlocated(ctx, directory, OpenSearchDirectory)
	if err != nil {
		return nil, top, err
	}
	top, err = disk.locateTop(ctx, opened, top)
	if err != nil {
		opened.Close()
		return nil, top, err
	}

	return opened, top, nil
}

func (disk MarkerDisk) locateTop(ctx context.Context, opened *os.File, top storage.TopMarker) (storage.TopMarker, error) {
	if disk.Locate == nil {
		return top, mounts.ErrNoLookup
	}
	location, err := disk.Locate(ctx, opened, top.Directory)
	if err != nil {
		return top, err
	}
	top.Location = location
	return top, nil
}

func readMarkerAt(opened *os.File, top storage.TopMarker) storage.TopMarker {
	info, err := statFileAt(int(opened.Fd()), MarkerName)
	if errors.Is(err, fs.ErrNotExist) {
		top.State = storage.MarkerAbsent
		return top
	}
	if err != nil {
		return notInspected(top, err)
	}
	if info.Mode == modeSymlink {
		return unreadable(top, "filesystem marker is a symlink")
	}
	if info.Mode != modeRegular {
		return unreadable(top, "filesystem marker is not a regular file")
	}

	file, err := openFileAt(int(opened.Fd()), MarkerName)
	if errors.Is(err, ErrNotRegularFile) {
		return unreadable(top, "filesystem marker is not a regular file")
	}
	if err != nil {
		return notInspected(top, err)
	}
	defer file.Close()

	content, err := io.ReadAll(io.LimitReader(file, markerReadLimit+1))
	if err != nil {
		return notInspected(top, err)
	}
	id, ok := parseMarkerContent(content)
	if !ok {
		return unreadable(top, "filesystem marker must contain one qualified Filesystem ID")
	}

	top.State = storage.MarkerNamed
	top.ID = id
	return top
}

func unreadable(top storage.TopMarker, message string) storage.TopMarker {
	top.State = storage.MarkerUnreadable
	top.Problem = apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"marker": top.Marker})
	return top
}

func notInspected(top storage.TopMarker, cause error) storage.TopMarker {
	top.State = storage.MarkerNotInspected
	top.Problem = apierr.Wrap(apierr.CodeInvalidRequest, "filesystem marker could not be inspected", map[string]any{"marker": top.Marker}, cause)
	return top
}

// markerContent is the one line a marker naming id holds.
func markerContent(id string) (string, error) {
	typed, err := extid.ParseAs(id, extid.Filesystem)
	if err != nil {
		return "", apierr.Wrap(apierr.CodeInvalidID, "invalid Filesystem ID", nil, err)
	}

	return typed.String() + "\n", nil
}

// temporaryMarkerName returns an unpredictable sibling name so a concurrent
// writer or an attacker cannot pre-create the file this write claims.
func temporaryMarkerName() (string, error) {
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}

	return MarkerName + "." + hex.EncodeToString(suffix) + ".tmp", nil
}

// parseMarkerContent requires the first non-empty line to be exactly one
// qualified fs_… ID. Trailing whitespace is tolerated; leading content, a
// second non-empty line, or a malformed ID does not parse.
func parseMarkerContent(content []byte) (string, bool) {
	if len(content) > markerReadLimit {
		return "", false
	}

	identity := ""
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			continue
		}
		if identity != "" {
			return "", false
		}
		identity = line
	}
	if identity == "" {
		return "", false
	}

	typed, err := extid.ParseAs(identity, extid.Filesystem)
	if err != nil {
		return "", false
	}

	return typed.String(), true
}
