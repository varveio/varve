// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// Setting is one member of an update that can be removed: unchanged unless
// Set, and removed when Set with a nil Value.
type Setting[T any] struct {
	Set   bool
	Value *T
}

// StorageRef names one Filesystem or Bucket as a request does: by its ID,
// or by its slug when ID is nil.
type StorageRef struct {
	ID   *extid.StorageID
	Slug string
}

// ParseStorageRef reads a request's name of a storage: an fs_ or bk_ ID,
// and otherwise a slug. A slug never has the shape of an ID.
func ParseStorageRef(param string) StorageRef {
	if id, err := extid.ParseStorageID(param); err == nil {
		return StorageRef{ID: &id}
	}

	return StorageRef{Slug: param}
}

// StorageUpdate is one patch of a Filesystem or a Bucket, applied whole or
// not at all. A nil member is left as it is. ClearTags removes every tag
// but Varve's own, whose keys begin ReservedKeyPrefix; otherwise each key
// of Tags sets that tag, or removes it when its value is nil. Filesystem, S3, GCS and Azure are the patch's objects for one kind or
// provider; a storage of another refuses the object, an empty one included.
// Inventory, when not nil, changes the inventory in use in the same
// transaction (api/v1/spec/api/schemas/StoragePatch.md#inventory_id).
type StorageUpdate struct {
	Slug        *string
	Description Setting[string]
	ClearTags   bool
	Tags        map[string]*string
	LiveListing *bool
	// InventoryRetention sets which managed inventories the storage keeps;
	// it deletes none when it is set.
	InventoryRetention *InventoryRetention
	CloudAccount       Setting[extid.Payload]
	// Anonymous records a Bucket as public or private; a Filesystem
	// refuses true.
	Anonymous *bool
	// Reader sets a Bucket's reader (BucketReader); a Filesystem refuses
	// it.
	Reader *BucketReader

	Filesystem *FilesystemUpdate
	S3         *S3Update
	GCS        *GCSUpdate
	Azure      *AzureUpdate
	// Unset is the provider of a settings object stated for a protocol whose
	// Buckets have no settings beyond their identity, which sets nothing;
	// "" when the patch states none.
	Unset BucketProvider

	Inventory *InventorySelection

	// AllContainers copies the named Azure container's resulting pricing
	// to its account's other containers.
	AllContainers bool
}

// FilesystemUpdate is the part of a patch only a Filesystem takes. Path
// moves it; nil leaves it where it is.
type FilesystemUpdate struct {
	Path *string
}

// S3Update is the part of a patch only an S3 Bucket takes.
type S3Update struct {
	Region  *string
	Profile Setting[string]
}

// GCSUpdate is the part of a patch only a GCS Bucket takes: its stated
// location.
type GCSUpdate struct {
	Location      Setting[string]
	LocationType  Setting[string]
	DataLocations Setting[[]string]
}

// AzureUpdate is the part of a patch only an Azure container takes: how its
// storage account is priced.
type AzureUpdate struct {
	Region      Setting[string]
	AccountKind Setting[string]
	Redundancy  Setting[string]
}

// CloudAccountLookup reads one cloud account in the snapshot of the
// transaction it is given in; one the record does not hold is
// ErrCloudAccountNotFound.
type CloudAccountLookup func(extid.Payload) (CloudAccountRecord, error)

// RecordLookup reads the record in the snapshot of the transaction it is
// given in.
type RecordLookup struct {
	CloudAccount CloudAccountLookup
	// Filesystem reads a Filesystem of any machine by its ID.
	Filesystem FilesystemByID
	// FilesystemAt reads the Filesystem of the record's own machine at a
	// place, reporting false when none is there.
	FilesystemAt func(locator string) (FilesystemRecord, bool, error)
	// FilesystemLocators reads the locators of every Filesystem of the
	// record's own machine.
	FilesystemLocators func() ([]string, error)
}

// AzurePricingChange returns a sibling container with the named container's
// pricing, or refuses the patch of that sibling.
type AzurePricingChange func(named, sibling BucketRecord) (BucketRecord, error)

// StorageChange returns the storage as an update stores it, from the
// storage read in the repository's transaction, or the refusal of the
// update. It runs inside that transaction and must not call the
// repository; it reads the record through record. A Filesystem's change
// of place, and that it requires its marker, are written as it returns
// them; nothing else changes its machine.
type StorageChange func(current Resource, record RecordLookup) (Resource, error)

