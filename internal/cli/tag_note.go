// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
)

// writeTagReceipt adds the mount-boundary note after the path receipt.
func (s *session) writeTagReceipt(ctx context.Context, at resolved, result apiv1.PathWriteResult, tags map[string]*string, noteServerCreds bool) error {
	if err := s.writePathReceipt(s.command.OutOrStdout(), at, result, "is unchanged", noteServerCreds); err != nil {
		return err
	}

	for _, value := range tags {
		if value != nil {
			s.noteFilesystemsBelow(ctx, at, result.Registration)
			break
		}
	}

	return nil
}

// noteFilesystemsBelow names the roots in which tags on this folder have no effect.
func (s *session) noteFilesystemsBelow(ctx context.Context, at resolved, folder *apiv1.Path) {
	filesystem := readStorageSettings(at.storage).filesystem
	if s.app.format != formatTable || filesystem == nil || folder == nil {
		return
	}

	filesystems, err := s.listStorage(ctx, apiv1.StorageKindFilesystem)
	if err != nil {
		return
	}

	folderPath := joinMachinePath(filesystem.Path, folder.Path)
	var below []apiv1.Storage
	for _, storage := range filesystems {
		mount := readStorageSettings(storage).filesystem
		if storage.ID == at.storage.ID || mount == nil || mount.MachineID != filesystem.MachineID {
			continue
		}
		if _, ok := placeUnder(folderPath, mount.Path); ok {
			below = append(below, storage)
		}
	}

	slices.SortStableFunc(below, func(left, right apiv1.Storage) int {
		return strings.Compare(readStorageSettings(left).filesystem.Path, readStorageSettings(right).filesystem.Path)
	})

	var roots []string
	for _, storage := range below {
		roots = append(roots, printableTarget(s.rooted(ctx, storage).at("")))
	}

	if len(roots) > 0 {
		s.app.note(s.command, "the tags of "+printableTarget(at.at(folder.Path))+
			" do not reach the Filesystems under it: "+strings.Join(roots, ", "))
	}
}
