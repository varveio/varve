// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/fileuri"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
	"github.com/varveio/varve/internal/swathrun"
	"github.com/varveio/varve/internal/usage"
)

// versionsRefusal is the attachment error of a versions or generations
// listing, whose keys repeat: varve reads current entries only.
const versionsRefusal = "This inventory contains versions or generations; varve supports current entries only. Import a listing of current entries only."

// errRefusedInventory reports a dataset varve does not accept as an
// inventory of a resource: a listing of another source, of part of it, or
// one that did not finish, or a dataset that is not the one a handle
// recorded. It is a refusal like the reader's own (see invalidInventory).
var errRefusedInventory = errors.New("Swath inventory refused")

// inventorySource is what an inventory of one Filesystem or Bucket must
// list, from the resource's identity and never from where the dataset is
// stored: the source kind and container (a Bucket's name) or root (a
// Filesystem's path) swath records in the manifest, and the one
// current-entry schema varve presents for that resource.
type inventorySource struct {
	kind      string
	container string
	root      string
	schema    reader.SchemaID
	resource  string
	// uri is a Bucket's or remote Filesystem's canonical URI; empty for a
	// local Filesystem and for a provider this binary does not know.
	uri string
	// namespaced is true when a Bucket's or remote Filesystem's container
	// name is unique only within the URI namespace, so its listing must
	// name that URI.
	namespaced bool
	// exactURI is true for import-only external filesystems, whose manifest
	// source.uri must be uri.
	exactURI bool
	// tree is true for remote and import-only Filesystems, whose uri is
	// canonical and is compared with an address in any spelling of it
	// (storage.CanonicalRemoteURI).
	tree bool
}

// listedURI is a manifest's source.uri as it is compared with uri.
func (source inventorySource) listedURI(uri string) string {
	if source.tree {
		return storage.CanonicalRemoteURI(uri)
	}
	return uri
}

// sameContainer reports whether a manifest's source.container is this
// source's: a remote Filesystem's is the host of its address.
func (source inventorySource) sameContainer(container string) bool {
	if source.tree && source.container != "" {
		scheme, _, _ := strings.Cut(source.uri, "://")
		return storage.CanonicalRemoteURI(scheme+"://"+container) == source.uri
	}
	return container == source.container
}

// bucketInventorySource is a Bucket's, as its protocol describes the listings
// swath writes of it. One of a provider this binary does not know has no
// schema, so no listing is its.
func bucketInventorySource(provider storage.BucketProvider, namespace, name string) inventorySource {
	source := inventorySource{kind: string(provider), container: name, resource: "Bucket"}
	if protocol, known := storage.ProtocolOf(provider); known {
		source.kind, source.schema = protocol.SourceKind, protocol.Schema
		source.uri = storage.BucketURI(storage.BucketRecord{Provider: provider, Namespace: namespace, Name: name})
		source.namespaced = protocol.NamespaceInAddress()
	}
	return source
}

// recordInventorySource is the inventory source of a stored Bucket.
func recordInventorySource(bucket storage.BucketRecord) inventorySource {
	return bucketInventorySource(bucket.Provider, bucket.Namespace, bucket.Name)
}

// filesystemInventorySource is of the tree at locator, a Filesystem's current
// file: locator. With own that is one of the record's own machine. The root is
// compared lexically; nothing is resolved or mapped.
func filesystemInventorySource(locator string, own bool) (inventorySource, error) {
	path, ok := storagepath.LocatorNativePath(locator, own)
	if !ok {
		return inventorySource{}, errors.New("inventory source: invalid filesystem locator")
	}
	return inventorySource{kind: "local", root: path, schema: reader.LocalV1, resource: "Filesystem"}, nil
}

// FilesystemRoot is the root of a Filesystem of the record's own machine, by
// its current file: locator, compared lexically, as
// filesystemInventorySource reads it; an invalid locator is an error.
func FilesystemRoot(locator string) (string, error) {
	source, err := filesystemInventorySource(locator, true)
	return source.root, err
}

// remoteFilesystemInventorySource is the inventory source of a remote or
// imported Filesystem binding.
func remoteFilesystemInventorySource(remote storage.RemoteFilesystemBinding) (inventorySource, error) {
	protocol, ok := storage.TreeProtocolNamed(remote.Protocol)
	if !ok {
		return inventorySource{}, fmt.Errorf("inventory source: unknown remote filesystem protocol %q", remote.Protocol)
	}
	if remote.Protocol == storage.ExternalFilesystemProtocolName {
		return inventorySource{
			kind:     protocol.SourceKind,
			schema:   protocol.Schema,
			resource: "Filesystem",
			uri:      remote.URI,
			exactURI: true,
			tree:     true,
		}, nil
	}
	container := strings.TrimPrefix(remote.URI, protocol.Scheme+"://")
	return inventorySource{
		kind:       protocol.SourceKind,
		container:  container,
		schema:     protocol.Schema,
		resource:   "Filesystem",
		uri:        remote.URI,
		namespaced: true,
		tree:       true,
	}, nil
}

