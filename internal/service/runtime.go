// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/storage"
)

// machineWith is this machine as every record opened by this package reads
// it: its Filesystems through the local inspector, its mount lookup,
// marker disk and mount table, which check a Filesystem's marker before
// its disk is read, and its boot disk, which records a Mac's boot volume
// group. When locate is nil, mount lookups inspect the local OS mounts.
func machineWith(locate storage.MountLocator) storage.Machine {
	mountLocate := locate
	if mountLocate == nil {
		mountLocate = localfs.LocateMount
	}
	return storage.Machine{
		Files:     localfs.Inspector{},
		Locate:    mountLocate,
		Markers:   localfs.MarkerDisk{Locate: localfs.PathMountLocator(locate)},
		MountTops: mounts.VisibleTops,
		BootDisk:  mounts.ThisBootDisk{},
		Hostname:  os.Hostname,
	}
}

// homeDirectoryName is the per-user folder, under the user's home directory,
// that is the default varve home. It is named for the varve.io domain because
// another command-line tool named varve already keeps ~/.varve.
const homeDirectoryName = ".varveio"

// The layout of a varve home: the record database, with everything SQLite
// and varve keep beside it, in db/, and varve's inventories in inventories/.
// The files clients put for it to record are in drop-offs/
// (dropoff.FolderName).
const (
	databaseDirectoryName    = "db"
	databaseFileName         = "varve.db"
	inventoriesDirectoryName = "inventories"
)

// Home is a varve home: the one folder, varve's alone, that holds everything
// varve keeps for one user. Its value is an absolute directory.
type Home string

// DatabasePath is the record database, db/varve.db in the home.
func (home Home) DatabasePath() string {
	return filepath.Join(string(home), databaseDirectoryName, databaseFileName)
}

// InventoriesDirectory is the folder of varve's inventories, inventories/
// in the home.
func (home Home) InventoriesDirectory() string {
	return filepath.Join(string(home), inventoriesDirectoryName)
}

// homeDirectory returns the default varve home, ~/.varveio, as an absolute
// path. A user home given as a relative path is replaced by the directory
// it names, so the home selected is the one the relative path reaches.
func homeDirectory() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", apierr.Wrap(apierr.CodeUnavailable, err.Error()+"; set VARVE_HOME to the folder for your record", nil, err)
	}
	if !filepath.IsAbs(home) {
		home, err = namedDirectory(home)
		if err != nil {
			return "", fmt.Errorf("resolve user home: %w", err)
		}
	}

	return filepath.Join(home, homeDirectoryName), nil
}

// ResolveHome returns the home VARVE_HOME names, made absolute, or the
// default home. It refuses a db entry that is not a directory of the home's
// own, and a database directly in the selected home when db/varve.db is
// absent.
func ResolveHome() (Home, error) {
	if directory := os.Getenv("VARVE_HOME"); directory != "" {
		absolute, err := absoluteHomePath(directory)
		if err != nil {
			return "", fmt.Errorf("resolve VARVE_HOME: %w", err)
		}

		return checkHome(Home(absolute))
	}

	directory, err := homeDirectory()
	if err != nil {
		return "", err
	}

	return checkHome(Home(directory))
}

// checkHome validates the database layout within the selected home.
func checkHome(home Home) (Home, error) {
	databaseDirectory := filepath.Dir(home.DatabasePath())
	if err := anchorDatabaseDirectory(databaseDirectory); err != nil {
		return "", err
	}

	exists, err := fileExists(home.DatabasePath())
	if err != nil {
		return "", err
	}
	if exists {
		return home, nil
	}

	if err := refuseForeignDatabaseDirectory(databaseDirectory); err != nil {
		return "", err
	}

	flat := filepath.Join(string(home), databaseFileName)
	flatExists, err := flatDatabaseExists(flat)
	if err != nil {
		return "", err
	}
	if flatExists {
		message := fmt.Sprintf("varve database found at %s, but the varve database is %s: stop varve and move varve.db and the files beside it from %s into %s", flat, home.DatabasePath(), home, databaseDirectory)
		return "", apierr.New(apierr.CodeUnavailable, message, nil)
	}

	return home, nil
}

// anchorDatabaseDirectory fails when the home's db entry exists and is not
// a directory: a symbolic link, whatever it leads to, is refused without
// being followed. So the record, its lock and SQLite's files beside it are
// opened and their permissions set only beneath the home, never in a
// folder a link leads to. It runs before the record is opened, and changes
// nothing.
func anchorDatabaseDirectory(directory string) error {
	info, err := os.Lstat(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect %s: %w", directory, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link, not a directory of the home: VARVE_HOME must name a folder that is varve's alone", directory)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory and holds no varve database: VARVE_HOME must name a folder that is varve's alone", directory)
	}

	return nil
}

// refuseForeignDatabaseDirectory fails when the home's db directory holds
// no database and is not empty: the home is then a folder that is not
// varve's, whose own db folder varve must not take. An empty or absent db
// folder is varve's to use.
func refuseForeignDatabaseDirectory(directory string) error {
	entries, err := os.ReadDir(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect %s: %w", directory, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("%s holds files but no varve database: VARVE_HOME must name a folder that is varve's alone", directory)
	}

	return nil
}

// fileExists reports whether an entry is at path, not following a symbolic
// link there. Any inspection failure other than absence is returned, so an
// unreadable location is never taken for an empty one.
func fileExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}

	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, fmt.Errorf("inspect %s: %w", path, err)
}

// flatDatabaseExists reports whether a database is at the home's former
// flat path, following a symbolic link there: a link that leads nowhere is
// no database to move. Varve never opens this path, only names it.
func flatDatabaseExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}

	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	return false, fmt.Errorf("inspect %s: %w", path, err)
}

// NewAPIHandler returns the handler for the local v1 API that a command
// serves to itself in process. It logs nothing: the command reports the
// error it is answered, and its stderr carries only that.
func NewAPIHandler(backend server.Backend) http.Handler {
	return server.NewLoggedHandler(backend, slog.New(slog.DiscardHandler))
}

// newServerHandler returns the handler for the local v1 API that a
// long-running server serves, logging to logger what a request meets that
// its answer does not carry (server.NewLoggedHandler).
func newServerHandler(backend server.Backend, logger *slog.Logger) http.Handler {
	return server.NewLoggedHandler(backend, logger)
}

func newServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      server.WriteTimeout(handler),
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}
