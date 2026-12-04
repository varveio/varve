// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package mounts

import (
	"fmt"
	"slices"
	"strings"
)

// FirmlinkError reports a boot volume group that cannot be recorded.
// MachinePath names the firmlink concerned, or is empty when the failure
// identifies no particular firmlink. Conflict is true when the group cannot
// express what was verified, and false when an inspection failed.
type FirmlinkError struct {
	MachinePath string
	Reason      string
	Conflict    bool
	Err         error
}

// Error describes the failure.
func (err *FirmlinkError) Error() string {
	if err.MachinePath == "" {
		return err.Reason
	}

	return fmt.Sprintf("firmlink %s: %s", err.MachinePath, err.Reason)
}

// Unwrap returns the inspection failure, if any.
func (err *FirmlinkError) Unwrap() error {
	return err.Err
}

// ParseFirmlinkFile reads the text of /usr/share/firmlinks strictly: every
// line that is not empty is exactly two fields, an absolute machine path, a
// tab, and a relative path within the Data volume, each made of components
// that are neither empty, "." nor "..". Two lines with one machine path are
// refused too.
func ParseFirmlinkFile(data string) ([]Firmlink, error) {
	var firmlinks []Firmlink
	seen := map[string]bool{}
	for number, line := range strings.Split(data, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 2 || !absoluteComponents(fields[0]) || !relativeComponents(fields[1]) {
			return nil, &FirmlinkError{Reason: fmt.Sprintf("line %d of the firmlinks file does not parse", number+1)}
		}
		source, target := fields[0], fields[1]
		if seen[source] {
			return nil, &FirmlinkError{MachinePath: source, Reason: "the firmlinks file lists it twice"}
		}
		seen[source] = true
		firmlinks = append(firmlinks, Firmlink{Source: source, Target: target})
	}

	return firmlinks, nil
}

// DirectoryLookup is what opening one spelling of a firmlink found, one
// component at a time without following a symlink.
type DirectoryLookup struct {
	// Absent is true when a component does not exist or is not a directory.
	Absent bool

	// Device and Inode identify the opened directory, and Volume the volume
	// the system reports it on.
	Device uint64
	Inode  uint64
	Volume string

	// Err is a lookup that failed otherwise, such as for permission or I/O.
	Err error
}

// FirmlinkLookup opens both spellings of one firmlink: its machine path from
// /, and its path within the Data volume from the opened Data volume.
type FirmlinkLookup func(Firmlink) (machine, data DirectoryLookup)

// VerifyFirmlinks returns the firmlinks a boot volume group keeps, in order
// of their machine paths by components. A pair is kept when both spellings
// open as one directory on dataVolume. It is a mismatch, and left out, when
// both lookups finished otherwise; a mismatch whose machine path a kept
// pair's contains cannot be expressed, and kept pairs that do not agree with
// one another cannot either. A lookup that failed refuses the whole group.
func VerifyFirmlinks(firmlinks []Firmlink, dataVolume string, lookup FirmlinkLookup) ([]Firmlink, error) {
	var kept, mismatched []Firmlink
	for _, firmlink := range firmlinks {
		machine, data := lookup(firmlink)
		for _, side := range []DirectoryLookup{machine, data} {
			if side.Err != nil {
				return nil, &FirmlinkError{MachinePath: firmlink.Source, Reason: "it could not be inspected", Err: side.Err}
			}
		}
		if oneDirectory(machine, data, dataVolume) {
			kept = append(kept, firmlink)
		} else {
			mismatched = append(mismatched, firmlink)
		}
	}

	for _, left := range mismatched {
		for _, firmlink := range kept {
			if within(firmlink.Source, left.Source) {
				return nil, &FirmlinkError{MachinePath: left.Source, Reason: fmt.Sprintf("it does not lead into the Data volume, but %s around it does", firmlink.Source), Conflict: true}
			}
		}
	}
	if err := firmlinksAgree(kept); err != nil {
		return nil, err
	}

	slices.SortFunc(kept, func(left, right Firmlink) int {
		return slices.Compare(components(left.Source), components(right.Source))
	})
	return kept, nil
}

// oneDirectory reports whether both lookups opened one directory, by device
// and inode, on the Data volume.
func oneDirectory(machine, data DirectoryLookup, dataVolume string) bool {
	if machine.Absent || data.Absent {
		return false
	}

	return machine.Device == data.Device &&
		machine.Inode == data.Inode &&
		machine.Volume == dataVolume &&
		data.Volume == dataVolume
}

// firmlinksAgree refuses two kept firmlinks one of whose paths lies inside
// the other's while its other path does not lie inside at the same place,
// so writing a path through either gives the same answer.
func firmlinksAgree(firmlinks []Firmlink) error {
	for _, inner := range firmlinks {
		for _, outer := range firmlinks {
			if inner == outer {
				continue
			}
			sourceInside := within(outer.Source, inner.Source)
			targetInside := within("/"+outer.Target, "/"+inner.Target)
			if !sourceInside && !targetInside {
				continue
			}
			if !sourceInside || !targetInside || relativeWithin(outer.Source, inner.Source) != relativeWithin("/"+outer.Target, "/"+inner.Target) {
				return &FirmlinkError{MachinePath: inner.Source, Reason: fmt.Sprintf("it does not lead to the same place as %s", outer.Source), Conflict: true}
			}
		}
	}

	return nil
}

// absoluteComponents reports whether path is "/" followed by components
// that are neither empty, "." nor "..", and is not "/" alone.
func absoluteComponents(path string) bool {
	return strings.HasPrefix(path, "/") && relativeComponents(path[1:])
}

// relativeComponents reports whether path is components that are neither
// empty, "." nor "..", with no NUL.
func relativeComponents(path string) bool {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}

	return true
}

// DataVolume is the running system's boot Data volume as the mount table
// lists it: its mount point and its volume's filesystem ID, the identity
// Location.Mount reports on macOS. The zero value is none.
type DataVolume struct {
	Point string
	ID    string
}

// bootDataVolume returns the running system's boot Data volume when / is
// the system volume of its volume group: one volume is flagged as the
// root's Data volume, and another is mounted at / as the root. It returns
// none otherwise, where / is an ordinary volume.
func bootDataVolume(table []Volume) DataVolume {
	var data DataVolume
	split := false
	for _, volume := range table {
		if volume.Flags.Data && data.Point == "" {
			data = DataVolume{Point: volume.Point, ID: volume.ID}
		}
		if volume.Flags.Root && !volume.Flags.Data && volume.Point == "/" {
			split = true
		}
	}
	if !split {
		return DataVolume{}
	}

	return data
}

// confirmDataVolume refuses the volume opened at the Data volume's mount
// point, reported at point with the filesystem ID id, unless it is the
// volume the mount table listed: a volume mounted there since, or one that
// is not the top there, is not verified against.
func confirmDataVolume(listed DataVolume, point, id string) error {
	if point != listed.Point || listed.ID == "" || id != listed.ID {
		return &FirmlinkError{Reason: fmt.Sprintf("the volume at %s is not the boot Data volume the mount table lists", listed.Point)}
	}

	return nil
}