// UpdateStorageOptions holds optional writes that BucketRepository.UpdateStorage
// applies in the same transaction as the storage's own change. The zero value
// leaves sibling containers and the inventory in use unchanged.
type UpdateStorageOptions struct {
	// Selection, when not nil, writes the storage's inventory selection in
	// the same transaction, after the storage's own members and any sibling
	// pricing update: with Use, it puts that prepared inventory in use;
	// with Kept, it only checks that inventory is still the one in use
	// (ErrSelectionChanged otherwise); with neither, it takes the one in
	// use out of use. A nil Selection changes nothing of the inventory in
	// use.
	Selection *InventorySelection

	// CopyAzurePricing, when not nil, gives the named Azure container's
	// sibling containers its resulting pricing in the same transaction,
	// after the named container's own write, as CopyAzurePricing answers
	// for each; a refusal by CopyAzurePricing refuses the update. A nil
	// CopyAzurePricing leaves sibling containers as they are.
	CopyAzurePricing AzurePricingChange
}

// UpdateStorage applies update to the storage ref names in one write
// transaction, in which the storage is found and every check a refusal
// rests on is made: a slug in use, the cloud account, and what the
// patch's members allow together. It answers the storage as it is stored
// afterwards. A patch that changes nothing writes nothing. A new slug
// rewrites varve.storage_slug on the storage's own folder in the same
// transaction. It reads no provider and never changes which bucket a
// Bucket is. A Filesystem's move reads the top of the mount it names, in
// the same transaction, and writes nothing to the disk (move). An update
// with Inventory puts its prepared inventory in use, or takes the one in
// use out of use, in that same transaction, after the other members.
func (s *Service) UpdateStorage(ctx context.Context, ref StorageRef, update StorageUpdate) (Resource, error) {
	update, err := checkStorageUpdate(update)
	if err != nil {
		return Resource{}, err
	}

	change := func(current Resource, record RecordLookup) (Resource, error) {
		changed, err := update.apply(current, record.CloudAccount)
		if err != nil || update.Filesystem == nil || update.Filesystem.Path == nil {
			return changed, err
		}
		return s.move(ctx, current, changed, *update.Filesystem.Path, record)
	}

	options := UpdateStorageOptions{
		Selection: update.Inventory,
	}
	if update.AllContainers {
		options.CopyAzurePricing = copyAzurePricing
	}

	resource, err := s.repository.UpdateStorage(ctx, ref, Instant(s.now()), change, options)
	if err != nil {
		return Resource{}, updateStorageError(err)
	}

	return resource, nil
}

// updateStorageError is a failure of the repository's write as the
// contract reports it.
func updateStorageError(err error) error {
	var conflict *SlugConflictError
	switch {
	case errors.As(err, &conflict):
		owner := OwnerKind(conflict.Owner.Type)
		return apierr.New(apierr.CodeSlugInUse, fmt.Sprintf("the slug %q is the %s %s", conflict.Slug, owner, conflict.Owner), map[string]any{
			"slug":     conflict.Slug,
			"resource": owner,
			"id":       conflict.Owner.String(),
		})
	}

	return err
}

// checkStorageUpdate refuses what an update breaks whatever storage it
// names, and returns it with its description and tag values trimmed, as
// they are stored.
func checkStorageUpdate(update StorageUpdate) (StorageUpdate, error) {
	if update.Slug != nil {
		if reason := slugRefusal(*update.Slug); reason != "" {
			return StorageUpdate{}, invalidBucketMember("slug", slugProblem(*update.Slug, reason))
		}
	}
	if update.Description.Value != nil {
		cleaned, err := cleanDescription(*update.Description.Value)
		if err != nil {
			return StorageUpdate{}, invalidBucketMember("description", "is empty, holds U+0000 or is not UTF-8; null removes a description")
		}
		update.Description.Value = &cleaned
	}
	if err := checkRetention(update.InventoryRetention); err != nil {
		return StorageUpdate{}, err
	}

	tags := make(map[string]*string, len(update.Tags))
	for _, key := range slices.Sorted(maps.Keys(update.Tags)) {
		if err := checkWriteKey(key); err != nil {
			return StorageUpdate{}, err
		}
		value := update.Tags[key]
		if value == nil {
			tags[key] = nil
			continue
		}
		trimmed := strings.TrimSpace(*value)
		if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
			return StorageUpdate{}, invalidBucketMember("tags."+key, "is empty or holds U+0000; null removes a tag")
		}
		tags[key] = &trimmed
	}
	update.Tags = tags

	return update, nil
}

