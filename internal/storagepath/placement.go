// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storagepath

import (
	"slices"
	"strings"
)

// Firmlink pairs a machine path of a Mac with the path, inside its boot Data
// volume's Filesystem, that the machine path leads to (Firmlink in
// api/v1/openapi.yaml).
type Firmlink struct {
	MachinePath    string
	FilesystemPath string
}

// MachineFilesystem is one Filesystem of a machine as addresses on that
// machine see it: the decoded path of its registration locator, "" when it
// has none, and whether it is the boot Data volume, with its firmlinks.
//
// Windows says that Root is a Windows path in a machine scope's spelling.
type MachineFilesystem struct {
	Root      string
	Windows   bool
	Boot      bool
	Firmlinks []Firmlink
}

// MachineFilesystemFromLocator prepares a locator for placement, of the
// record's own machine when own. Only a POSIX path can be the Mac boot Data
// volume's.
func MachineFilesystemFromLocator(locator string, own, boot bool, firmlinks []Firmlink) MachineFilesystem {
	path, ok := parseMachineLocator(locator, own)
	if !ok {
		return MachineFilesystem{}
	}
	if !boot || path.windows() {
		return MachineFilesystem{Root: path.tree(), Windows: path.windows()}
	}

	return MachineFilesystem{Root: path.tree(), Boot: true, Firmlinks: firmlinks}
}

// Subtree is part of one Filesystem's rows: those at or below Path, "" for
// the whole Filesystem, and not at or below any of Excluding.
type Subtree struct {
	Path      string
	Excluding []string
}

// Machine resolves the addresses of one machine from the record alone
// (Resolve, through DataSpelling). On a machine with a boot volume group,
// every path is first written in its Data spelling, through the deepest
// firmlink whose machine path contains it; on any other machine nothing is
// rewritten.
type Machine struct {
	filesystems []MachineFilesystem

	// places are the Data spellings of the registration locators, "" for a
	// locator without the grammar of an absolute path.
	places []string

	// boot is the index of the boot Data volume's Filesystem, or -1.
	boot int

	// data is the boot Filesystem's locator path, and firmlinks its valid
	// firmlinks.
	data      string
	firmlinks []Firmlink

	// windows says that the machine's paths are Windows paths.
	windows bool
}

// TakesWindowsPaths reports whether a machine with filesystems reads a path
// as a Windows path: none of them is at a path of the other form, as
// windows tells of each. A machine with none takes either (addStorage).
func TakesWindowsPaths[T any](filesystems []T, windows func(T) bool) bool {
	return !slices.ContainsFunc(filesystems, func(filesystem T) bool { return !windows(filesystem) })
}

// NewMachine prepares the Filesystems of one machine for resolution. Only
// the first Filesystem marked Boot gives the machine its boot volume group;
// a firmlink without the grammar of a machine path and a Filesystem path is
// ignored.
func NewMachine(filesystems []MachineFilesystem) Machine {
	windows := TakesWindowsPaths(filesystems, func(filesystem MachineFilesystem) bool { return filesystem.Windows })
	machine := Machine{filesystems: filesystems, boot: -1, windows: windows}
	for index, filesystem := range filesystems {
		if !filesystem.Boot || !validMachineBytes(filesystem.Root) {
			continue
		}
		machine.boot = index
		machine.data = filesystem.Root
		for _, firmlink := range filesystem.Firmlinks {
			if validMachineBytes(firmlink.MachinePath) && firmlink.MachinePath != "/" && firmlink.FilesystemPath != "" && ValidFilesystemBytes(firmlink.FilesystemPath) {
				machine.firmlinks = append(machine.firmlinks, firmlink)
			}
		}
		break
	}

	machine.places = make([]string, len(filesystems))
	for index, filesystem := range filesystems {
		if validMachineBytes(filesystem.Root) {
			machine.places[index] = machine.DataSpelling(filesystem.Root)
		}
	}

	return machine
}

// ScopePath validates an absolute path as the machine spells it, a Windows
// path when its Filesystems are at Windows paths, and returns its
// slash-separated spelling in a machine scope. A machine with no Filesystem
// takes either form.
func (machine Machine) ScopePath(value string) (string, bool) {
	return machineScopePath(value, machine.windows)
}

