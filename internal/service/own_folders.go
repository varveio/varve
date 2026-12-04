// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

// catchUpDeadline bounds the writes of every resource's rows a server
// start makes in the background.
const catchUpDeadline = 30 * time.Second

// beforeOwnFolderWrite, when set by a test, runs before each write of
// Varve's own rows, where another writer may commit first.
var beforeOwnFolderWrite func()

// ownHome is home as Varve's own rows are written from it, or false when
// home's path has a symlink component: its real directory could then
// change while the process runs, so that process writes no own rows. The
// home is opened as realFolder opens it, not compared with its resolved
// spelling, since Windows also gives one folder a short name and a long
// one.
func ownHome(ctx context.Context, home Home) (storage.OwnHome, bool) {
	directory := filepath.Clean(string(home))
	if !realFolder(ctx, directory, "") {
		return storage.OwnHome{}, false
	}
	folder := func(ctx context.Context, relative string) bool {
		return realFolder(ctx, directory, relative)
	}
	return storage.OwnHome{Directory: directory, Folder: folder}, true
}

// realFolder reports whether the folder at relative below directory, ""
// for directory itself, opens as a directory one component at a time from
// the filesystem root, through descriptors, for search only and following
// no symlink: search permission is enough.
func realFolder(ctx context.Context, directory, relative string) bool {
	target := directory
	if relative != "" {
		target = filepath.Join(directory, filepath.FromSlash(relative))
	}
	opened, err := localfs.OpenSearchDirectory(ctx, target)
	if err != nil {
		return false
	}
	_ = opened.Close()
	return true
}

// ownFolders writes the rows of Varve's own folders in the Filesystem of
// this machine that holds the home (updateStorage, Varve's folders for
// inventories) at a server start and when that Filesystem is added; the
// lister writes them after an inventory event. Each write is one
// transaction that finds the place and reads what decides the rows. It
// never adds a Filesystem and never refreshes, and it never fails the
// operation it follows: what it cannot do is logged, without locators, and
// left until the next event or server start.
type ownFolders struct {
	// home is nil when the home's path has a symlink in it: nothing is
	// then written.
	home   *storage.OwnHome
	paths  *storage.Service
	logger *slog.Logger
}

func newOwnFolders(home Home, paths *storage.Service, logger *slog.Logger) ownFolders {
	folders := ownFolders{paths: paths, logger: logger}
	own, ok := ownHome(context.Background(), home)
	if !ok {
		folders.warn(context.Background(), "varve's own folders will not be registered: the home's path has a symlink in it")
		return folders
	}
	folders.home = &own
	return folders
}

// FilesystemAdded writes the fixed rows, every resource's rows, and the
// rows due when added (storage.OwnFolderRows) when the Filesystem just
// added, or moved here, holds the home.
func (folders ownFolders) FilesystemAdded(ctx context.Context, added extid.StorageID) {
	place, ok := folders.write(ctx, nil)
	if !ok || place.Filesystem != added {
		return
	}
	folders.writeEach(ctx)
	if _, err := folders.paths.WriteOwnFolders(ctx, *folders.home, added); err != nil {
		folders.warn(ctx, "registering varve's own folders failed", slog.String("storage_id", added.String()))
	}
}

// RegisterAll writes the fixed rows and every resource's rows, within
// catchUpDeadline; a server runs it in the background when it starts.
func (folders ownFolders) RegisterAll(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, catchUpDeadline)
	defer cancel()

	if _, ok := folders.write(ctx, nil); ok {
		folders.writeEach(ctx)
	}
}

// writeEach writes each resource's rows, one transaction each.
func (folders ownFolders) writeEach(ctx context.Context) {
	resources, err := folders.paths.StorageIDs(ctx)
	if err != nil {
		folders.warn(ctx, "listing the resources of varve's own folders failed")
		return
	}
	for _, id := range resources {
		if ctx.Err() != nil {
			return
		}
		folders.write(ctx, &id)
	}
}

// write writes the fixed rows and, for resource, its rows, and reports
// where, and whether a Filesystem holds the home.
func (folders ownFolders) write(ctx context.Context, resource *extid.StorageID) (storage.OwnFolderPlace, bool) {
	if folders.home == nil {
		return storage.OwnFolderPlace{}, false
	}
	if beforeOwnFolderWrite != nil {
		beforeOwnFolderWrite()
	}

	place, ok, err := folders.paths.WriteResourceOwnFolders(ctx, *folders.home, resource)
	if err != nil {
		var arguments []any
		if resource != nil {
			arguments = append(arguments, slog.String("storage_id", resource.String()))
		}
		folders.warn(ctx, "registering varve's own folders failed", arguments...)
		return storage.OwnFolderPlace{}, false
	}
	return place, ok
}

func (folders ownFolders) warn(ctx context.Context, message string, arguments ...any) {
	if folders.logger != nil {
		folders.logger.WarnContext(ctx, message, arguments...)
	}
}