// apply is current with update applied but for a move, or the refusal of
// update. It refuses first a member current's kind or provider does not
// take, then a Filesystem left without a slug or what a Bucket's merged
// settings break.
func (update StorageUpdate) apply(current Resource, accounts CloudAccountLookup) (Resource, error) {
	if err := update.checkMembers(current); err != nil {
		return Resource{}, err
	}

	changed := Resource{
		Description:   current.Description,
		Tags:          maps.Clone(current.Tags),
		RootUpdatedAt: current.RootUpdatedAt,
	}
	if update.Description.Set {
		changed.Description = update.Description.Value
	}
	if update.ClearTags {
		maps.DeleteFunc(changed.Tags, func(key, _ string) bool {
			return !strings.HasPrefix(key, ReservedKeyPrefix)
		})
	}
	for key, value := range update.Tags {
		if value == nil {
			delete(changed.Tags, key)
			continue
		}
		changed.Tags[key] = *value
	}

	if current.Filesystem != nil {
		filesystem := *current.Filesystem
		if update.Slug != nil {
			filesystem.Slug = update.Slug
		}
		if update.LiveListing != nil {
			filesystem.LiveListing = *update.LiveListing
		}
		if update.InventoryRetention != nil {
			filesystem.InventoryRetention = *update.InventoryRetention
		}
		changed.Filesystem = &filesystem
		return changed, nil
	}

	bucket, err := update.bucket(*current.Bucket, accounts)
	if err != nil {
		return Resource{}, err
	}
	changed.Bucket = &bucket

	return changed, nil
}

// checkMembers refuses an object, or the cloud account, that current's
// kind or provider does not take, and any change to a Bucket of a provider
// this binary does not know or with a setting it does not know.
func (update StorageUpdate) checkMembers(current Resource) error {
	if current.Filesystem != nil {
		switch {
		case update.AllContainers:
			return invalidBucketMember("all_containers", "is taken only by an Azure container")
		case update.CloudAccount.Set:
			return invalidBucketMember("cloud_account_id", "is not taken by a Filesystem, null included")
		case update.Anonymous != nil && *update.Anonymous:
			return invalidBucketMember("anonymous", "is not taken by a Filesystem, which is read on this machine")
		case update.Reader != nil:
			return invalidBucketMember("reader", "is not taken by a Filesystem, which is read on its own machine")
		}
		return update.checkProtocolObject("")
	}

	if err := checkBucketWritable(*current.Bucket); err != nil {
		return err
	}
	if update.AllContainers && current.Bucket.Provider != BucketProviderAzure {
		return invalidBucketMember("all_containers", "is taken only by an Azure container")
	}
	if update.Filesystem != nil {
		return invalidBucketMember("kind", "does not match the target Bucket")
	}

	return update.checkProtocolObject(current.Bucket.Provider)
}

// checkBucketWritable refuses a Bucket whose stored settings this server
// cannot rewrite without losing data.
func checkBucketWritable(bucket BucketRecord) error {
	switch {
	case !bucket.Provider.Known():
		return UnknownProvider(string(bucket.Provider))
	case bucket.UnreadSettings:
		return UnreadSettings(bucket.Provider)
	default:
		return nil
	}
}

// copyAzurePricing applies only the three pricing settings. The named
// container's merged settings have already passed validation.
func copyAzurePricing(named, sibling BucketRecord) (BucketRecord, error) {
	if err := checkBucketWritable(sibling); err != nil {
		return BucketRecord{}, err
	}

	sibling.Region = named.Region
	sibling.AccountKind = named.AccountKind
	sibling.Redundancy = named.Redundancy
	return sibling, nil
}

// checkProtocolObject refuses the first object of the patch, in the
// contract's order, that a Bucket of provider does not take; a Filesystem,
// provider "", takes none.
func (update StorageUpdate) checkProtocolObject(provider BucketProvider) error {
	stated := update.protocolObjects()
	for _, protocol := range bucketProtocols {
		if stated[protocol.Provider] && protocol.Provider != provider {
			if provider == "" {
				return invalidBucketMember("kind", "does not match the target Filesystem")
			}
			return invalidBucketMember("protocol", "does not match the target Bucket")
		}
	}

	return nil
}

// protocolObjects reports, by the protocol that takes it, whether the patch
// states each provider object.
func (update StorageUpdate) protocolObjects() map[BucketProvider]bool {
	return map[BucketProvider]bool{
		BucketProviderS3:    update.S3 != nil,
		BucketProviderGCS:   update.GCS != nil,
		BucketProviderAzure: update.Azure != nil,
		update.Unset:        update.Unset != "",
	}
}

