// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/mounts"
	"github.com/varveio/varve/internal/storagepath"
)

// BootVolumeGroup is where a Mac shows the Filesystem of its boot Data
// volume: its root at the machine's "/" (storagepath.Machine.Resolve) and
// its verified firmlinks, in order of machine path by components
// (mounts.VerifyFirmlinks).
type BootVolumeGroup struct {
	Firmlinks []storagepath.Firmlink
}

// BootDisk reads the boot disk of the machine the server runs on.
type BootDisk interface {
	// DataVolume returns the running system's boot Data volume when / is
	// the sealed system of its volume group, and none otherwise.
	DataVolume(context.Context) (mounts.DataVolume, error)

	// Firmlinks returns the firmlinks verified against the given Data
	// volume, which the volume opened at its mount point must still be; a
	// *mounts.FirmlinkError refuses the group.
	Firmlinks(context.Context, mounts.DataVolume) ([]mounts.Firmlink, error)
}

// FilesystemPlace is a Filesystem of a machine as a PlacementCheck sees it.
type FilesystemPlace struct {
	ID              extid.Payload
	Locator         string
	BootVolumeGroup *BootVolumeGroup
}

// PlacementCheck runs inside a write's transaction over the Filesystems of
// one machine, the written one's, other than the one written, and refuses
// a placement the record must not hold.
type PlacementCheck func(others []FilesystemPlace) error

// maxFirmlinks is how many firmlinks a boot volume group given in a request
// holds at most (api/v1/spec/api/addStorage.md). macOS has about 20.
const maxFirmlinks = 128

// ValidBootVolumeGroup reports whether a stored group has the shape the API
// promises: UTF-8 machine paths other than "/", unique and in order by
// components, each leading to a non-root Filesystem path, and pairs that
// agree with one another.
func ValidBootVolumeGroup(group BootVolumeGroup) bool {
	for index, firmlink := range group.Firmlinks {
		if firmlink.MachinePath == "/" || !storagepath.ValidMachinePath(firmlink.MachinePath) {
			return false
		}
		if firmlink.FilesystemPath == "" || !storagepath.Valid(extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}, firmlink.FilesystemPath) {
			return false
		}
		if index > 0 && compareMachinePaths(group.Firmlinks[index-1].MachinePath, firmlink.MachinePath) >= 0 {
			return false
		}
	}

	return firmlinksAgree(group.Firmlinks)
}

// firmlinksAgree reports whether, wherever one pair's path lies inside
// another's, its other path lies inside the other's at the same place.
func firmlinksAgree(firmlinks []storagepath.Firmlink) bool {
	for _, inner := range firmlinks {
		for _, outer := range firmlinks {
			if inner == outer {
				continue
			}
			machineRest, machineInside := storagepath.MachineRelative(outer.MachinePath, inner.MachinePath)
			pathRest, pathInside := storagepath.MachineRelative("/"+outer.FilesystemPath, "/"+inner.FilesystemPath)
			if machineInside != pathInside || machineInside && machineRest != pathRest {
				return false
			}
		}
	}

	return true
}

// compareMachinePaths orders absolute paths by their components.
func compareMachinePaths(left, right string) int {
	return slices.Compare(strings.Split(left, "/"), strings.Split(right, "/"))
}

// refuseSealedSystem refuses adding the volume at point when it is the
// sealed system of a Mac whose boot disk has a Data volume, naming the Data
// volume to add instead.
func (s *Service) refuseSealedSystem(ctx context.Context, point string) error {
	return RefuseSealedSystem(ctx, s.bootDisk, point)
}

// RefuseSealedSystem refuses adding the volume at point when it is the sealed
// system of a Mac whose boot disk has a Data volume, naming the Data volume to
// add instead.
func RefuseSealedSystem(ctx context.Context, disk BootDisk, point string) error {
	if disk == nil || point != "/" {
		return nil
	}
	data, err := disk.DataVolume(ctx)
	if err != nil {
		return errMountsUnreadable(err)
	}
	if data.Point == "" {
		return nil
	}

	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("the sealed macOS system volume is not added; add the Data volume at %s", data.Point), map[string]any{
		"option":      "locator",
		"data_volume": data.Point,
	})
}

// bootVolumeGroup is ReadBootVolumeGroup of the Filesystem at locator.
func (s *Service) bootVolumeGroup(ctx context.Context, locator string) (*BootVolumeGroup, error) {
	if s.bootDisk == nil {
		return nil, nil
	}
	directory, err := locatorDirectory(locator)
	if err != nil {
		return nil, err
	}

	return ReadBootVolumeGroup(ctx, s.bootDisk, directory)
}

