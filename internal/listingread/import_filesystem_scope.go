// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	swathlocal "github.com/varveio/swath/source/local"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathsource"
)

// filesystemImportScope distinguishes a folder-relative listing from a
// Filesystem-relative prefix. ofStorage also holds for an invalid scope
// declared at the Filesystem's root. notOneFilesystem holds when the
// listing's folder is refused only because the listing was not kept to
// one filesystem: one that was would be admitted.
type filesystemImportScope struct {
	prefix           string
	rootAlias        string
	folderRelative   bool
	ofStorage        bool
	notOneFilesystem bool
}

func (source inventorySource) filesystemScope(metadata reader.Metadata) filesystemImportScope {
	if metadata.SchemaID != source.schema || metadata.Source == nil ||
		metadata.Source.Kind == nil || *metadata.Source.Kind != source.kind ||
		metadata.Source.URI == nil ||
		metadata.Source.Container != nil && *metadata.Source.Container != "" {
		return filesystemImportScope{}
	}

	root := *metadata.Source.URI
	if source.acceptSource(metadata.Source) == nil {
		return filesystemPrefixScope(metadata, "")
	}

	if !filepath.IsAbs(root) || !filepath.IsAbs(source.root) || filepath.Clean(root) != trimSeparator(root) {
		return filesystemImportScope{}
	}
	cleanRoot := filepath.Clean(source.root)
	for ancestor := root; ; ancestor = filepath.Dir(ancestor) {
		if strings.EqualFold(ancestor, cleanRoot) {
			var alias string
			if ancestor != cleanRoot {
				alias = ancestor
			}
			if ancestor == root {
				return filesystemPrefixScope(metadata, alias)
			}

			relative, err := filepath.Rel(ancestor, root)
			prefix := filepath.ToSlash(relative)
			if err == nil && validImportFolder(prefix) {
				return filesystemImportScope{prefix: prefix, rootAlias: alias, folderRelative: true}
			}
			break
		}
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
	return filesystemImportScope{}
}

func filesystemPrefixScope(metadata reader.Metadata, rootAlias string) filesystemImportScope {
	prefix, ok := strings.CutSuffix(string(scopeKey(metadata)), "/")
	if !ok || !validImportFolder(prefix) {
		prefix = ""
	}
	return filesystemImportScope{prefix: prefix, rootAlias: rootAlias, ofStorage: true}
}

// sameImportRoot proves an alternate spelling before it can be used to
// place a folder. A case-folded comparison alone cannot establish identity.
func sameImportRoot(ctx context.Context, root, alias string) bool {
	folder, err := localfs.OpenSearchDirectory(ctx, root)
	if err != nil {
		return false
	}
	defer folder.Close()

	alternate, err := localfs.OpenSearchDirectory(ctx, alias)
	if err != nil {
		return false
	}
	defer alternate.Close()

	info, err := folder.Stat()
	other, otherErr := alternate.Stat()
	return err == nil && otherErr == nil && os.SameFile(info, other)
}

func validImportFolder(prefix string) bool {
	return prefix != "" && utf8.ValidString(prefix) && storagepath.ValidFilesystemBytes(prefix)
}

// placeImportFolder obtains the disk spelling and verifies that every
// component is a directory on the root's device through held descriptors.
func placeImportFolder(ctx context.Context, root, prefix string) (string, *uint64, *storage.VolumeID) {
	locator := fileuri.FromPath(root)
	canonical, err := (localfs.Inspector{}).LookAtPath(ctx, locator, prefix)
	if err != nil {
		return "", nil, nil
	}

	current, err := localfs.OpenSearchDirectory(ctx, root)
	if err != nil {
		return "", nil, nil
	}
	defer func() { _ = current.Close() }()
	device, known := openedDirectoryDevice(current)
	if !known {
		return "", nil, nil
	}

	var probe swathlocal.VolumeProbe
	volumeID, err := probe.ReadVolumeID(ctx, current)
	if err != nil {
		return "", nil, nil
	}

	for _, component := range strings.Split(canonical, "/") {
		next, err := localfs.OpenMemberDirectory(ctx, current, component)
		if err != nil {
			return "", nil, nil
		}
		_ = current.Close()
		current = next

		if childDevice, known := openedDirectoryDevice(current); !known || childDevice != device {
			return "", nil, nil
		}
		if volumeID != nil {
			childID, err := probe.ReadVolumeID(ctx, current)
			if err != nil || storage.DifferentVolumeID(volumeID, childID) {
				return "", nil, nil
			}
		}
	}

	return canonical, &device, volumeID
}

// importScopeDevices checks the actual row devices. The one-filesystem
// filter alone still permits a mount point's row on the other device.
func importScopeDevices(ctx context.Context, dataset *reader.Dataset, prefix []byte, device uint64) (matched, other bool, err error) {
	inventory, err := swathsource.OpenInventory(dataset)
	if err != nil {
		return false, false, err
	}
	_, err = inventory.Walk(ctx, listing.WalkRequest{Prefix: prefix}, func(batch listing.WalkBatch) error {
		for _, entry := range batch.Entries {
			if entry.Device == nil {
				continue
			}
			if *entry.Device == device {
				matched = true
			} else {
				other = true
			}
		}
		return nil
	})
	return matched, other, err
}

func admitFilesystemImportScope(ctx context.Context, dataset *reader.Dataset, source inventorySource, here bool) (filesystemImportScope, error) {
	metadata := dataset.Metadata()
	scope := source.filesystemScope(metadata)
	if scope.rootAlias != "" && (!here || !sameImportRoot(ctx, source.root, scope.rootAlias)) {
		return filesystemImportScope{}, ctx.Err()
	}
	if scope.prefix == "" || !here {
		scope.prefix = ""
		return scope, nil
	}
	prefix, device, _ := placeImportFolder(ctx, source.root, scope.prefix)
	scope.prefix = ""
	if err := ctx.Err(); err != nil {
		return scope, err
	}
	if device == nil {
		return scope, nil
	}

	matched, other, err := importScopeDevices(ctx, dataset, scopeKey(metadata), *device)
	if err != nil {
		return scope, err
	}
	if scope.folderRelative {
		scope.ofStorage = matched
	}
	if !scope.ofStorage || other ||
		scope.folderRelative && !wholeScope(metadata.Scope) || source.acceptCoverage(metadata) != nil {
		return scope, nil
	}
	if !stopsAtMounts(metadata) {
		scope.notOneFilesystem = true
		return scope, nil
	}
	scope.prefix = prefix
	return scope, nil
}

// manifestPrefix is the key at the scope in the listing's own coordinates.
func (scope filesystemImportScope) manifestPrefix() string {
	if scope.folderRelative {
		return ""
	}
	return scope.prefix
}

// importManifestPath translates a storage path at or below the scope.
// A caller must check scope before asking a listing to read the result.
func importManifestPath(recorded, manifest, path string) string {
	if recorded == manifest {
		return path
	}
	relative := relativeInventoryPath(recorded, path)
	if manifest == "" {
		return relative
	}
	if relative == "" {
		return manifest
	}
	return manifest + "/" + relative
}