// bucket is stored with update applied. The merged settings are checked by
// the rules a new Bucket's are, which name the member at fault; then a
// region is corrected only within the AWS partition the Bucket's name is
// unique in, and a cloud account is checked as a new Bucket's is. Which
// bucket it is never changes.
func (update StorageUpdate) bucket(stored BucketRecord, accounts CloudAccountLookup) (BucketRecord, error) {
	merged := update.mergedBucket(stored)
	binding, err := merged.binding()
	if err != nil {
		return BucketRecord{}, err
	}
	if update.S3 != nil && update.S3.Region != nil && stored.EndpointURL == nil {
		if s3Namespace(nil, update.S3.Region) != stored.Namespace {
			return BucketRecord{}, invalidBucketMember("settings.region", "is in another AWS partition, where the name is another bucket")
		}
	}
	if update.CloudAccount.Value != nil {
		if err := checkBucketCloudAccountIn(stored, *update.CloudAccount.Value, accounts); err != nil {
			return BucketRecord{}, err
		}
	}

	// Only the object the patch names takes the stored form of its
	// members, so a patch that names none rewrites no setting.
	changed := stored
	changed.Slug = *merged.Slug
	changed.LiveListing = *merged.LiveListing
	if update.InventoryRetention != nil {
		changed.InventoryRetention = *update.InventoryRetention
	}
	changed.CloudAccount = merged.CloudAccount
	changed.Anonymous = binding.Anonymous
	if update.Reader != nil {
		if !update.Reader.Valid() {
			return BucketRecord{}, invalidBucketMember("reader", "is client or server")
		}
		changed.Reader = *update.Reader
	}
	if update.protocolObjects()[stored.Provider] {
		changed.Region, changed.AWSProfile = binding.Region, binding.AWSProfile
		changed.LocationType, changed.DualRegions = binding.LocationType, binding.DualRegions
		changed.AccountKind, changed.Redundancy = binding.AccountKind, binding.Redundancy
	}

	return changed, nil
}

// mergedBucket is stored with update applied, as a request for a new
// Bucket states it, so that the new Bucket's rules check it.
func (update StorageUpdate) mergedBucket(stored BucketRecord) NewBucket {
	merged := newBucketFrom(stored)
	if update.Slug != nil {
		merged.Slug = update.Slug
	}
	if update.LiveListing != nil {
		merged.LiveListing = update.LiveListing
	}
	if update.CloudAccount.Set {
		merged.CloudAccount = update.CloudAccount.Value
	}
	if update.Anonymous != nil {
		merged.Anonymous = update.Anonymous
	}

	switch {
	case update.S3 != nil:
		if update.S3.Region != nil {
			merged.Region = update.S3.Region
		}
		set(&merged.AWSProfile, update.S3.Profile)
	case update.GCS != nil:
		set(&merged.Region, update.GCS.Location)
		set(&merged.LocationType, update.GCS.LocationType)
		if update.GCS.DataLocations.Set {
			merged.DataLocations = nil
			if update.GCS.DataLocations.Value != nil {
				merged.DataLocations = *update.GCS.DataLocations.Value
			}
		}
	case update.Azure != nil:
		set(&merged.Region, update.Azure.Region)
		set(&merged.AccountKind, update.Azure.AccountKind)
		set(&merged.Redundancy, update.Azure.Redundancy)
	}

	return merged
}

// newBucketFrom is stored as a request for a new Bucket states it, every
// member stated, so that the new Bucket's rules check it.
func newBucketFrom(stored BucketRecord) NewBucket {
	bucket := NewBucket{
		Provider:      stored.Provider,
		Name:          stored.Name,
		Slug:          &stored.Slug,
		LiveListing:   &stored.LiveListing,
		CloudAccount:  stored.CloudAccount,
		Anonymous:     &stored.Anonymous,
		Region:        stored.Region,
		EndpointURL:   stored.EndpointURL,
		PathStyle:     stored.UsePathStyle,
		AWSProfile:    stored.AWSProfile,
		LocationType:  stored.LocationType,
		DataLocations: storedDualRegions(stored),
		AccountKind:   stored.AccountKind,
		Redundancy:    stored.Redundancy,
	}
	if protocol, _ := ProtocolOf(stored.Provider); protocol.NamespaceInAddress {
		bucket.StorageAccount = stored.Namespace
	}

	return bucket
}

// storedDualRegions is the regions a stored Bucket's location names, nil for
// none. A record read back holds none as an empty list, which a new
// Bucket's rules read as one stated, as they read a patch's empty list.
func storedDualRegions(stored BucketRecord) []string {
	if len(stored.DualRegions) == 0 {
		return nil
	}

	return stored.DualRegions
}

// set applies setting to target when it is Set.
func set[T any](target **T, setting Setting[T]) {
	if setting.Set {
		*target = setting.Value
	}
}
