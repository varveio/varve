// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
)

// refreshObserverResolver is the refresher's resolver: it binds live and
// Swath import observers and checks a listing against this machine's
// volumes (liveResolver), and binds the observers of an inventory and
// reads its publication (inventoryResolver).
type refreshObserverResolver struct {
	*liveResolver
	*inventoryResolver
}

// liveResolver binds live and Swath import refresh observers, and checks a
// Filesystem listing against the volume of its root on this machine.
type liveResolver struct {
	version     string
	filesystems *localfs.Source
	// inventories, which may be nil, holds the inventory in use that a
	// live read is written into (versionObserver).
	inventories *inventoryBrowser
	// limits bound what a live read written into the inventory in use
	// holds; nil is the default.
	limits *listingLimits
	// beforeWalk, when set, runs as such a read starts its walk
	// (resolverOptions).
	beforeWalk  func()
	volumeProbe interface {
		ReadVolumeID(context.Context, *os.File) (*storage.VolumeID, error)
	}
	// openLive opens a Bucket's live lister, without credentials when
	// anonymous.
	openLive func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error)
}

// inventoryResolver binds the refresh observers of an attached or a named
// inventory, and reads an inventory's publication.
type inventoryResolver struct {
	version string
	// limits bound what a read of a recorded inventory holds; nil is the
	// default.
	limits *listingLimits
	// inventories, which may be nil, serves attached runs.
	inventories *inventoryBrowser
}

// newRefreshObserverResolver binds live, Swath import, and attached-inventory
// refresh observers. inventories, which may be nil, serves attached runs.
func newRefreshObserverResolver(version string, inventories *inventoryBrowser, options resolverOptions) *refreshObserverResolver {
	return &refreshObserverResolver{
		liveResolver: &liveResolver{
			version:     version,
			filesystems: localfs.NewSource(version),
			inventories: inventories,
			limits:      options.limits,
			beforeWalk:  options.beforeWalk,
			openLive: func(ctx context.Context, bucket storage.BucketRecord, anonymous bool) (swathsource.Lister, error) {
				return swathsource.Open(ctx, swathsource.Request{Bucket: &bucket, Anonymous: anonymous})
			},
		},
		inventoryResolver: &inventoryResolver{version: version, inventories: inventories, limits: options.limits},
	}
}

// resolverOptions are what a composition sets on the resolver it builds.
type resolverOptions struct {
	// limits bound what the resolver's reads hold; nil is the default.
	limits *listingLimits

	// beforeWalk, when set, runs as a read of a Filesystem's folder that
	// is written into the inventory in use starts its walk, once every
	// lookup of the read has ended. A server sets none; a composition that
	// changes the tree at that moment sets one.
	beforeWalk func()
}

