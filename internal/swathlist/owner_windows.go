// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathlist

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A byte-range lock on Windows belongs to the process that took it, so a
// listing child cannot inherit the owner lock as a Unix child inherits its
// flock. The carrier instead ties the child to itself before the child runs
// at all (startOwnedChild, ownChild): the child is created suspended in a
// job that ends every process in it once the last handle to the job
// closes, which only the carrier holds, and is recorded beside the owner
// lock's byte; only then does it run. The carrier's death, however it
// comes, so ends the child at once, and until the child has exited the
// record makes the owner lock count as held (checkChildOwner).

// childRecordOffset is where, after the lock byte, the owner file records
// its listing child: its process ID, then its creation time.
const childRecordOffset = 1

// childRecordSize is the size of the record of a listing child.
const childRecordSize = 4 + 8

// passOwnerLock passes nothing on Windows (startOwnedChild).
func passOwnerLock(*exec.Cmd, *os.File) {}

// keepOwnerLockFromHelpers has nothing to keep on Windows: the child
// inherits no owner handle.
func keepOwnerLockFromHelpers() {}

// childJob is the kill-on-close job a listing child runs in. Closing it
// ends every process still in it.
type childJob windows.Handle

// Close closes this process's handle to the job.
func (job childJob) Close() error {
	return windows.CloseHandle(windows.Handle(job))
}

// newChildJob creates a job that ends its processes once its last handle
// closes. Its handle is not inheritable, so no child holds the job open.
func newChildJob() (childJob, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create the listing child's job: %w", err)
	}

	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		return 0, errors.Join(fmt.Errorf("make the listing child's job end it: %w", err), windows.CloseHandle(job))
	}
	return childJob(job), nil
}

// ownChild records the suspended child created, already in its job
// (startInJob), in owner, and only then resumes it.
func ownChild(created windows.ProcessInformation, owner *os.File) error {
	born, err := processCreationTime(created.Process)
	if err != nil {
		return fmt.Errorf("identify the listing child: %w", err)
	}
	var record [childRecordSize]byte
	binary.LittleEndian.PutUint32(record[:4], created.ProcessId)
	binary.LittleEndian.PutUint64(record[4:], born)
	if _, err := owner.WriteAt(record[:], childRecordOffset); err != nil {
		return fmt.Errorf("record the listing child: %w", err)
	}
	if _, err := windows.ResumeThread(created.Thread); err != nil {
		return fmt.Errorf("resume the listing child: %w", err)
	}
	return nil
}

// checkChildOwner reports ErrLockHeld while the listing child the owner
// file records has not exited, whether or not its carrier still holds the
// lock byte. The process handle it opens is the witness: the system
// signals it only once the child has exited, and a carrier that dies
// before its child ends that child (startOwnedChild). A record of a
// process that has exited, or whose ID another process now has, is free.
// A recorded process this process may not open is an error: whether it is
// the child still running cannot be told, so the lock is not taken.
func checkChildOwner(file *os.File) error {
	var record [childRecordSize]byte
	n, err := file.ReadAt(record[:], childRecordOffset)
	if n == 0 && errors.Is(err, io.EOF) {
		return nil // No listing child has been started.
	}
	if err != nil {
		return fmt.Errorf("read the listing child's record: %w", err)
	}

	pid := binary.LittleEndian.Uint32(record[:4])
	process, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	switch {
	case errors.Is(err, windows.ERROR_INVALID_PARAMETER):
		return nil // No process has the ID.
	case err != nil:
		return fmt.Errorf("open the listing child: %w", err)
	}
	defer windows.CloseHandle(process)

	born, err := processCreationTime(process)
	if err != nil {
		return fmt.Errorf("identify the listing child: %w", err)
	}
	if born != binary.LittleEndian.Uint64(record[4:]) {
		return nil // Another process has the ID now.
	}
	state, err := windows.WaitForSingleObject(process, 0)
	if err != nil {
		return fmt.Errorf("wait for the listing child: %w", err)
	}
	if state != windows.WAIT_OBJECT_0 {
		return ErrLockHeld
	}
	return nil
}

// processCreationTime is when process was created, in the system's
// 100-nanosecond file time; with its ID it names one process for good.
func processCreationTime(process windows.Handle) (uint64, error) {
	var born, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(process, &born, &exited, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(born.HighDateTime)<<32 | uint64(born.LowDateTime), nil
}
