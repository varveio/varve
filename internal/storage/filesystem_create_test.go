// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/testtemp"
)

// mountTable answers a mount lookup from a fixed set of mount points: a
// directory is on the deepest one that contains it.
type mountTable []string

func (table mountTable) locate(_ context.Context, directory string) (mounts.Location, error) {
	best := ""
	for _, point := range table {
		if (directory == point || len(directory) > len(point) && directory[:len(point)+1] == point+"/") && len(point) > len(best) {
			best = point
		}
	}
	if best == "" {
		return mounts.Location{}, errors.New("no mount")
	}
	relative, _ := filepath.Rel(best, directory)
	if relative == "." {
		relative = ""
	}
	return mounts.Location{Point: best, Path: relative}, nil
}

// realDirectory makes a temporary directory with its symlinks resolved, as
// a Filesystem's locator is.
func realDirectory(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func mkdir(t *testing.T, directory string) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	return directory
}

// assertNothingCreated checks that the record has no Filesystem and no
// machine of its own.
func assertNothingCreated(t *testing.T, service *storage.Service) {
	t.Helper()
	ctx := context.Background()
	page, err := storeOf(t, service).ListFilesystems(ctx)
	if err != nil || int64(len(page)) != 0 {
		t.Fatalf("Filesystems = (%+v, %v), want none", page, err)
	}
	machines, err := storeOf(t, service).ListMachines(ctx)
	if err != nil || len(machines) != 0 {
		t.Fatalf("record's machines = (%+v, %v), want none", machines, err)
	}
}

func notAMountDetails(t *testing.T, err error) map[string]any {
	t.Helper()
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeNotAMount {
		t.Fatalf("error = %v, want NOT_A_MOUNT", err)
	}
	return portable.Details()
}

// TestCreationRequiresTheTopOfAMount adds a Filesystem at a mount's top,
// refuses one at a folder inside a mount with the mount and the path in
// details, and accepts a mount of the same disk inside another Filesystem.
func TestCreationRequiresTheTopOfAMount(t *testing.T) {
	ctx := context.Background()
	mount := realDirectory(t)
	folder := mkdir(t, filepath.Join(mount, "projects", "a"))
	inner := mkdir(t, filepath.Join(mount, "volumes", "cache"))

	refusing := testServiceWith(t, mountedMachine(fixtureNativeMounts(mount)), storage.Readers{})
	_, err := refusing.AddFilesystem(ctx, storage.NewFilesystem{Folder: folder, MountOnly: true})
	details := notAMountDetails(t, err)
	if details["path"] != folder || details["mount_path"] != mount || details["path_in_mount"] != "projects/a" {
		t.Fatalf("NOT_A_MOUNT details = %v", details)
	}
	assertNothingCreated(t, refusing)

	service := testServiceWith(t, mountedMachine(fixtureNativeMounts(mount, inner)), storage.Readers{})
	created, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: mount, MountOnly: true})
	if err != nil || !created.Created {
		t.Fatalf("creation at a mount's top = (%+v, %v)", created, err)
	}
	nested, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: inner, MountOnly: true})
	if err != nil || !nested.Created || nested.Resource.ID() == created.Resource.ID() {
		t.Fatalf("creation at a same-disk mount inside a Filesystem = (%+v, %v), want its own", nested, err)
	}
}

// TestCreationRefusesASymlinkOrAFile refuses a final symlink, with or
// without a trailing slash, and a file, as a file bind mount would be.
func TestCreationRefusesASymlinkOrAFile(t *testing.T) {
	ctx := context.Background()
	root := realDirectory(t)
	link := filepath.Join(realDirectory(t), "bound")
	testtemp.DirectoryLink(t, root, link)
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	service := testServiceWith(t, mountedMachine(mountTable{root, link, file}.locate), storage.Readers{})

	for _, spelling := range []string{link, link + "/", file} {
		if _, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: spelling, MountOnly: true}); err == nil {
			t.Fatalf("creation at %q succeeded", spelling)
		}
	}
}

// TestCreationOnAServiceThatInspectsNoDisk refuses a Filesystem as not
// implemented where the service has no inspector, as where it has no
// mount lookup, rather than failing.
func TestCreationOnAServiceThatInspectsNoDisk(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(ctx, t, filepath.Join(t.TempDir(), "varve.db"))
	service := teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)

	_, err := service.AddFilesystem(ctx, storage.NewFilesystem{Folder: realDirectory(t)})
	assertCode(t, err, apierr.CodeNotImplemented)
}

// TestCreationWhenTheMountCannotBeKnown creates unchecked, and says so,
// where there is no lookup; refuses where the lookup fails or the mount
// changes before the insert; and refuses add_mount without a lookup.
func TestCreationWhenTheMountCannotBeKnown(t *testing.T) {
	ctx := context.Background()
	directory := realDirectory(t)

	unsupported := testServiceWith(t, mountedMachine(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{}, mounts.ErrNoLookup
	}), storage.Readers{})
	_, err := unsupported.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory})
	assertCode(t, err, apierr.CodeNotImplemented)
	_, err = unsupported.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	assertCode(t, err, apierr.CodeNotImplemented)
	assertNothingCreated(t, unsupported)

	failing := testServiceWith(t, mountedMachine(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{}, mounts.ErrUnverified
	}), storage.Readers{})
	_, err = failing.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	assertCode(t, err, apierr.CodeUnavailable)
	_, err = failing.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory})
	assertCode(t, err, apierr.CodeUnavailable)
	assertNothingCreated(t, failing)

	calls := 0
	changing := testServiceWith(t, mountedMachine(func(context.Context, string) (mounts.Location, error) {
		calls++
		if calls == 1 {
			return mounts.Location{Point: directory}, nil
		}
		return mounts.Location{Point: filepath.Dir(directory), Path: filepath.Base(directory)}, nil
	}), storage.Readers{})
	_, err = changing.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	assertCode(t, err, apierr.CodeUnavailable)
	if calls != 2 {
		t.Fatalf("lookups = %d, want one to validate and one before the insert", calls)
	}
	assertNothingCreated(t, changing)

	// A system call that reports itself unsupported on a platform with a
	// lookup is a failed lookup, never a platform without one.
	unimplemented := testServiceWith(t, mountedMachine(func(context.Context, string) (mounts.Location, error) {
		return mounts.Location{}, fmt.Errorf("inspect folder: %w", syscall.ENOSYS)
	}), storage.Readers{})
	_, err = unimplemented.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	assertCode(t, err, apierr.CodeUnavailable)
	assertNothingCreated(t, unimplemented)

	// Another mount at the same point, with the same path, is a change.
	lookups := 0
	replaced := testServiceWith(t, mountedMachine(func(context.Context, string) (mounts.Location, error) {
		lookups++
		return mounts.Location{Point: directory, Mount: fmt.Sprint(lookups)}, nil
	}), storage.Readers{})
	_, err = replaced.AddFilesystem(ctx, storage.NewFilesystem{Folder: directory, MountOnly: true})
	assertCode(t, err, apierr.CodeUnavailable)
	assertNothingCreated(t, replaced)
}
