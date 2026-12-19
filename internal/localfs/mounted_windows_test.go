// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/varveio/swath/reader/listing"
	"golang.org/x/sys/windows"

	"github.com/varveio/varve/internal/mounts"
)

// mountVolumeIn makes folder a mount point of the volume named by its GUID
// name, \\?\Volume{GUID}\, as SetVolumeMountPoint writes one, without the
// mount manager's record, which needs an administrator.
func mountVolumeIn(t *testing.T, folder, volume string) {
	t.Helper()
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	target, err := windows.UTF16FromString(`\??\` + volume[len(`\\?\`):])
	if err != nil {
		t.Fatal(err)
	}
	target = target[:len(target)-1]

	// The mount point buffer: tag, data length, reserved, the substitute
	// name's offset and length, the print name's offset and length, then
	// the substitute name and an empty print name, each ending in a zero.
	names := 2*len(target) + 2 + 2
	data := make([]byte, 16+names)
	put16 := func(at int, value uint16) { *(*uint16)(unsafe.Pointer(&data[at])) = value }
	*(*uint32)(unsafe.Pointer(&data[0])) = windows.IO_REPARSE_TAG_MOUNT_POINT
	put16(4, uint16(8+names))
	put16(8, 0)
	put16(10, uint16(2*len(target)))
	put16(12, uint16(2*len(target)+2))
	put16(14, 0)
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&data[16])), len(target)), target)

	name, err := windows.UTF16PtrFromString(folder)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	var size uint32
	if err := windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &size, nil); err != nil {
		t.Fatalf("write the mount point at %s: %v", folder, err)
	}
	// Removing the mount point removes only the folder, never the volume's
	// files; it goes before the temporary folder's own cleanup.
	t.Cleanup(func() {
		if err := windows.RemoveDirectory(name); err != nil {
			t.Errorf("remove the mount point at %s: %v", folder, err)
		}
	})
}

// volumeOf is the GUID name of the volume mounted at root.
func volumeOf(t *testing.T, root string) string {
	t.Helper()
	name := make([]uint16, windows.MAX_PATH)
	pointer, err := windows.UTF16PtrFromString(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.GetVolumeNameForVolumeMountPoint(pointer, &name[0], uint32(len(name))); err != nil {
		t.Fatal(err)
	}
	return windows.UTF16ToString(name)
}

// TestMountPointTargetRefusesAnEmptySubstituteName reads a mount point
// buffer whose substitute name is empty and ends the buffer: it is no
// target, and reading it does not index past the buffer.
func TestMountPointTargetRefusesAnEmptySubstituteName(t *testing.T) {
	data := make([]byte, 16)
	*(*uint32)(unsafe.Pointer(&data[0])) = windows.IO_REPARSE_TAG_MOUNT_POINT
	if target, ok := mountPointTarget(data); ok {
		t.Fatalf("mount point target = %q, want none", target)
	}
}

func TestOpenDirectoryCrossesAVolumeMountedInAFolder(t *testing.T) {
	base := t.TempDir()
	drive := filepath.VolumeName(base) + `\`
	mounted := filepath.Join(base, "mounted")
	mountVolumeIn(t, mounted, volumeOf(t, drive))
	first, _, _ := strings.Cut(base[len(drive):], `\`)
	inside := filepath.Join(mounted, first)
	below := filepath.Join(mounted, base[len(drive):])

	for _, directory := range []string{mounted, inside, below} {
		opened, err := OpenDirectory(context.Background(), directory)
		if err != nil {
			t.Fatalf("open %s: %v", directory, err)
		}
		opened.Close()
	}

	opened, err := OpenDirectory(t.Context(), mounted)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	got, err := volumeRootName(windows.Handle(opened.Fd()))
	if want := volumeOf(t, drive); err != nil || !strings.EqualFold(got, want) {
		t.Fatalf("mounted volume = (%q, %v), want %q", got, err, want)
	}
}

func TestOpenDirectoryRefusesAJunctionThatIsNotAVolumeRoot(t *testing.T) {
	base := t.TempDir()
	drive := filepath.VolumeName(base) + `\`
	folder := filepath.Join(base, "folder")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	// A junction to a folder of the volume, by the volume's GUID name.
	junction := filepath.Join(base, "junction")
	mountVolumeIn(t, junction, volumeOf(t, drive)+folder[len(drive):]+`\`)

	_, err := OpenDirectory(context.Background(), junction)
	if !errors.Is(err, listing.ErrLink) {
		t.Fatalf("open the junction = %v, want listing.ErrLink", err)
	}
}

func TestLocatePathReturnsAnIdentifiedMountOpenError(t *testing.T) {
	mounted := filepath.Join(t.TempDir(), "unavailable")
	mountVolumeIn(t, mounted, `\\?\Volume{ffffffff-ffff-ffff-ffff-ffffffffffff}\`)

	parent, err := OpenSearchDirectory(t.Context(), filepath.Dir(mounted))
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	if _, err := mountedVolumeName(int(parent.Fd()), filepath.Base(mounted)); err != nil {
		t.Fatalf("identify the mount: %v", err)
	}
	opened, openErr := OpenSearchDirectory(t.Context(), mounted)
	if openErr == nil {
		opened.Close()
	}
	if openErr == nil || errors.Is(openErr, listing.ErrLink) {
		t.Fatalf("open the identified mount = %v, want an open error", openErr)
	}

	locate := func(context.Context, *os.File, string) (mounts.Location, error) {
		t.Error("placement consulted the parent mount after the identified mount failed to open")
		return mounts.Location{}, nil
	}
	place, err := LocatePath(t.Context(), filepath.Join(mounted, "child"), locate)
	// Swath wraps its cause in its own *os.PathError; compare the native causes.
	var openCause, placeCause windows.Errno
	if !errors.As(openErr, &openCause) || !errors.As(err, &placeCause) || placeCause != openCause ||
		place != (Place{}) || !strings.Contains(err.Error(), mounted) {
		t.Fatalf("placement = (%+v, %v), want the open error for %s (%v)", place, err, mounted, openErr)
	}
}
