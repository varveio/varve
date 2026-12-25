// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/usage"
)

// RefreshBindingKind identifies the concrete storage binding used for one
// observation.
type RefreshBindingKind uint8

const (
	// RefreshBindingFilesystem binds refresh to one configured Filesystem.
	RefreshBindingFilesystem RefreshBindingKind = iota + 1
	// RefreshBindingBucket binds refresh to one configured Bucket.
	RefreshBindingBucket
)

// BucketProvider identifies a supported provider configuration.
type BucketProvider string

const (
	// BucketProviderS3 identifies an S3-compatible provider binding.
	BucketProviderS3 BucketProvider = "s3"
	// BucketProviderGCS identifies a native Google Cloud Storage binding.
	BucketProviderGCS BucketProvider = "gcs"
	// BucketProviderAzure identifies an Azure Blob container.
	BucketProviderAzure BucketProvider = "azblob"
)

// BucketRefreshBinding contains the durable, non-secret values needed to bind
// a Bucket observer.
type BucketRefreshBinding struct {
	Provider     BucketProvider
	Name         string
	Region       *string
	EndpointURL  *string
	UsePathStyle *bool

	// AWSProfile is the AWS shared-configuration profile that reads an S3
	// Bucket: its own, else its cloud account's; nil for the ambient
	// credential chain. A GCS binding has none.
	AWSProfile *string

	// StorageAccount is the storage account an Azure container is named
	// within; empty for S3 and GCS.
	StorageAccount string

	// Anonymous reads the Bucket without any credential, whatever the
	// server's environment or profile holds: one read's access mode, or
	// every read's for a Bucket recorded as anonymous
	// (RefreshBinding.Anonymously).
	Anonymous bool
}

// Record is the Bucket the binding reads, as swathsource takes it, with the
// profile that reads it as its own. It leaves Anonymous out: the read or
// listing states its own access mode, which can differ from the Bucket's.
func (binding BucketRefreshBinding) Record() BucketRecord {
	return BucketRecord{
		Provider:     binding.Provider,
		Namespace:    binding.StorageAccount,
		Name:         binding.Name,
		Region:       binding.Region,
		EndpointURL:  binding.EndpointURL,
		UsePathStyle: binding.UsePathStyle,
		AWSProfile:   binding.AWSProfile,
	}
}

// RefreshBinding is one finite, validated observer binding. Its fields are
// private so repository adapters cannot accidentally construct mixed variants.
type RefreshBinding struct {
	kind              RefreshBindingKind
	filesystemLocator string
	bucket            BucketRefreshBinding

	// elsewhere marks a Filesystem recorded on another machine
	// (OnAnotherMachine): its locator names a listing's source, not a tree
	// on this server.
	elsewhere bool
}

// NewFilesystemRefreshBinding validates and constructs a Filesystem binding.
func NewFilesystemRefreshBinding(locator string) (RefreshBinding, error) {
	if locator == "" {
		return RefreshBinding{}, errors.New("refresh binding: filesystem locator is required")
	}

	return RefreshBinding{kind: RefreshBindingFilesystem, filesystemLocator: locator}, nil
}

// CheckListable refuses with ProviderNotListable a Bucket of a provider this
// binary does not know and, for a live read, which asks the provider, one
// that has a setting it does not know, which may change how the Bucket is
// to be read. A read of its inventory asks the provider nothing.
func (record BucketRecord) CheckListable(id extid.StorageID, live bool) error {
	if !record.Provider.Known() || record.UnreadSettings && live {
		return ProviderNotListable(id, record.Provider)
	}
	return nil
}

// RefreshBinding is the binding a refresh of the Bucket reads it by, once
// CheckListable has passed. Only an S3 Bucket is read with its region,
// endpoint, path style and AWS profile (ReadProfile); a GCS Bucket's region
// is its location, which prices it. One recorded anonymous is read without
// credentials.
func (record BucketRecord) RefreshBinding() (RefreshBinding, error) {
	bucket := BucketRefreshBinding{Provider: record.Provider, Name: record.Name, Anonymous: record.Anonymous}
	if protocol, _ := ProtocolOf(record.Provider); protocol.NamespaceInAddress {
		bucket.StorageAccount = record.Namespace
	}
	if record.Provider == BucketProviderS3 {
		bucket.Region, bucket.EndpointURL, bucket.UsePathStyle = record.Region, record.EndpointURL, record.UsePathStyle
		bucket.AWSProfile = record.ReadProfile()
	}
	return NewBucketRefreshBinding(bucket)
}

// NewBucketRefreshBinding validates and constructs a Bucket binding: a
// provider this binary knows, a name, the namespace of a protocol whose
// namespace is part of the address (BucketProtocol.NamespaceInAddress), an
// Azure storage account for Azure, and no other's, and for S3 alone a region, a path style, and optionally
// an endpoint and the effective profile (BucketRecord.ReadProfile).
func NewBucketRefreshBinding(bucket BucketRefreshBinding) (RefreshBinding, error) {
	protocol, known := ProtocolOf(bucket.Provider)
	s3Settings := bucket.Region != nil || bucket.EndpointURL != nil || bucket.UsePathStyle != nil || bucket.AWSProfile != nil
	switch {
	case !known:
		return RefreshBinding{}, errors.New("refresh binding: unsupported bucket provider")
	case bucket.Name == "":
		return RefreshBinding{}, errors.New("refresh binding: bucket name is required")
	case protocol.NamespaceInAddress != (bucket.StorageAccount != ""), bucket.Provider == BucketProviderAzure && !ValidAzureStorageAccount(bucket.StorageAccount):
		return RefreshBinding{}, errors.New("refresh binding: invalid storage account")
	case bucket.Provider != BucketProviderS3 && s3Settings:
		return RefreshBinding{}, errors.New("refresh binding: only an S3 binding has S3 settings")
	case bucket.Provider == BucketProviderS3 && (bucket.Region == nil || *bucket.Region == "" || bucket.UsePathStyle == nil || emptyString(bucket.EndpointURL) || emptyString(bucket.AWSProfile)):
		return RefreshBinding{}, errors.New("refresh binding: S3 binding needs a region and a path style, and no empty setting")
	}

	bucket.Region = cloneString(bucket.Region)
	bucket.EndpointURL = cloneString(bucket.EndpointURL)
	bucket.UsePathStyle = cloneBool(bucket.UsePathStyle)
	bucket.AWSProfile = cloneString(bucket.AWSProfile)

	return RefreshBinding{kind: RefreshBindingBucket, bucket: bucket}, nil
}

