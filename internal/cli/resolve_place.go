// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storagepath"
)

// place places a machine's path among that machine's Filesystems by
// *Placing a machine's path* in api/v1/spec/api/schemas/FilesystemSettings.md:
// the Filesystem that holds it deepest, by its path or a firmlink's machine path.
func (s *session) place(ctx context.Context, at location) (location, error) {
	found, err := s.placements(ctx, at)
	if err != nil {
		return location{}, err
	}

	best := bestPlacement(found)
	if at.here {
		return s.placeHere(ctx, at, best)
	}
	if best == nil {
		printed := at.machinePath
		if !at.ownMachine {
			printed = string(at.machine.Slug) + ":" + at.machinePath
		}
		return location{}, s.notInFilesystem(ctx, printed, at.ownMachine)
	}

	return best.located(), nil
}

// placeHere places at, a path on the machine VARVE_MACHINE names, in best, the
// deepest of its Filesystems that holds it. With no best, the marker of its
// disk places it. A marker that names a Filesystem of another machine is
// refused.
func (s *session) placeHere(ctx context.Context, at location, best *placement) (location, error) {
	byMarker, err := s.markerHere(ctx, at)
	if err != nil {
		return location{}, err
	}
	switch {
	case best != nil:
		return best.located(), nil
	case byMarker != nil:
		return *byMarker, nil
	default:
		return location{}, s.notInFilesystem(ctx, at.machinePath, true)
	}
}

// scopeHere returns the scope of at. A path on the machine VARVE_MACHINE names
// stays unplaced, for the server to place, unless only the marker of its disk
// places it. A marker that names a Filesystem of another machine is refused.
func (s *session) scopeHere(ctx context.Context, at location) (location, error) {
	if !at.here {
		return at, nil
	}
	byMarker, err := s.markerHere(ctx, at)
	if err != nil || byMarker == nil {
		return at, err
	}
	found, err := s.placements(ctx, at)
	if err != nil {
		return location{}, err
	}
	if bestPlacement(found) != nil {
		return at, nil
	}
	return *byMarker, nil
}

// targetScope is what a TARGET scopes a query to: a path in a storage, spelled
// as its disk spells it, or a machine and an unplaced path on it.
type targetScope struct {
	at location
	// path is the path in at.storage, or on the machine. "" is the whole
	// machine.
	path string
}

// resolveScope returns the scope typed names. beforeSpelling, when not nil,
// runs before a storage's path is spelled: status learns the record's own
// machine there without reading the record.
func (s *session) resolveScope(ctx context.Context, typed typedTarget, beforeSpelling func(context.Context)) (targetScope, error) {
	at, err := s.locate(ctx, typed)
	if err == nil {
		at, err = s.scopeHere(ctx, at)
	}
	if err != nil {
		return targetScope{}, err
	}
	if at.storage == nil {
		return targetScope{at: at, path: at.machineScopePath()}, nil
	}
	if beforeSpelling != nil {
		beforeSpelling(ctx)
	}
	path, err := s.diskSpelling(ctx, at)
	return targetScope{at: at, path: path}, err
}