// ReadBootVolumeGroup reads and verifies, from this machine's boot disk, the
// group of the Filesystem whose mount's top is directory. It is nil unless that
// is the mount point of the boot Data volume, in the mount table's spelling.
func ReadBootVolumeGroup(ctx context.Context, disk BootDisk, directory string) (*BootVolumeGroup, error) {
	if disk == nil {
		return nil, nil
	}
	data, err := disk.DataVolume(ctx)
	if err != nil {
		return nil, errMountsUnreadable(err)
	}
	if data.Point == "" || directory != data.Point {
		return nil, nil
	}

	verified, err := disk.Firmlinks(ctx, data)
	if err != nil {
		return nil, mapFirmlinkError(err)
	}
	group := &BootVolumeGroup{Firmlinks: make([]storagepath.Firmlink, len(verified))}
	for index, firmlink := range verified {
		group.Firmlinks[index] = storagepath.Firmlink{MachinePath: firmlink.Source, FilesystemPath: firmlink.Target}
	}
	if !ValidBootVolumeGroup(*group) {
		return nil, apierr.New(apierr.CodeUnavailable, "the boot volume group's firmlinks could not be recorded", nil)
	}

	return group, nil
}

// refuseBootDataSpelling holds every Filesystem add to the boot Data
// volume's one spelling, its mount point as the mount table lists it, before
// anything is read or written. The request's directory, and with addMount
// the top of the mount it is on, is refused with INVALID_REQUEST when it is
// the top of the boot Data volume, or the place of a Filesystem holding a
// boot volume group, under any other spelling; and with UNAVAILABLE when
// the volume at the Data volume's mount point is not the one the mount table
// lists. It validates the add's one lookup, which later steps use, so they
// may take the exact spelling for granted. It reads the recorded
// Filesystems through places.
func (s *Service) refuseBootDataSpelling(ctx context.Context, directory string, location mounts.Location, skipped, addMount bool, places filesystemPlaces) error {
	if s.bootDisk == nil {
		return nil
	}
	data, err := s.bootDisk.DataVolume(ctx)
	if err != nil {
		return errMountsUnreadable(err)
	}

	tops := []string{directory}
	switch {
	case skipped:
	case data.Point != "" && location.Point == data.Point && location.Mount != data.ID:
		return apierr.New(apierr.CodeUnavailable, fmt.Sprintf("the volume at %s is not the boot Data volume the mount table lists", data.Point), nil)
	case data.ID != "" && location.Top() && location.Mount == data.ID && directory != data.Point:
		return errBootDataSpelling(data.Point)
	case addMount && location.Point != directory:
		tops = append(tops, location.Point)
	}

	for _, top := range tops {
		if err := s.refuseGroupSpelling(top, data.Point, places); err != nil {
			return err
		}
	}
	return nil
}

// refuseGroupSpelling refuses top when it is the place of a Filesystem
// holding a boot volume group under a spelling other than that Filesystem's
// locator, or than the Data volume's mount point when one is listed.
func (s *Service) refuseGroupSpelling(top, dataPoint string, places filesystemPlaces) error {
	registration, err := s.files.InspectFilesystem(fileLocator(top))
	if err != nil {
		return err
	}
	existing, found, err := s.sameDirectoryFilesystem(registration, places)
	if err != nil || !found || existing.BootVolumeGroup == nil {
		return err
	}

	recorded, err := locatorDirectory(existing.CurrentLocator)
	if err != nil {
		return err
	}
	exact := dataPoint
	if exact == "" {
		exact = recorded
	}
	if top != recorded || top != exact {
		return errBootDataSpelling(exact)
	}
	return nil
}

// errBootDataSpelling refuses another spelling of the boot Data volume,
// naming the one to use.
func errBootDataSpelling(exact string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("the boot Data volume is added by its mount point's spelling, %s", exact), map[string]any{
		"option":      "locator",
		"data_volume": exact,
	})
}

// mapFirmlinkError maps a group that cannot be recorded to UNAVAILABLE:
// the group cannot express what was verified, or an inspection failed.
func mapFirmlinkError(err error) error {
	var failure *mounts.FirmlinkError
	if !errors.As(err, &failure) {
		return apierr.Wrap(apierr.CodeUnavailable, "the boot volume group could not be verified", nil, err)
	}

	details := map[string]any{"reason": failure.Reason}
	if failure.MachinePath != "" {
		details["machine_path"] = failure.MachinePath
	}
	if failure.Conflict {
		return apierr.New(apierr.CodeUnavailable, "the boot volume group cannot record "+failure.Error(), details)
	}
	return apierr.Wrap(apierr.CodeUnavailable, "the boot volume group could not be verified: "+failure.Error(), details, failure.Err)
}

