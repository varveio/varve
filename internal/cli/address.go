// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/fileuri"
)

// addressed is a path of storage with what prints it: for a Filesystem that
// has no slug, its machine (rooted) and the record's Filesystems, read once
// a session. Where they cannot be read, a path other than the root is
// printed after the Filesystem's ID.
func (s *session) addressed(ctx context.Context, storage apiv1.Storage, path string) resolved {
	r := s.rooted(ctx, storage)
	r.path = path
	if r.machine == nil {
		return r
	}
	if filesystems, err := s.recordFilesystems(ctx); err == nil {
		r.filesystems = filesystems
	}

	return r
}

// rooted is storage with what prints its root and its label: for a
// Filesystem that has no slug, its machine; nil where it cannot be read.
func (s *session) rooted(ctx context.Context, storage apiv1.Storage) resolved {
	r := resolved{storage: storage}
	filesystem := readStorageSettings(storage).filesystem
	if storage.Slug != nil || filesystem == nil {
		return r
	}
	if machine, err := s.getMachine(ctx, filesystem.MachineID); err == nil {
		r.machine = machine
	}

	return r
}

// storageAt is the storage with ID id as addressed prints its paths: the
// target's when it is that storage, and when it cannot be read a storage
// known by that ID alone, whose paths are printed after it.
func (s *session) storageAt(ctx context.Context, id string) resolved {
	if s.target != nil && s.target.storage.ID == id {
		return *s.target
	}
	storage, err := s.getStorage(ctx, id)
	if err != nil {
		return resolved{storage: apiv1.Storage{ID: id}}
	}

	return s.addressed(ctx, *storage, "")
}

// storageLabel is the label of the storage with ID id (resolved.label),
// the ID itself when the storage cannot be read.
func (s *session) storageLabel(ctx context.Context, id string) string {
	if s.target != nil && s.target.storage.ID == id {
		return s.target.label()
	}
	storage, err := s.getStorage(ctx, id)
	if err != nil {
		return id
	}

	return s.rooted(ctx, *storage).label()
}

// detailsLabel is the label of the storage a failure's details name: their
// slug, or the label of their storage_id when the slug is null.
func (s *session) detailsLabel(ctx context.Context, details failureDetails) string {
	if slug := details.text("slug"); slug != "" {
		return slug
	}

	return s.storageLabel(ctx, details.text("storage_id"))
}

// rowAddress is the address of a path in the storage with ID id.
func (s *session) rowAddress(ctx context.Context, id, path string) string {
	return s.storageAt(ctx, id).at(path)
}

// storageName is what a STORAGE operand that parseOperand returned sends:
// a slug or an ID as it is, and for the address of a Filesystem's root,
// machine:/path, that Filesystem's ID, placed as a TARGET's machine path
// is. A path that places below a Filesystem's root is refused, and one
// that places in none is STORAGE_NOT_FOUND.
func (s *session) storageName(ctx context.Context, operand string) (string, error) {
	head, rest, ok := strings.Cut(operand, ":")
	if !ok {
		return operand, nil
	}

	machine, err := s.getMachine(ctx, head)
	if isCode(err, apierr.CodeMachineNotFound) {
		return "", noSuchHead(head)
	}
	if err != nil {
		return "", err
	}
	filesystems, err := s.recordFilesystems(ctx)
	if err != nil {
		return "", err
	}

	best := bestPlacement(placementsAmong(filesystems, location{machine: machine, machinePath: cleanMachinePath(rest)}))
	if best == nil {
		return "", s.notInFilesystem(ctx, operand, false)
	}
	if !best.top || best.path != "" {
		root := s.rooted(ctx, *best.storage).label()
		return "", newFailure(apierr.CodeInvalidRequest, map[string]any{"storage": operand},
			displayWord(operand)+" is inside the Filesystem "+root+", not its root",
			step{"to name the Filesystem", root})
	}

	return best.storage.ID, nil
}

// recordFilesystems are the record's Filesystems, read once a session.
func (s *session) recordFilesystems(ctx context.Context) ([]apiv1.Storage, error) {
	if s.filesystems != nil {
		return *s.filesystems, nil
	}

	filesystems, err := s.listStorage(ctx, apiv1.StorageKindFilesystem)
	if err != nil {
		return nil, err
	}
	s.filesystems = &filesystems

	return filesystems, nil
}

// machineSpelling is the address of path, in a Filesystem that has no slug,
// as its machine's path: through a firmlink of its boot volume group, and
// otherwise under its mount, whichever places back as itself first
// (api/v1/spec/cli/targets-display.md#print-a-path-in-text). The root is
// its mount, which always places back to it. False when no spelling does,
// for a path a disk mounted inside the Filesystem hides, and when the
// machine was not read.
func (r resolved) machineSpelling(path string) (string, bool) {
	settings := readStorageSettings(r.storage).filesystem
	if settings == nil || r.machine == nil {
		return "", false
	}
	if path == "" {
		return address(r.machine.Slug, settings.Path), true
	}

	var spellings []string
	if group := settings.BootVolumeGroup; group != nil {
		for _, link := range group.Firmlinks {
			if rest, ok := underFilesystemPath(link.FilesystemPath, path); ok {
				spellings = append(spellings, joinMachinePath(link.MachinePath, rest))
			}
		}
	}
	spellings = append(spellings, joinMachinePath(settings.Path, path))

	for _, spelling := range spellings {
		at := location{machine: r.machine, machinePath: cleanMachinePath(spelling)}
		best := bestPlacement(placementsAmong(r.filesystems, at))
		if best != nil && best.storage.ID == r.storage.ID && best.path == path {
			return address(r.machine.Slug, spelling), true
		}
	}

	return "", false
}

// underFilesystemPath reports whether path, in a Filesystem, is at or
// under base, and what follows it.
func underFilesystemPath(base, path string) (string, bool) {
	if path == base {
		return "", true
	}

	return strings.CutPrefix(path, base+"/")
}

// joinMachinePath is the machine's path of rest, a path in the Filesystem
// mounted at mount, spelled as that machine spells paths: with \ on a
// Windows machine, whose mount has a drive or a share.
func joinMachinePath(mount, rest string) string {
	if fileuri.HasWindowsVolume(mount) {
		return strings.TrimRight(mount, `\/`) + `\` + fileuri.BackslashPath(rest)
	}

	return strings.TrimSuffix(mount, "/") + "/" + rest
}

// slugText is a storage's slug, "" for a Filesystem that has none.
func slugText(storage apiv1.Storage) string {
	if storage.Slug == nil {
		return ""
	}

	return *storage.Slug
}
