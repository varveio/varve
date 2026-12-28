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
// of Tags sets that tag, or removes it when its value is nil. Filesystem is
// taken only by a Filesystem, and Options and Pricing only by a Bucket, an
// empty one included.
// Inventory, when not nil, changes the inventory in use in the same
// transaction (api/v1/spec/api/schemas/StoragePatch.md#inventory_id).
type StorageUpdate struct {
	Slug        *string
	Description Setting[string]
	ClearTags   bool
	Tags        map[string]*string
	// Attributes, RemoveAttributes, AddAttributes, and RemoveAttributeValues
	// mutate container attributes on the storage itself (never inherited by
	// paths and independent of root "" path attributes).
	Attributes            map[string]AttributeValue
	RemoveAttributes      bool
	AddAttributes         map[string][]string
	RemoveAttributeValues map[string][]string
	LiveListing           *bool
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
	// Options sets the options of a Bucket it names, and removes those it
	// gives nil. Pricing sets its pricing settings.
	Options map[string]*string
	Pricing *PricingUpdate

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

// PricingUpdate is a patch of a Bucket's BucketPricing, member by member.
type PricingUpdate struct {
	// Clear removes every setting before the others are applied.
	Clear bool

	Location      Setting[string]
	LocationType  Setting[string]
	DataLocations Setting[[]string]
	Region        Setting[string]
	AccountKind   Setting[string]
	Redundancy    Setting[string]
}

// members are the names of the members update states.
func (update PricingUpdate) members() []string {
	var names []string
	for _, member := range []struct {
		name string
		set  bool
	}{
		{"location", update.Location.Set}, {"location_type", update.LocationType.Set}, {"data_locations", update.DataLocations.Set},
		{"region", update.Region.Set}, {"account_kind", update.AccountKind.Set}, {"redundancy", update.Redundancy.Set},
	} {
		if member.set {
			names = append(names, member.name)
		}
	}
	return names
}

// apply is pricing with update applied.
func (update PricingUpdate) apply(pricing BucketPricing) BucketPricing {
	if update.Clear {
		pricing = BucketPricing{}
	}
	set(&pricing.Location, update.Location)
	set(&pricing.LocationType, update.LocationType)
	set(&pricing.Region, update.Region)
	set(&pricing.AccountKind, update.AccountKind)
	set(&pricing.Redundancy, update.Redundancy)
	if update.DataLocations.Set {
		pricing.DataLocations = nil
		if update.DataLocations.Value != nil {
			pricing.DataLocations = *update.DataLocations.Value
		}
	}
	return pricing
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
// pricing, or refuses the patch of that sibling. It runs inside the
// repository's transaction, may run more than once on retry, and must be safe
// to rerun.
type AzurePricingChange func(named, sibling BucketRecord) (BucketRecord, error)

// StorageChange returns the storage as an update stores it, from the
// storage read in the repository's transaction, or the refusal of the
// update. It runs inside that transaction, must not call the repository,
// may run more than once if the store retries the transaction, and must be
// safe to rerun; it reads the record through record. A Filesystem's change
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
			return StorageUpdate{}, invalidStorageMember("slug", slugProblem(*update.Slug, reason))
		}
	}
	if update.Description.Value != nil {
		cleaned, err := cleanDescription(*update.Description.Value)
		if err != nil {
			return StorageUpdate{}, invalidStorageMember("description", "is empty, holds U+0000 or is not UTF-8; null removes a description")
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
		cleaned, err := cleanTagValue(*value)
		if err != nil {
			return StorageUpdate{}, atField(err, "tags."+key)
		}
		tags[key] = &cleaned
	}
	update.Tags = tags

	if update.RemoveAttributes || len(update.Attributes) > 0 || len(update.AddAttributes) > 0 || len(update.RemoveAttributeValues) > 0 {
		if _, _, err := ApplyAttributeMutations(nil, update.Attributes, update.RemoveAttributes, update.AddAttributes, update.RemoveAttributeValues); err != nil {
			return StorageUpdate{}, err
		}
	}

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

	existingAttrs := current.Attributes
	if existingAttrs == nil {
		if current.Filesystem != nil {
			existingAttrs = current.Filesystem.Attributes
		} else if current.Bucket != nil {
			existingAttrs = current.Bucket.Attributes
		}
	}
	nextAttrs := cloneAttributeMap(existingAttrs)
	if update.RemoveAttributes || len(update.Attributes) > 0 || len(update.AddAttributes) > 0 || len(update.RemoveAttributeValues) > 0 {
		var err error
		nextAttrs, _, err = ApplyAttributeMutations(existingAttrs, update.Attributes, update.RemoveAttributes, update.AddAttributes, update.RemoveAttributeValues)
		if err != nil {
			return Resource{}, err
		}
	}

	changed := Resource{
		Description:   current.Description,
		Tags:          maps.Clone(current.Tags),
		Attributes:    nextAttrs,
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
		if update.Reader != nil && filesystem.Remote != nil {
			if !update.Reader.Valid() {
				return Resource{}, invalidStorageMember("reader", "is client or server")
			}
			remote := *filesystem.Remote
			remote.Reader = *update.Reader
			filesystem.Remote = &remote
		}
		filesystem.Attributes = nextAttrs
		changed.Filesystem = &filesystem
		return changed, nil
	}

	bucket, err := update.bucket(*current.Bucket, accounts)
	if err != nil {
		return Resource{}, err
	}
	bucket.Attributes = nextAttrs
	changed.Bucket = &bucket

	return changed, nil
}