// placementCheck refuses a Filesystem at locator with group that the record
// must not hold beside others of its machine, the record's own when own
// (api/v1/spec/api/addStorage.md, Two Filesystems at one place).
func placementCheck(locator string, group *BootVolumeGroup, own bool) PlacementCheck {
	return func(others []FilesystemPlace) error {
		for _, other := range others {
			if group != nil && (other.Locator == "file:///" || other.BootVolumeGroup != nil) {
				return errPlacementConflict(samePlace, "the machine already has a Filesystem at / or with a boot volume group", other, own)
			}
			if locator == "file:///" && other.BootVolumeGroup != nil {
				return errPlacementConflict(samePlace, "the machine's boot Data volume is shown at /", other, own)
			}
		}

		places := make([]storagepath.MachineFilesystem, 0, len(others)+1)
		places = append(places, MachineFilesystemFromLocator(locator, own, group))
		for _, other := range others {
			places = append(places, MachineFilesystemFromLocator(other.Locator, own, other.BootVolumeGroup))
		}
		if !own {
			for index, place := range places[1:] {
				if place.Windows != places[0].Windows {
					return errPlacementConflict(otherPathForm, "the machine has Windows paths or others, not both", others[index], own)
				}
			}
		}
		machine := storagepath.NewMachine(places)

		// The written Filesystem is first, so a repeated place is always one
		// of the others, which the error names.
		seen := map[string]bool{}
		for index := range places {
			place := machine.Place(index)
			if place == "" {
				continue
			}
			if seen[place] {
				return errPlacementConflict(samePlace, "two Filesystems of the machine would be at one place, "+place, others[index-1], own)
			}
			seen[place] = true
		}

		return nil
	}
}

// MachineFilesystemFromLocator prepares a Filesystem for placement, of the
// record's own machine when own, using the original locator to determine
// whether its boot group can apply.
func MachineFilesystemFromLocator(locator string, own bool, group *BootVolumeGroup) storagepath.MachineFilesystem {
	if group == nil {
		return storagepath.MachineFilesystemFromLocator(locator, own, false, nil)
	}

	return storagepath.MachineFilesystemFromLocator(locator, own, true, group.Firmlinks)
}

// MachineFilesystem is a Filesystem at root, with group or none, as address
// resolution on its machine sees it.
func MachineFilesystem(root string, group *BootVolumeGroup) storagepath.MachineFilesystem {
	if group == nil {
		return storagepath.MachineFilesystem{Root: root}
	}

	return storagepath.MachineFilesystem{Root: root, Boot: true, Firmlinks: group.Firmlinks}
}

// The reasons of FILESYSTEM_CONFLICT.
const (
	samePlace     = "same_place"
	otherPathForm = "other_path_form"
)

// errPlacementConflict names the Filesystem a placement conflicts with.
func errPlacementConflict(reason, message string, other FilesystemPlace, own bool) error {
	id := filesystemStorageID(other.ID).String()
	path, ok := storagepath.LocatorNativePath(other.Locator, own)
	if !ok {
		path = other.Locator
	}
	return apierr.New(apierr.CodeFilesystemConflict, fmt.Sprintf("%s: the Filesystem %s at %s", message, id, path), map[string]any{"storage_id": id, "reason": reason})
}

// storedBootVolumeGroup is a boot volume group as a record stores it, the
// API's shape.
type storedBootVolumeGroup struct {
	Root      string           `json:"root"`
	Firmlinks []storedFirmlink `json:"firmlinks"`
}

type storedFirmlink struct {
	MachinePath    string `json:"machine_path"`
	FilesystemPath string `json:"filesystem_path"`
}

// EncodeBootVolumeGroup is group as the JSON object a record stores.
func EncodeBootVolumeGroup(group BootVolumeGroup) ([]byte, error) {
	stored := storedBootVolumeGroup{Root: "/", Firmlinks: make([]storedFirmlink, len(group.Firmlinks))}
	for index, firmlink := range group.Firmlinks {
		stored.Firmlinks[index] = storedFirmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath}
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("encode boot volume group: %w", err)
	}

	return encoded, nil
}

// DecodeBootVolumeGroup reads a stored group, refusing one without the
// group's shape (ValidBootVolumeGroup).
func DecodeBootVolumeGroup(stored []byte) (*BootVolumeGroup, error) {
	var decoded storedBootVolumeGroup
	if err := json.Unmarshal(stored, &decoded); err != nil || decoded.Root != "/" || decoded.Firmlinks == nil {
		return nil, errors.New("database contains an invalid boot volume group")
	}
	group := &BootVolumeGroup{Firmlinks: make([]storagepath.Firmlink, len(decoded.Firmlinks))}
	for index, firmlink := range decoded.Firmlinks {
		group.Firmlinks[index] = storagepath.Firmlink{MachinePath: firmlink.MachinePath, FilesystemPath: firmlink.FilesystemPath}
	}
	if !ValidBootVolumeGroup(*group) {
		return nil, errors.New("database contains an invalid boot volume group")
	}

	return group, nil
}
