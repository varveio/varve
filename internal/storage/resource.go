// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"reflect"
	"time"

	"github.com/varveio/varve/internal/extid"
)

// Resource is one Filesystem or Bucket as the storage surface shows it,
// read in one snapshot: exactly one of Filesystem and Bucket is set,
// Description and Tags are those written on its root path, and Attributes
// are container attributes stored on the storage itself (never inherited by
// paths and independent of root "" path attributes).
type Resource struct {
	Filesystem *FilesystemRecord
	Bucket     *BucketRecord

	Description *string
	Tags        map[string]string
	Attributes  map[string]AttributeValue

	// RootUpdatedAt is when the root's description or tags last changed;
	// zero when the record holds no root row.
	RootUpdatedAt time.Time

	// InventoryHandle is the inventory in use, read with the resource.
	InventoryHandle *InventoryHandleRecord
}

// ID is the resource's fs_ or bk_ ID.
func (resource Resource) ID() extid.StorageID {
	if resource.Filesystem != nil {
		return extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: resource.Filesystem.ID}}
	}

	return extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: resource.Bucket.ID}}
}

// Slug is the resource's slug; a Filesystem the record holds without one
// reports false.
func (resource Resource) Slug() (string, bool) {
	if resource.Bucket != nil {
		return resource.Bucket.Slug, true
	}
	if resource.Filesystem.Slug == nil {
		return "", false
	}

	return *resource.Filesystem.Slug, true
}

// CreatedAt is when the resource was added.
func (resource Resource) CreatedAt() time.Time {
	if resource.Filesystem != nil {
		return resource.Filesystem.CreatedAt
	}

	return resource.Bucket.CreatedAt
}

// UpdatedAt is when the resource's slug, settings, description or tags last
// changed: the later of the resource's own time and its root's.
func (resource Resource) UpdatedAt() time.Time {
	var own time.Time
	if resource.Filesystem != nil {
		own = resource.Filesystem.UpdatedAt
	} else {
		own = resource.Bucket.UpdatedAt
	}
	if resource.RootUpdatedAt.After(own) {
		return resource.RootUpdatedAt
	}

	return own
}

// LiveListing reports whether Varve may read the resource directly.
func (resource Resource) LiveListing() bool {
	if resource.Filesystem != nil {
		return resource.Filesystem.LiveListing
	}

	return resource.Bucket.LiveListing
}

// InventoryRetention reports which of its managed inventories the
// resource keeps.
func (resource Resource) InventoryRetention() InventoryRetention {
	if resource.Filesystem != nil {
		return resource.Filesystem.InventoryRetention
	}

	return resource.Bucket.InventoryRetention
}

// CheckStorageIdentity refuses a change of what says which storage this is:
// its ID and kind, a Bucket's provider, namespace, name and endpoint, and a
// Filesystem's machine. A Filesystem that requires its marker keeps
// requiring it, and a storage that has a slug is never left without one.
func CheckStorageIdentity(current, changed Resource) error {
	if (changed.Filesystem == nil) != (current.Filesystem == nil) || (changed.Bucket == nil) != (current.Bucket == nil) || changed.ID() != current.ID() {
		return errors.New("update storage: a storage's ID and kind do not change")
	}
	if _, had := current.Slug(); had {
		if slug, _ := changed.Slug(); slug == "" {
			return errors.New("update storage: a storage's slug is changed, never removed")
		}
	}
	if current.Bucket != nil {
		left, right := *current.Bucket, *changed.Bucket
		if left.Provider != right.Provider || left.Namespace != right.Namespace || left.Name != right.Name || left.Endpoint() != right.Endpoint() {
			return errors.New("update storage: a bucket's identity and endpoint do not change")
		}
		return nil
	}

	left, right := *current.Filesystem, *changed.Filesystem
	if (left.Remote == nil) != (right.Remote == nil) {
		return errors.New("update storage: a filesystem's remote binding does not change")
	}
	if left.Remote != nil && (left.Remote.Protocol != right.Remote.Protocol || left.Remote.URI != right.Remote.URI) {
		return errors.New("update storage: a remote filesystem's protocol and URI do not change")
	}
	if left.Machine.ID != right.Machine.ID || left.OnRecordMachine != right.OnRecordMachine {
		return errors.New("update storage: a filesystem's machine does not change")
	}
	if left.MarkerExpected && !right.MarkerExpected {
		return errors.New("update storage: a filesystem that requires its marker keeps requiring it")
	}

	return nil
}

// SameFilesystemPlace reports whether two states of one Filesystem have the
// same place, boot volume group, volume ID and marker requirement.
func SameFilesystemPlace(left, right FilesystemRecord) bool {
	return left.CurrentLocator == right.CurrentLocator &&
		left.DeclaredLocator == right.DeclaredLocator &&
		left.MarkerExpected == right.MarkerExpected &&
		reflect.DeepEqual(left.VolumeID, right.VolumeID) &&
		reflect.DeepEqual(left.BootVolumeGroup, right.BootVolumeGroup)
}

// InventoryRetention is which of its managed inventories a storage keeps
// (Storage.inventory_retention). Only the record's settlement of a listing
// Varve made deletes by it; a change of it deletes nothing.
type InventoryRetention string

const (
	// RetentionLatest keeps only the inventory in use.
	RetentionLatest InventoryRetention = "latest"
	// RetentionTwo keeps the inventory in use and the one it replaced; a
	// new storage has it.
	RetentionTwo InventoryRetention = "two"
	// RetentionAll deletes no managed inventory.
	RetentionAll InventoryRetention = "all"
)

// checkRetention refuses a stated retention that is none of the three;
// nil was not stated.
func checkRetention(retention *InventoryRetention) error {
	if retention == nil {
		return nil
	}
	switch *retention {
	case RetentionLatest, RetentionTwo, RetentionAll:
		return nil
	}

	return invalidStorageMember("inventory_retention", "is not latest, two or all")
}

// RetentionOrDefault is a new storage's inventory retention: the one stated,
// or RetentionTwo when nil.
func RetentionOrDefault(retention *InventoryRetention) InventoryRetention {
	if retention == nil {
		return RetentionTwo
	}

	return *retention
}

// BucketURI is where a Bucket is, for showing: s3://name, gs://name, or
// az://storage-account/container; empty for a provider this binary does
// not know.
func BucketURI(record BucketRecord) string {
	return bucketLocator(record)
}