// HasBootVolumeGroup reports whether the machine has a boot volume group.
func (machine Machine) HasBootVolumeGroup() bool {
	return machine.boot >= 0
}

// DataSpelling writes an absolute path in its Data spelling: a path at or
// below a firmlink's machine path becomes, through the deepest such
// firmlink, the boot Filesystem's locator joined with the firmlink's
// Filesystem path and the rest; any other path is returned unchanged. A
// path of a Windows machine is written in the one case of its volume.
func (machine Machine) DataSpelling(path string) string {
	if machine.windows {
		return windowsTree(path)
	}

	found := -1
	rest := ""
	for index, firmlink := range machine.firmlinks {
		relative, ok := MachineRelative(firmlink.MachinePath, path)
		if !ok {
			continue
		}
		if found < 0 || len(firmlink.MachinePath) > len(machine.firmlinks[found].MachinePath) {
			found = index
			rest = relative
		}
	}
	if found < 0 {
		return path
	}

	return joinMachine(joinMachine(machine.data, machine.firmlinks[found].FilesystemPath), rest)
}

// MachineSpelling writes a Data spelling back as the machine shows it:
// through the deepest firmlink whose Data spelling contains it, or "/" for
// the boot Filesystem's root. It reports false for a path with no machine
// spelling.
func (machine Machine) MachineSpelling(dataPath string) (string, bool) {
	if machine.boot < 0 {
		return "", false
	}
	if dataPath == machine.data {
		return "/", true
	}

	found := -1
	rest := ""
	foundLength := 0
	for index, firmlink := range machine.firmlinks {
		target := joinMachine(machine.data, firmlink.FilesystemPath)
		relative, ok := MachineRelative(target, dataPath)
		if !ok {
			continue
		}
		if found < 0 || len(target) > foundLength {
			found = index
			rest = relative
			foundLength = len(target)
		}
	}
	if found < 0 {
		return "", false
	}

	return joinMachine(machine.firmlinks[found].MachinePath, rest), true
}

// Place is the Data spelling of the Filesystem's registration locator, or
// "" when it has none.
func (machine Machine) Place(index int) string {
	return machine.places[index]
}

// Resolve returns the row an absolute path on the machine names: the index
// of the Filesystem whose registration locator, in its Data spelling, is the
// deepest that contains the path in its Data spelling, and the rest of the
// path. On a machine with a boot volume group, "/" is the boot Filesystem's
// root. Two Filesystems at one place name no row, since the record never
// holds them.
func (machine Machine) Resolve(path string) (int, string, bool) {
	if machine.boot >= 0 && path == "/" {
		return machine.boot, "", true
	}
	spelled := machine.DataSpelling(path)

	found := -1
	relative := ""
	tied := false
	for index, place := range machine.places {
		if place == "" {
			continue
		}
		rest, ok := MachineRelative(place, spelled)
		if !ok {
			continue
		}
		switch {
		case found < 0 || len(place) > len(machine.places[found]):
			found = index
			relative = rest
			tied = false
		case len(place) == len(machine.places[found]):
			tied = true
		}
	}
	if found < 0 || tied {
		return 0, "", false
	}

	return found, relative, true
}

// RowDataSpelling is the Data spelling of a row: its Filesystem's
// registration locator joined with its path, the whole path then written in
// its Data spelling. It reports false for a Filesystem without a locator.
func (machine Machine) RowDataSpelling(index int, relative string) (string, bool) {
	root := machine.filesystems[index].Root
	if !validMachineBytes(root) {
		return "", false
	}

	return machine.DataSpelling(joinMachine(root, relative)), true
}

// Spellings lists a row's spellings in the order they are printed: its
// machine spelling, when it has one, then its Data spelling. A printer
// keeps only one that Resolve takes back to the same row.
func (machine Machine) Spellings(index int, relative string) []string {
	data, ok := machine.RowDataSpelling(index, relative)
	if !ok {
		return nil
	}
	if index == machine.boot && relative == "" {
		return []string{"/", data}
	}
	if shown, ok := machine.MachineSpelling(data); ok && shown != data {
		return []string{shown, data}
	}

	return []string{data}
}