// filesystemRecordInventorySource is the inventory source of a stored
// Filesystem, local or remote.
func filesystemRecordInventorySource(filesystem storage.FilesystemRecord) (inventorySource, error) {
	if filesystem.Remote != nil {
		return remoteFilesystemInventorySource(*filesystem.Remote)
	}
	return filesystemInventorySource(filesystem.CurrentLocator, filesystem.OnRecordMachine)
}

// bindingInventorySource is the inventory source of an allocated or
// attachment binding.
func bindingInventorySource(binding storage.RefreshBinding) (inventorySource, error) {
	if remote, ok := binding.RemoteFilesystem(); ok {
		return remoteFilesystemInventorySource(remote)
	}
	if locator, ok := binding.FilesystemLocator(); ok {
		return filesystemInventorySource(locator, binding.OnThisMachine())
	}
	bucket, ok := binding.Bucket()
	if !ok {
		return inventorySource{}, errors.New("inventory source: invalid binding")
	}
	return bucketInventorySource(bucket.Provider, bucket.Namespace, bucket.Name), nil
}

// checkSchema refuses, before admission reads any part, a dataset whose
// schema is not the one this resource presents: versions or generations
// with versionsRefusal, and any other schema naming it and the one expected.
// A schema id swath does not write is the reader's refusal at open.
func (source inventorySource) checkSchema(schema reader.SchemaID) error {
	switch {
	case schema == source.schema:
		return nil
	case listsVersions(schema):
		return apierr.New(apierr.CodeInvalidRequest, versionsRefusal, map[string]any{"schema": string(schema), "reasons": []string{versionsRefusal}})
	}
	return apierr.New(apierr.CodeInvalidRequest, "Swath inventory is invalid", map[string]any{"reasons": []string{
		fmt.Sprintf("schema %s is not a %s inventory of this kind; expected %s", schema, source.resource, source.schema),
	}})
}

// listsVersions reports whether schema lists versions of objects, whose keys
// repeat.
func listsVersions(schema reader.SchemaID) bool {
	return schema == reader.S3VersionsV1 || schema == reader.GCSGenerationsV1 || schema == reader.AzureVersionsV1
}

// acceptWhole accepts metadata as a complete listing of the whole of this
// source, published at a recorded time. Bucket refresh treats a key the
// inventory lacks as absent, so a listing of a prefix, one that stopped
// early, could not read some entries or was filtered is refused: it would
// publish false absence. Every member must be present; a missing one is
// refused, never read as false or zero. Exclusions (what a listing leaves
// out by design, such as its own output directory) and a Filesystem listing
// that stopped at mount points (acceptsFilters) refuse nothing. A Filesystem
// listing that reached the end of its scope but could not read some entries
// (coverage.complete false only for them) is admitted too: it is browsed and
// summarized, and a refresh from it truncates every directory it measures,
// so the gap publishes no absence and no complete total, and every page and
// usage report reports it (unreadEntries).
func (source inventorySource) acceptWhole(metadata reader.Metadata) error {
	if !metadata.Swath {
		return refuseInventory("the manifest has no extensions.swath")
	}
	if err := source.acceptSource(metadata); err != nil {
		return err
	}

	var scope reader.Scope
	if metadata.Scope != nil {
		scope = *metadata.Scope
	}
	switch {
	case scope.Kind == nil:
		return missingMember("scope.kind")
	case *scope.Kind != "whole":
		return refuseInventory("scope.kind %q: the listing covers part of the source", *scope.Kind)
	case scope.Prefix != nil && *scope.Prefix != "":
		return refuseInventory("scope.kind %q with scope.prefix %q", *scope.Kind, *scope.Prefix)
	}
	return source.acceptCoverage(metadata)
}