// Resolve binds a refresh observer using the matching typed storage
// identity. A Filesystem's can also write its read of a folder, and a
// Bucket's its read of a key prefix, into the storage's inventory in use
// (versionObserver).
func (resolver *liveResolver) Resolve(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	if ctx == nil {
		return nil, errors.New("refresh observer: nil context")
	}
	if resolver == nil || resolver.filesystems == nil || resolver.openLive == nil {
		return nil, errors.New("refresh observer: invalid resolver")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := binding.Validate(); err != nil {
		return nil, err
	}

	switch binding.Kind() {
	case storage.RefreshBindingFilesystem:
		if id.Type != extid.Filesystem {
			return nil, errors.New("refresh observer: storage ID does not match filesystem binding")
		}
		locator, ok := binding.FilesystemLocator()
		if !ok {
			return nil, errors.New("refresh observer: invalid filesystem binding")
		}

		bound, err := resolver.filesystems.Bind(locator)
		if err != nil {
			return nil, err
		}
		ranges := &filesystemRanges{BoundSource: bound, binding: binding, version: resolver.version}
		return &versionObserver{versionRanges: ranges, inventories: resolver.inventories, limits: resolver.limits, beforeWalk: resolver.beforeWalk, binding: binding}, nil
	case storage.RefreshBindingBucket:
		if id.Type != extid.Bucket {
			return nil, errors.New("refresh observer: storage ID does not match bucket binding")
		}
		configuration, ok := binding.Bucket()
		if !ok {
			return nil, errors.New("refresh observer: invalid bucket binding")
		}
		observer, err := resolver.bindBucket(ctx, id, configuration)
		if err != nil {
			return nil, err
		}
		return &versionObserver{versionRanges: &bucketRanges{bucketObserver: observer}, inventories: resolver.inventories, limits: resolver.limits, beforeWalk: resolver.beforeWalk, binding: binding}, nil
	default:
		return nil, errors.New("refresh observer: unsupported binding")
	}
}

// ResolveSwath binds a sorted local inventory to an existing Bucket without
// constructing a provider adapter and returns the run it opened. The import
// is observed from the run's summary, as a refresh from an attached
// inventory is, after a walk that checks every key.
func (resolver *liveResolver) ResolveSwath(ctx context.Context, id extid.StorageID, binding storage.RefreshBinding, request storage.SwathImport) (observation.MultiSource, storage.InventoryRun, error) {
	if ctx == nil || resolver == nil || resolver.version == "" || id.Type != extid.Bucket {
		return nil, storage.InventoryRun{}, errors.New("refresh observer: invalid Swath resolver")
	}
	if err := binding.Validate(); err != nil {
		return nil, storage.InventoryRun{}, err
	}
	if _, ok := binding.Bucket(); !ok {
		return nil, storage.InventoryRun{}, errors.New("refresh observer: Swath requires a Bucket binding")
	}
	source, err := bindingInventorySource(binding)
	if err != nil {
		return nil, storage.InventoryRun{}, err
	}
	listing, err := openSwathListing(ctx, request.Directory, source, resolver.limits.recordedReads())
	if err != nil {
		return nil, storage.InventoryRun{}, err
	}
	run := storage.InventoryRun{Location: request.Directory, PublishedAt: listing.published, ManifestSHA256: listing.manifest}

	inventory, err := swathsource.OpenInventory(listing.dataset)
	if err != nil {
		return nil, storage.InventoryRun{}, errors.Join(swathImportError(ctx, err), listing.Close())
	}
	observer := &inventoryObserver{inventory: inventory, checkKeys: true, publishedAt: listing.published, version: resolver.version, readError: swathImportError}
	return closableMultiSource{MultiSource: observer, close: listing.Close}, run, nil
}

// bindBucket opens a live lister of the Bucket for one refresh, in the
// binding's access mode; the observer closes it. A lister that does not
// open is UNAVAILABLE, or STORAGE_UNREACHABLE for credentials or a
// provider that refused (unloadableCredentials, bucketProviderFailure).
// An S3 directory bucket is STORAGE_NOT_LISTABLE before
// the provider is asked anything.
func (resolver *liveResolver) bindBucket(ctx context.Context, id extid.StorageID, configuration storage.BucketRefreshBinding) (*bucketObserver, error) {
	if storage.IsDirectoryBucket(configuration.Provider, configuration.Name) {
		return nil, directoryBucketRefusal(id, configuration.Provider, configuration.Name)
	}

	bucket := storage.BucketRecord{
		Provider:     configuration.Provider,
		Namespace:    configuration.StorageAccount,
		Name:         configuration.Name,
		Region:       configuration.Region,
		EndpointURL:  configuration.EndpointURL,
		UsePathStyle: configuration.UsePathStyle,
		AWSProfile:   configuration.AWSProfile,
	}
	lister, err := resolver.openLive(ctx, bucket, configuration.Anonymous)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, bucketProviderFailure(configuration.Provider, "configure", unloadableCredentials(configuration.Provider, err))
	}

	return &bucketObserver{lister: lister, version: resolver.version, provider: configuration.Provider, walkRefused: swathsource.WalkRefused(bucket)}, nil
}

type closableMultiSource struct {
	observation.MultiSource
	close func() error
}

func (source closableMultiSource) Close() error {
	if source.close == nil {
		return nil
	}

	if err := source.close(); err != nil {
		return fmt.Errorf("close bucket refresh source: %w", err)
	}

	return nil
}

var (
	_ storage.RefreshObserverResolver      = (*liveResolver)(nil)
	_ storage.SwathRefreshObserverResolver = (*liveResolver)(nil)
)