// Scope returns, for each Filesystem a scope at path covers, the subtrees of
// its rows the scope holds: every row whose Data spelling lies at or below
// path in its Data spelling. "/" covers every Filesystem whole, whatever its
// locator. A Filesystem outside the scope is absent from the result.
func (machine Machine) Scope(path string) map[int][]Subtree {
	result := map[int][]Subtree{}
	if path == "/" {
		for index := range machine.filesystems {
			result[index] = []Subtree{{}}
		}
		return result
	}

	spelled := machine.DataSpelling(path)
	for index, filesystem := range machine.filesystems {
		if !validMachineBytes(filesystem.Root) {
			continue
		}
		if subtrees := machine.scopeOf(filesystem.Root, spelled); len(subtrees) > 0 {
			result[index] = subtrees
		}
	}

	return result
}

// scopeOf returns the subtrees of the Filesystem at root whose rows' Data
// spellings lie at or below spelled. Rows below a firmlink whose machine
// path lies inside the root are written through that firmlink, so they are
// a part of their own, excluded from the rest.
func (machine Machine) scopeOf(root, spelled string) []Subtree {
	inside := machine.firmlinksInside(root)
	if len(inside) == 0 {
		subtree, ok := within(machine.DataSpelling(root), spelled)
		if !ok {
			return nil
		}
		return []Subtree{{Path: subtree}}
	}

	var result []Subtree
	if plain, ok := plainPart(root, spelled, inside); ok {
		result = append(result, plain)
	}
	for _, firmlink := range inside {
		below, _ := MachineRelative(root, firmlink.MachinePath)
		target := joinMachine(machine.data, firmlink.FilesystemPath)
		if subtree, ok := within(target, spelled); ok {
			result = append(result, Subtree{Path: joinRelative(below, subtree)})
		}
	}

	return result
}

// plainPart returns the rows below root that no firmlink inside it writes,
// whose Data spelling is their own path, when any lies at or below spelled.
func plainPart(root, spelled string, inside []Firmlink) (Subtree, bool) {
	subtree, ok := within(root, spelled)
	if !ok {
		return Subtree{}, false
	}

	plain := Subtree{Path: subtree}
	for _, firmlink := range inside {
		below, _ := MachineRelative(root, firmlink.MachinePath)
		if relativeContains(below, subtree) {
			return Subtree{}, false
		}
		if relativeContains(subtree, below) {
			plain.Excluding = append(plain.Excluding, below)
		}
	}

	return plain, true
}

// firmlinksInside lists the outermost firmlinks whose machine paths lie
// strictly below root, when no firmlink contains root itself; rows at or
// below root are then written through them alone.
func (machine Machine) firmlinksInside(root string) []Firmlink {
	var inside []Firmlink
	for _, firmlink := range machine.firmlinks {
		if _, ok := MachineRelative(firmlink.MachinePath, root); ok {
			return nil
		}
		if _, ok := MachineRelative(root, firmlink.MachinePath); ok {
			inside = append(inside, firmlink)
		}
	}

	var outermost []Firmlink
	for _, firmlink := range inside {
		nested := false
		for _, other := range inside {
			if other.MachinePath == firmlink.MachinePath {
				continue
			}
			if _, ok := MachineRelative(other.MachinePath, firmlink.MachinePath); ok {
				nested = true
				break
			}
		}
		if !nested {
			outermost = append(outermost, firmlink)
		}
	}

	return outermost
}

// within returns the subtree of rows below base, an absolute Data spelling,
// whose Data spellings lie at or below spelled: the rest of spelled when
// base contains it, the whole when spelled contains base.
func within(base, spelled string) (string, bool) {
	if relative, ok := MachineRelative(base, spelled); ok {
		return relative, true
	}
	if _, ok := MachineRelative(spelled, base); ok {
		return "", true
	}

	return "", false
}

// relativeContains reports whether the relative Filesystem path base, ""
// for the root, contains path by components.
func relativeContains(base, path string) bool {
	return base == "" || path == base || strings.HasPrefix(path, base+"/")
}

// joinRelative joins two relative Filesystem paths.
func joinRelative(base, rest string) string {
	switch {
	case base == "":
		return rest
	case rest == "":
		return base
	default:
		return base + "/" + rest
	}
}
