// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package localfs

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CheckWindowsOwnerOnly requires a single allow ACE for the owning user.
// When protected is true the DACL must also prevent inheritance.
func CheckWindowsOwnerOnly(file *os.File, user *windows.SID, subject string, protected bool) error {
	handle := windows.Handle(file.Fd())
	var flags uint32
	if err := windows.GetVolumeInformationByHandle(handle, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return err
	}
	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return fmt.Errorf("%s requires a filesystem with persistent ACLs", subject)
	}

	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !owner.Equals(user) {
		return fmt.Errorf("%s is not owned by the current user", subject)
	}

	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if (protected && control&windows.SE_DACL_PROTECTED == 0) || dacl == nil || dacl.AceCount != 1 {
		return fmt.Errorf("%s must grant access only to the current user", subject)
	}
	var entry *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &entry); err != nil {
		return err
	}
	if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
		!(*windows.SID)(unsafe.Pointer(&entry.SidStart)).Equals(user) {
		return fmt.Errorf("%s must grant access only to the current user", subject)
	}
	return nil
}