// checkMembers refuses an object, or the cloud account, that current's
// kind or provider does not take, and any change to a Bucket of a provider
// this binary does not know or with a setting it does not know.
func (update StorageUpdate) checkMembers(current Resource) error {
	if current.Filesystem != nil {
		if remote := current.Filesystem.Remote; remote != nil {
			protocol, known := TreeProtocolNamed(remote.Protocol)
			switch {
			case update.AllContainers:
				return invalidStorageMember("all_containers", "is taken only by an Azure container")
			case update.CloudAccount.Set:
				return invalidStorageMember("cloud_account_id", "is not taken by a Filesystem, null included")
			case update.Anonymous != nil && *update.Anonymous:
				return invalidStorageMember("anonymous", "is not taken by a Filesystem")
			case update.Reader != nil && (!known || !protocol.Capabilities.List):
				return invalidStorageMember("reader", "is not taken by an import-only Filesystem")
			case update.Filesystem != nil:
				return invalidStorageMember("filesystem", "is not taken by a remote or imported Filesystem")
			case update.Options != nil:
				return invalidStorageMember("options", "is taken only by a Bucket")
			case update.Pricing != nil:
				return invalidStorageMember("pricing_settings", "is taken only by a Bucket")
			}
			return nil
		}
		switch {
		case update.AllContainers:
			return invalidStorageMember("all_containers", "is taken only by an Azure container")
		case update.CloudAccount.Set:
			return invalidStorageMember("cloud_account_id", "is not taken by a Filesystem, null included")
		case update.Anonymous != nil && *update.Anonymous:
			return invalidStorageMember("anonymous", "is not taken by a Filesystem, which is read on this machine")
		case update.Reader != nil:
			return invalidStorageMember("reader", "is not taken by a Filesystem, which is read on its own machine")
		case update.Options != nil:
			return invalidStorageMember("options", "is taken only by a Bucket")
		case update.Pricing != nil:
			return invalidStorageMember("pricing_settings", "is taken only by a Bucket")
		}
		return nil
	}

	if err := checkBucketWritable(*current.Bucket); err != nil {
		return err
	}
	if update.AllContainers && current.Bucket.Provider != BucketProviderAzure {
		return invalidStorageMember("all_containers", "is taken only by an Azure container")
	}
	if update.Filesystem != nil {
		return invalidStorageMember("filesystem", "is taken only by a Filesystem")
	}
	return nil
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

	sibling.Pricing = named.Pricing
	return sibling, nil
}

// bucket is stored with update applied. The merged settings are checked by
// the rules a new Bucket's are, which name the member at fault; then a
// region is corrected only within the AWS partition the Bucket's name is
// unique in, and a cloud account is checked as a new Bucket's is. Which
// bucket it is never changes.
func (update StorageUpdate) bucket(stored BucketRecord, accounts CloudAccountLookup) (BucketRecord, error) {
	protocol, _ := ProtocolOf(stored.Provider)
	for _, name := range slices.Sorted(maps.Keys(update.Options)) {
		if _, known := protocol.Option(name); !known {
			return BucketRecord{}, invalidOption(name, "is not an option of "+protocol.rules.noun)
		}
	}
	if update.Pricing != nil {
		for _, name := range update.Pricing.members() {
			if !slices.Contains(protocol.Pricing, name) {
				return BucketRecord{}, invalidStorageMember("pricing_settings."+name, "is not taken by "+protocol.rules.noun)
			}
		}
	}

	merged := update.mergedBucket(stored)
	binding, err := merged.Record()
	if err != nil {
		return BucketRecord{}, err
	}
	for _, option := range protocol.Options {
		if option.Identity && binding.Options[option.Name] != stored.Options[option.Name] {
			return BucketRecord{}, invalidOption(option.Name, "says which Bucket this is and never changes")
		}
	}
	if binding.Namespace != stored.Namespace {
		return BucketRecord{}, invalidOption(OptionRegion, "is in another AWS partition, where the name is another bucket")
	}
	if update.CloudAccount.Value != nil {
		if err := checkBucketCloudAccountIn(stored, *update.CloudAccount.Value, accounts); err != nil {
			return BucketRecord{}, err
		}
	}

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
			return BucketRecord{}, invalidStorageMember("reader", "is client or server")
		}
		changed.Reader = *update.Reader
	}
	changed.Options, changed.Pricing = binding.Options, binding.Pricing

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

	merged.Options = maps.Clone(merged.Options)
	if merged.Options == nil {
		merged.Options = map[string]string{}
	}
	for name, value := range update.Options {
		if value == nil {
			delete(merged.Options, name)
		} else {
			merged.Options[name] = *value
		}
	}
	if update.Pricing != nil {
		merged.Pricing = update.Pricing.apply(merged.Pricing)
	}

	return merged
}

// newBucketFrom is stored as a request for a new Bucket states it, every
// member stated, so that the new Bucket's rules check it.
func newBucketFrom(stored BucketRecord) NewBucket {
	bucket := NewBucket{
		Provider:     stored.Provider,
		Name:         stored.Name,
		Slug:         &stored.Slug,
		LiveListing:  &stored.LiveListing,
		CloudAccount: stored.CloudAccount,
		Anonymous:    &stored.Anonymous,
		Options:      stored.Options,
		Pricing:      stored.Pricing,
	}
	if protocol, _ := ProtocolOf(stored.Provider); protocol.NamespaceInAddress() {
		bucket.Namespace = stored.Namespace
	}

	return bucket
}

// set applies setting to target when it is Set.
func set[T any](target **T, setting Setting[T]) {
	if setting.Set {
		*target = setting.Value
	}
}