// acceptRecordedScope checks the original coordinates and admission evidence
// from the pinned manifest against the scope in the inventory record.
func (source inventorySource) acceptRecordedScope(metadata reader.Metadata, prefix string) error {
	if prefix == "" {
		return source.acceptWhole(metadata)
	}
	if !metadata.Swath {
		return refuseInventory("the manifest has no extensions.swath")
	}

	if source.kind == "local" {
		scope := source.filesystemScope(metadata)
		// Admission verified placement against the disk. Reopening uses the
		// pinned manifest, whose spelling may differ from the stored path.
		if !strings.EqualFold(scope.prefix, prefix) || scope.folderRelative && !wholeScope(metadata.Scope) ||
			!stopsAtMounts(metadata) {
			return refuseInventory("the manifest does not describe the recorded folder")
		}
	} else if storage.IsTreeSchema(source.schema) {
		if err := source.acceptSource(metadata); err != nil {
			return err
		}
		if source.remoteTreeScope(metadata) != prefix {
			return refuseInventory("the manifest does not describe the recorded folder")
		}
	} else {
		if err := source.acceptSource(metadata); err != nil {
			return err
		}
		if source.bucketScope(metadata) != prefix {
			return refuseInventory("the manifest does not describe the recorded key prefix")
		}
	}
	return source.acceptCoverage(metadata)
}

// incompleteCoverage refuses, as storage.ErrListingIncomplete, a listing whose
// manifest says that it ended before it covered its scope: it did not reach the
// end, or is not complete with no unread entry to account for that. What the
// manifest does not say is no such refusal.
func incompleteCoverage(metadata reader.Metadata) error {
	coverage := metadata.Coverage
	switch {
	case coverage == nil:
		return nil
	case coverage.StopReason != nil && *coverage.StopReason != "end_of_scope":
		return refuseInventory("%w: coverage.stop_reason %q", storage.ErrListingIncomplete, *coverage.StopReason)
	case coverage.Complete != nil && !*coverage.Complete && coverage.Unreadable != nil && *coverage.Unreadable == 0:
		return refuseInventory("%w: coverage.complete false", storage.ErrListingIncomplete)
	}
	return nil
}

// acceptCoverage checks the evidence of completeness and publication time
// independently of the listing's coordinates.
func (source inventorySource) acceptCoverage(metadata reader.Metadata) error {
	var coverage reader.Coverage
	if metadata.Coverage != nil {
		coverage = *metadata.Coverage
	}
	switch {
	case coverage.Complete == nil:
		return missingMember("coverage.complete")
	case coverage.StopReason == nil:
		return missingMember("coverage.stop_reason")
	case incompleteCoverage(metadata) != nil:
		return incompleteCoverage(metadata)
	case coverage.Unreadable == nil:
		return missingMember("coverage.unreadable")
	case *coverage.Unreadable < 0:
		return refuseInventory("coverage.unreadable %d is not a count", *coverage.Unreadable)
	case unreadEntries(metadata) != 0 && source.kind != "local" && !storage.IsTreeSchema(source.schema):
		// A partial refreshed range counts too: Varve reads a Bucket's
		// listing as one that could read every key.
		return refuseInventory("%w: coverage.unreadable: %d entries could not be read", storage.ErrListingUnreadEntries, unreadEntries(metadata))
	case coverage.Filters == nil:
		return missingMember("coverage.filters")
	case !source.acceptsFilters(coverage.Filters):
		return refuseInventory("coverage.filters: filtered by %q", filterNames(coverage.Filters))
	case metadata.PublishedAt == nil:
		return missingMember("published_at")
	case !swathrun.RecordableTime(*metadata.PublishedAt):
		return refuseInventory("published_at is outside the years 1 to 9999")
	}
	return nil
}

// remoteTreeScope returns the Filesystem folder path (without trailing slash)
// when the manifest of a remote tree Filesystem declares a prefix scope and
// its recorded address agrees.
func (source inventorySource) remoteTreeScope(metadata reader.Metadata) string {
	prefix := strings.TrimSuffix(string(scopeKey(metadata)), "/")
	if prefix == "" {
		return ""
	}
	if metadata.Source == nil || metadata.Source.URI == nil {
		return prefix
	}
	uri, base := source.listedURI(*metadata.Source.URI), source.uri
	if source.exactURI {
		if uri == base {
			return prefix
		}
		return ""
	}
	if base != "" && (uri == base || uri == base+"/"+prefix) {
		return prefix
	}
	return ""
}

// bucketScope returns the literal key prefix when the manifest declares one
// and its recorded address agrees.
func (source inventorySource) bucketScope(metadata reader.Metadata) string {
	prefix := string(scopeKey(metadata))
	if !strings.HasSuffix(prefix, "/") {
		return ""
	}
	if metadata.Source.URI == nil {
		return prefix
	}

	uri, base := *metadata.Source.URI, source.uri
	if base != "" && (uri == base || uri == base+"/" || uri == base+"/"+prefix) {
		return prefix
	}
	return ""
}

