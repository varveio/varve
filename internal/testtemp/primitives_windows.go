// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package testtemp

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func denyRead(t *testing.T, path string, mode os.FileMode, searchable bool) (func() error, error) {
	t.Helper()
	mask := windows.ACCESS_MASK(windows.FILE_READ_DATA)
	if mode.IsDir() && !searchable {
		mask |= windows.FILE_TRAVERSE
	}
	return denyAccess(t, path, mask)
}

func denyAccess(t *testing.T, path string, mask windows.ACCESS_MASK) (func() error, error) {
	t.Helper()
	const dacl = windows.DACL_SECURITY_INFORMATION
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, dacl)
	if err != nil {
		return nil, err
	}
	original, _, err := descriptor.DACL()
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}

	denied, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask,
		AccessMode:        windows.DENY_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, original)
	if err != nil {
		return nil, err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, dacl, nil, nil, denied, nil); err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Skip(permissionUnavailable)
		}
		return nil, err
	}
	restore := func() error {
		return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, dacl, nil, nil, original, nil)
	}
	return restore, nil
}

// UnreadableTree denies enumeration of folder and lookup of its existing
// descendant. Both restrictions are restored when the test ends.
func UnreadableTree(t *testing.T, folder, descendant string) {
	t.Helper()

	// Windows can bypass a parent's traverse check. Deny the metadata
	// access on the descendant that a live lookup actually requests.
	restore, err := denyAccess(t, descendant, windows.FILE_READ_ATTRIBUTES)
	if err != nil {
		t.Fatal(err)
	}
	restoreFixture(t, restore)
	Unreadable(t, folder)

	name, err := windows.UTF16PtrFromString(descendant)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err == nil {
		windows.CloseHandle(handle)
	}
	requirePermissionDenied(t, descendant, err)
}

func symlinkPrivilegeMissing(err error) bool {
	return errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD)
}

func directoryLink(t *testing.T, target, link string) {
	t.Helper()
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	target, err := filepath.Abs(target)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatalf("junction target %q is not a directory", target)
	}

	if err := junction(target, link); err != nil {
		if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
			t.Skip("directory link fixture: junctions unavailable on test volume")
		}
		t.Fatal(err)
	}
}

func junction(target, link string) error {
	if err := os.Mkdir(link, 0o700); err != nil {
		return err
	}
	if err := setJunction(link, target); err != nil {
		if removeErr := os.Remove(link); removeErr != nil {
			return removeErr
		}
		return err
	}
	return nil
}

func setJunction(link, target string) error {
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	substitute, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		return err
	}
	display, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}

	// The mount-point reparse data has two UTF-16 names. Lengths exclude
	// their terminators, while the second name's offset includes the first.
	data := make([]byte, 16, 16+2*(len(substitute)+len(display)))
	binary.LittleEndian.PutUint32(data, windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(data[4:], uint16(8+2*(len(substitute)+len(display))))
	binary.LittleEndian.PutUint16(data[10:], uint16(2*(len(substitute)-1)))
	binary.LittleEndian.PutUint16(data[12:], uint16(2*len(substitute)))
	binary.LittleEndian.PutUint16(data[14:], uint16(2*(len(display)-1)))
	for _, unit := range substitute {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}
	for _, unit := range display {
		data = binary.LittleEndian.AppendUint16(data, unit)
	}

	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	var returned uint32
	return windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &data[0], uint32(len(data)), nil, 0, &returned, nil)
}

func socketFallbackDirectory() string {
	return ""
}
