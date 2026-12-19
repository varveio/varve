// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/mounts"
)

// MountLocator returns where an absolute directory with no symlink in it is
// on this machine: the mount the process reaches for it and its path within
// that mount. It returns mounts.ErrNoLookup on a platform without a lookup;
// any other error is a failed lookup.
type MountLocator func(ctx context.Context, directory string) (mounts.Location, error)

// locate looks up the mount of the directory locator names.
func (s *Service) locate(ctx context.Context, locator string) (mounts.Location, error) {
	if s.locateMount == nil {
		return mounts.Location{}, mounts.ErrNoLookup
	}
	directory, err := locatorDirectory(locator)
	if err != nil {
		return mounts.Location{}, err
	}

	return s.locateMount(ctx, directory)
}

// errMountsChanged refuses an add whose mount changed between its lookup and
// a write.
func errMountsChanged() error {
	return apierr.New(apierr.CodeUnavailable, "the mounts changed while the Filesystem was added; try again", nil)
}

// filesystemPlaces reads the Filesystems of the record's own machine by
// place: every locator recorded, and the Filesystem at one, reporting false
// when none is there.
type filesystemPlaces struct {
	locators func() ([]string, error)
	at       func(locator string) (FilesystemRecord, bool, error)
}

// repositoryPlaces reads places from the repository, each read on its own.
// A check inside a write transaction reads them through its RecordLookup
// instead.
func (s *Service) repositoryPlaces(ctx context.Context) filesystemPlaces {
	return filesystemPlaces{
		locators: func() ([]string, error) {
			return s.repository.ListFilesystemLocators(ctx)
		},
		at: func(locator string) (FilesystemRecord, bool, error) {
			record, err := s.repository.GetFilesystemByLocator(ctx, locator)
			return record, err == nil, err
		},
	}
}

// sameDirectoryFilesystem returns the Filesystem of this machine at the
// inspected directory, and whether there is one: the one whose locator is
// exactly the directory's, and otherwise one at another spelling of the
// same directory.
func (s *Service) sameDirectoryFilesystem(registration FilesystemRegistration, places filesystemPlaces) (FilesystemRecord, bool, error) {
	locators, err := places.locators()
	if err != nil {
		return FilesystemRecord{}, false, err
	}
	found := ""
	if slices.Contains(locators, registration.CurrentLocator) {
		found = registration.CurrentLocator
	} else {
		for _, locator := range locators {
			same, err := s.files.SameDirectory(registration, locator)
			if err != nil {
				return FilesystemRecord{}, false, err
			}
			if same {
				found = locator
				break
			}
		}
	}
	if found == "" {
		return FilesystemRecord{}, false, nil
	}

	return places.at(found)
}

// mountUnchanged looks the mount of locator up again and refuses when the
// answer differs from first: the record cannot hold mounts still, so a
// change between the check and the insert aborts the insert.
func (s *Service) mountUnchanged(locator string, first mounts.Location) func(context.Context) error {
	return func(ctx context.Context) error {
		again, err := s.locate(ctx, locator)
		if err != nil {
			return errMountsUnreadable(err)
		}
		if again != first {
			return errMountsChanged()
		}
		return nil
	}
}

// errMountsUnreadable reports a mount lookup that failed on a platform that
// has one.
func errMountsUnreadable(cause error) error {
	return apierr.Wrap(apierr.CodeUnavailable, "the mount of the folder could not be found", nil, cause)
}

// locatorDirectory is the absolute path of a file: locator.
func locatorDirectory(locator string) (string, error) {
	parsed, err := url.Parse(locator)
	if err != nil || parsed.Scheme != "file" || parsed.Path == "" {
		return "", apierr.New(apierr.CodeInvalidRequest, "filesystem locator must be an absolute file: locator", nil)
	}

	path, ok := fileuri.LocatorPath(parsed)
	if !ok {
		return "", apierr.New(apierr.CodeInvalidRequest, "filesystem locator must be an absolute file: locator", nil)
	}
	return path, nil
}

// fileLocator is the file: locator of an absolute path.
func fileLocator(directory string) string {
	if fileuri.IsWindowsDrivePath(strings.ReplaceAll(directory, `\`, "/")) {
		directory = "/" + strings.ToUpper(directory[:1]) + strings.ReplaceAll(directory[1:], `\`, "/")
	} else if filepath.IsAbs(directory) {
		return fileuri.FromPath(directory)
	}
	return (&url.URL{Scheme: "file", Path: directory}).String()
}

// FormatFilesystemLocator encodes an absolute directory as a file URI.
func FormatFilesystemLocator(directory string) string {
	return fileLocator(directory)
}

func filesystemStorageID(value extid.Payload) extid.StorageID {
	return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: value}}
}