// markerHere is where the marker of the disk that holds at places it, nil when
// none does. A marker that names a Filesystem of another machine is
// MARKER_CONFLICT, with the details addStorage gives.
func (s *session) markerHere(ctx context.Context, at location) (*location, error) {
	byMarker, top, err := s.markedPath(ctx, at.machinePath)
	switch {
	case isCode(err, apierr.CodeStorageNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	settings := byMarker.storage.Filesystem
	if settings == nil {
		return nil, nil
	}
	if settings.MachineID == at.machine.ID {
		return &byMarker, nil
	}
	label := printable(s.rooted(ctx, *byMarker.storage).label())
	return nil, otherDiskConflict("other_machine", top, byMarker.storage,
		fmt.Sprintf("%s is on the disk whose marker %s names the Filesystem %s of the machine %s, not of this machine, %s",
			printablePath(at.machinePath), printablePath(markerFile(top)), label, printable(s.machineSlug(ctx, settings.MachineID)), printable(string(at.machine.Slug))),
		step{"to read it as recorded", s.app.commandLine(programName+" storage show", label)})
}

// bestPlacement is the placement that holds a machine's path deepest, a
// Filesystem's own path before a firmlink as deep; nil when none does.
func bestPlacement(found []placement) *placement {
	var best *placement
	for i := range found {
		p := &found[i]
		if best == nil || p.depth > best.depth || (p.depth == best.depth && p.top && !best.top) {
			best = p
		}
	}

	return best
}

// placement is a Filesystem that holds a machine's path: by its own path
// (top) or by a firmlink's machine path, which is depth components deep.
// rest is what follows that path, and path the machine's path in the
// Filesystem.
type placement struct {
	storage *apiv1.Storage
	depth   int
	path    string
	rest    string
	top     bool
}

// placements are the Filesystems of at's machine that hold its path, by
// their own path and by each firmlink, matched and counted by at's
// grammar.
func (s *session) placements(ctx context.Context, at location) ([]placement, error) {
	filesystems, err := s.recordFilesystems(ctx)
	if err != nil {
		return nil, err
	}

	return placementsAmong(filesystems, at), nil
}

// placementsAmong is placements among the given Filesystems.
func placementsAmong(filesystems []apiv1.Storage, at location) []placement {
	underMount, depth := placeUnder, components
	if at.posix {
		underMount, depth = placeUnderPOSIX, posixComponents
	}

	var found []placement
	for i := range filesystems {
		storage := &filesystems[i]
		settings := storage.Filesystem
		if settings == nil || settings.MachineID != at.machine.ID {
			continue
		}

		if rest, ok := underMount(settings.Path, at.machinePath); ok {
			found = append(found, placement{storage: storage, depth: depth(settings.Path), path: rest, rest: rest, top: true})
		}
		if settings.BootVolumeGroup == nil {
			continue
		}
		for _, link := range settings.BootVolumeGroup.Firmlinks {
			if rest, ok := underMount(link.MachinePath, at.machinePath); ok {
				found = append(found, placement{storage: storage, depth: depth(link.MachinePath), path: joinPath(link.FilesystemPath, rest), rest: rest})
			}
		}
	}

	return found
}

// located is the path p places.
func (p placement) located() location {
	return location{storage: p.storage, path: p.path}
}

// placeUnder reports whether a machine's path is at or under mount, a
// Filesystem's path or a firmlink's machine path, and what follows it.
// Both are spelled as mount's machine spells paths: by the rules of
// Windows when mount has a drive or a share, otherwise as placeUnderPOSIX
// spells them.
func placeUnder(mount, path string) (string, bool) {
	if fileuri.HasWindowsVolume(mount) {
		return storagepath.WindowsRelative(fileuri.CleanWindowsPath(mount), fileuri.CleanWindowsPath(path))
	}

	return placeUnderPOSIX(mount, path)
}

// placeUnderPOSIX is placeUnder with both spelled as POSIX paths, as
// written with empty components dropped, whatever mount's shape.
func placeUnderPOSIX(mount, path string) (string, bool) {
	if !strings.HasPrefix(path, "/") {
		return "", false
	}

	mount, path = cleanSlashPath(mount), cleanSlashPath(path)
	if path == mount {
		return "", true
	}

	return strings.CutPrefix(path, strings.TrimSuffix(mount, "/")+"/")
}

// posixComponents is the depth of a POSIX path: its components between
// "/", a \ being part of a name.
func posixComponents(path string) int {
	return len(strings.FieldsFunc(path, func(r rune) bool { return r == '/' }))
}

func joinPath(base, rest string) string {
	return filesystemPath(base + "/" + rest)
}

// notInFilesystem is the failure of a path on a machine that no recorded
// Filesystem holds. Only on the record's own machine, or the one
// VARVE_MACHINE names through a server, does it have a step.
// It adds the path's disk where storage add takes the path
// as it is printed (or says why it cannot, addDiskStep), and otherwise
// shows the disks.
func (s *session) notInFilesystem(ctx context.Context, path string, own bool) error {
	var steps []step
	named := s.namedHere(ctx)
	switch {
	case !own:
	case named != nil && !named.addable():
		// storage add cannot add a disk of a machine it cannot create, nor one of
		// this machine from Windows.
		steps = findMachineSteps
	case (s.endpoint == "" || named != nil) && addableFolder(path):
		add := addDiskStep(ctx, s.app.host, path)
		steps = append(steps, add)
		if add.label == "to add its disk" {
			steps = append(steps, s.afterAddDiskSteps(ctx)...)
		}
	default:
		steps = append(steps, step{"to see this machine's disks", programName + " machine mounts"})
	}

	failure := apierr.New(apierr.CodeStorageNotFound, path+" is not in a Filesystem of this record", map[string]any{"storage": path})

	return explained(failure, failureText{sentence: printablePath(path) + " is not in a Filesystem of this record", steps: steps})
}

// afterAddDiskSteps explains how to retry a listing after adding the disk of a
// folder of this computer. A disk of the machine VARVE_MACHINE names is listed
// first, since no server reads it live.
func (s *session) afterAddDiskSteps(ctx context.Context) []step {
	if s.endpoint == "" || s.namedHere(ctx) == nil {
		return s.afterAddSteps(false)
	}
	switch commandName(s.command) {
	case "du", "patterns", "ls":
		return []step{
			{"then, to list it on this machine", programName + " inventory create SLUG"},
			{"then, to read it from that inventory", "retry your command without --live or --refresh"},
		}
	default:
		return nil
	}
}

// afterAddSteps explains how to retry a listing after adding its storage.
func (s *session) afterAddSteps(directoryBucket bool) []step {
	switch commandName(s.command) {
	case "du", "patterns", "ls":
		if directoryBucket {
			return []step{{"to use a listing made elsewhere", programName + " inventory import --help"}}
		}
		retry := "retry your command"
		if refresh, _ := s.command.Flags().GetBool("refresh"); refresh {
			retry += " with --live in place of --refresh"
		}
		return []step{
			{"then, to read it live", retry},
			{"optional, for faster repeat or offline reads", programName + " inventory create SLUG"},
		}
	default:
		return nil
	}
}

// addDiskStep is the step that adds the disk of folder: storage add. Where
// the mount cannot be looked up, storage add cannot add the disk, and the
// step says so instead of naming it.
func addDiskStep(ctx context.Context, h host, folder string) step {
	place, err := localfs.LocatePath(ctx, folder, h.openedMountLocator())
	if err != nil || !place.Located {
		return step{"storage add cannot add its disk", "the mount it is on cannot be looked up on this machine"}
	}

	return step{"to add its disk", h.commandLine(programName+" storage add", folder)}
}

// addableFolder reports whether path is what storage add takes: an existing
// folder of this machine that no symbolic link leads to. A path that cannot
// be looked up is not one.
func addableFolder(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return false
	}

	info, err := os.Lstat(path)

	return err == nil && info.IsDir()
}