// emptyString reports whether an optional value is given and empty.
func emptyString(value *string) bool {
	return value != nil && *value == ""
}

// Validate rejects the zero value and any structurally invalid binding.
func (binding RefreshBinding) Validate() error {
	switch binding.kind {
	case RefreshBindingFilesystem:
		if binding.filesystemLocator == "" || binding.bucket.Provider != "" {
			return errors.New("refresh binding: invalid filesystem binding")
		}
	case RefreshBindingBucket:
		if binding.filesystemLocator != "" {
			return errors.New("refresh binding: invalid bucket binding")
		}
		_, err := NewBucketRefreshBinding(binding.bucket)
		return err
	default:
		return errors.New("refresh binding: unknown binding kind")
	}

	return nil
}

// Kind returns the binding discriminator.
func (binding RefreshBinding) Kind() RefreshBindingKind {
	return binding.kind
}

// FilesystemLocator returns the configured locator for a Filesystem binding.
func (binding RefreshBinding) FilesystemLocator() (string, bool) {
	if binding.kind != RefreshBindingFilesystem {
		return "", false
	}

	return binding.filesystemLocator, true
}

// Anonymously is binding read without credentials (BucketRefreshBinding.
// Anonymous); a Filesystem binding is returned as it is.
func (binding RefreshBinding) Anonymously() RefreshBinding {
	if binding.kind == RefreshBindingBucket {
		binding.bucket.Anonymous = true
	}
	return binding
}

// OnAnotherMachine is binding for a Filesystem recorded on another machine;
// a Bucket binding is returned as it is.
func (binding RefreshBinding) OnAnotherMachine() RefreshBinding {
	if binding.kind == RefreshBindingFilesystem {
		binding.elsewhere = true
	}
	return binding
}

// OnThisMachine reports whether binding is a Filesystem whose tree is on
// this server: false for a Bucket and for a Filesystem recorded on another
// machine.
func (binding RefreshBinding) OnThisMachine() bool {
	return binding.kind == RefreshBindingFilesystem && !binding.elsewhere
}

// Bucket returns a copy of the configured Bucket binding.
func (binding RefreshBinding) Bucket() (BucketRefreshBinding, bool) {
	if binding.kind != RefreshBindingBucket {
		return BucketRefreshBinding{}, false
	}

	result := binding.bucket
	result.Region = cloneString(binding.bucket.Region)
	result.EndpointURL = cloneString(binding.bucket.EndpointURL)
	result.UsePathStyle = cloneBool(binding.bucket.UsePathStyle)
	result.AWSProfile = cloneString(binding.bucket.AWSProfile)
	return result, true
}

// RefreshResolver binds the observers a Refresher reads from and checks the
// listings it puts in use.
type RefreshResolver interface {
	RefreshObserverResolver
	InventoryRefreshObserverResolver
	NamedListingResolver
	ListingPublication
	ListingVolume
}

// RefreshObserverResolver binds one allocated resource configuration to its
// concrete runtime observer.
type RefreshObserverResolver interface {
	Resolve(context.Context, extid.StorageID, RefreshBinding) (observation.MultiSource, error)
}

// InventoryRefreshObserverResolver binds the resource's attached inventory
// run, as captured before allocation, without opening a provider client or a
// Filesystem's tree. It must observe exactly the captured run and never
// reread the handle, so a later attachment does not change what an in-flight
// refresh reads. Every result of a Bucket's run is complete. A Filesystem's
// are those a live refresh of the listed tree would publish for the paths
// the listing holds, and never absent: a path it does not hold is not
// reached. A Filesystem inventory that may only be browsed is refused as
// INVALID_REQUEST; the refresher binds a Filesystem's before it fences any
// path, so the refusal supersedes nothing.
type InventoryRefreshObserverResolver interface {
	ResolveInventory(context.Context, extid.StorageID, RefreshBinding, InventoryHandleRecord) (observation.MultiSource, error)
}

// ListingPublication reads publication details from the manifest pinned by
// a listing handle.
type ListingPublication interface {
	ListingPublishedAt(ctx context.Context, handle InventoryHandleRecord) (time.Time, error)
	ListingSpace(ctx context.Context, handle InventoryHandleRecord) (*usage.FilesystemSpace, error)
}

// ListingVolume reports whether the top level of the Filesystem listing a
// handle names fits a root on device, having checked that the manifest is
// the one the handle names. A listing that records no device at its top
// level fits any. For a scoped listing the resolver places its folder
// again and compares the entries under it to that folder's device. A nil
// device means the record had no root marker to check.
type ListingVolume interface {
	ListingOnDevice(ctx context.Context, binding RefreshBinding, handle InventoryHandleRecord, device *uint64, rootID *VolumeID) (bool, error)
}

func cloneString(value *string) *string {
	if value == nil {
		return nil
	}

	copy := *value
	return &copy
}

func cloneBool(value *bool) *bool {
	if value == nil {
		return nil
	}

	copy := *value
	return &copy
}