// spaceFutureAllowance is how far after the server's clock a listing's
// measurement of its filesystem's space may say it was taken, as its own times
// may be.
const spaceFutureAllowance = 5 * time.Minute

// filesystemSpace is the space of the filesystem holding a Filesystem
// listing's root, as the listing recorded it, or nil when it recorded no
// complete, plausible measurement: one taken more than
// spaceFutureAllowance after now is not. Free space can exceed the total
// where the total is a quota (MeasuredSpace), so it is not compared.
func filesystemSpace(metadata reader.Metadata, now time.Time) *usage.FilesystemSpace {
	space := metadata.Filesystem
	if space == nil || space.TotalBytes == nil || space.FreeBytes == nil || space.AvailableBytes == nil || space.MeasuredAt == nil {
		return nil
	}
	measured := storage.Instant(*space.MeasuredAt)
	if *space.TotalBytes <= 0 || *space.FreeBytes < 0 || *space.AvailableBytes < 0 || !swathrun.RecordableTime(measured) {
		return nil
	}
	if space.MeasuredAt.After(now.Add(spaceFutureAllowance)) {
		return nil
	}

	return &usage.FilesystemSpace{
		TotalBytes:     *space.TotalBytes,
		FreeBytes:      *space.FreeBytes,
		AvailableBytes: *space.AvailableBytes,
		MeasuredAt:     measured,
	}
}

// acceptsFilters reports whether a listing filtered by filters still lists
// what varve's own refresh of this source would. A Filesystem accepts
// one_file_system: like varve's walk it keeps a mount point's row and does
// not descend into another device. Any other filter leaves out entries
// refresh would count.
func (source inventorySource) acceptsFilters(filters []reader.Filter) bool {
	for _, filter := range filters {
		if source.kind != "local" || !isOneFileSystem(filter) {
			return false
		}
	}
	return true
}

// isOneFileSystem reports whether filter is the one that keeps a local
// listing to its root's filesystem, which takes no value.
func isOneFileSystem(filter reader.Filter) bool {
	return filter.Filter == "one_file_system" && filter.Value == nil
}

// filterNames is each filter as name=value, or its name alone.
func filterNames(filters []reader.Filter) []string {
	names := make([]string, len(filters))
	for i, filter := range filters {
		names[i] = filter.String()
	}
	return names
}

// acceptSource checks that the manifest's source is this one: a bucket by
// its kind and name, one whose name is unique only within a namespace also by
// its source.uri, which one '/' may end and which goes on with the prefix of a
// listing of part of the bucket (bucketScope checks it), and a Filesystem by
// its kind and root (sameRoot).
func (source inventorySource) acceptSource(metadata reader.Metadata) error {
	var info reader.SourceInfo
	if metadata.Source != nil {
		info = *metadata.Source
	}
	var uri string
	if info.URI != nil {
		uri = source.listedURI(*info.URI)
	}
	switch {
	case info.Kind == nil:
		return missingMember("source.kind")
	case *info.Kind != source.kind:
		return refuseInventory("source.kind %q, not %q", *info.Kind, source.kind)
	case info.Container == nil && source.container != "":
		return missingMember("source.container")
	case info.Container != nil && !source.sameContainer(*info.Container):
		return refuseInventory("source.container %q, not %q", *info.Container, source.container)
	case source.root == "" && !source.namespaced && !source.exactURI:
		return nil
	case info.URI == nil || *info.URI == "":
		return missingMember("source.uri")
	case source.exactURI && uri != source.uri:
		return refuseInventory("source.uri %q, not %q", *info.URI, source.uri)
	case source.namespaced && strings.TrimSuffix(uri, "/") != source.uri &&
		(wholeScope(metadata.Scope) || !strings.HasPrefix(uri, source.uri+"/")):
		return refuseInventory("source.uri %q, not %q", *info.URI, source.uri)
	case source.root != "" && !sameRoot(source.root, *info.URI):
		return refuseInventory("source.uri %q, not %q", *info.URI, source.root)
	}
	return nil
}

// sameRoot reports whether a listing's root is the Filesystem at root, both as
// the Filesystem's machine spells paths. A Windows drive, server and share are
// compared without case. One trailing separator on either is ignored.
func sameRoot(root, listed string) bool {
	if fileuri.HasWindowsVolume(root) {
		inside, ok := storagepath.WindowsRelative(root, listed)
		return ok && inside == ""
	}
	return strings.TrimSuffix(root, "/") == strings.TrimSuffix(listed, "/")
}

func refuseInventory(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errRefusedInventory}, args...)...)
}

func missingMember(member string) error {
	return refuseInventory("%s absent", member)
}
