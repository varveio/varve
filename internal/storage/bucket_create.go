// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// NewBucket is a Bucket that createStorage adds, as the request states it.
// A nil member was not stated: a new Bucket takes its default for it, and a
// repeat does not compare it.
type NewBucket struct {
	Provider BucketProvider
	// Name is the bucket's name, or an Azure container's.
	Name string
	// Namespace is the part of the address before the name, as an Azure
	// container's storage account; "" for a protocol whose address has none.
	Namespace string
	// Options are the options of the Bucket's protocol, as text by name.
	Options map[string]string
	Pricing BucketPricing

	Slug        *string
	Description *string
	// Tags are written on the Bucket's root; nil and empty state none.
	Tags map[string]string
	// Attributes are container attributes on the Bucket itself; nil and empty state none.
	Attributes  map[string]AttributeValue
	LiveListing *bool
	// InventoryRetention is the new Bucket's; nil takes RetentionTwo.
	InventoryRetention *InventoryRetention
	CloudAccount       *extid.Payload
	// Anonymous records the Bucket as public, read without credentials.
	Anonymous *bool
	// Reader is where the Bucket is read; nil takes the server's default
	// (Placement.DefaultBucketReader).
	Reader *BucketReader

	// LookupLocation requests a read of location settings with the server client.
	LookupLocation bool

	// publicAliasEndpoint carries the provider-owned endpoint implied by a
	// public-safe offline alias expansion (SplitPublicBucketURI). Because it is
	// unexported, no caller outside storage can set it to smuggle an arbitrary
	// endpoint_url into NewPublicBucketRecord.
	publicAliasEndpoint string
}

// BucketAddition is one Bucket for the repository to add, with what is
// written on its root.
type BucketAddition struct {
	// Record is the new Bucket, its ID, slug and times set.
	Record      BucketRecord
	Description *string
	Tags        map[string]string
	Attributes  map[string]AttributeValue

	// Repeat judges the Bucket the record already holds at Record's
	// identity; that Bucket is answered as it is unless Repeat refuses it.
	// Admit refuses a Bucket the record does not hold yet before it is
	// added. Both run inside the repository's transaction, must not call
	// the repository, may run more than once on transaction retry, and must
	// be safe to rerun.
	Repeat func(Resource) error
	Admit  func() error
}

// AddBucket adds a Bucket, with its description and tags on its root, in one
// transaction, and reports true. When the record holds a Bucket of the same
// identity already it adds nothing and reports false, answering that Bucket
// as it is when every member the request states equals the recorded one;
// otherwise the request is STORAGE_CONFLICT.
func (s *Service) AddBucket(ctx context.Context, bucket NewBucket) (Resource, bool, error) {
	resource, created, _, err := s.AddBucketWithReceipt(ctx, bucket)
	return resource, created, err
}

// AddBucketWithReceipt adds a Bucket as AddBucket does and also reports
// whether a requested provider location lookup was skipped.
func (s *Service) AddBucketWithReceipt(ctx context.Context, bucket NewBucket) (Resource, bool, bool, error) {
	if bucket.LookupLocation && bucket.Provider == BucketProviderGCS {
		bucket.Pricing = BucketPricing{}
	}
	record, err := bucket.Record()
	if err != nil {
		return Resource{}, false, false, err
	}
	if err := checkRetention(bucket.InventoryRetention); err != nil {
		return Resource{}, false, false, err
	}
	if bucket.Reader != nil && !bucket.Reader.Valid() {
		return Resource{}, false, false, invalidBucketMember("reader", "is client or server")
	}
	placement := s.Placement()
	reader := placement.readerOf(bucket.Reader)
	if bucket.LookupLocation && reader == ReaderClient && placement.ClientsRead {
		return Resource{}, false, false, clientLooksUp()
	}
	description, tags, err := bucket.root()
	if err != nil {
		return Resource{}, false, false, err
	}
	attributes, err := storageAttributes(bucket.Attributes)
	if err != nil {
		return Resource{}, false, false, err
	}

	slug, explicit := bucket.Name, bucket.Slug != nil
	if explicit {
		slug = *bucket.Slug
		if reason := slugRefusal(slug); reason != "" {
			return Resource{}, false, false, invalidBucketMember("slug", slugProblem(slug, reason))
		}
	}
	if err := s.checkNewBucketCloudAccount(ctx, &record); err != nil {
		return Resource{}, false, false, err
	}

	now := Instant(s.now())
	id, err := extid.NewPayload(now, s.random)
	if err != nil {
		return Resource{}, false, false, fmt.Errorf("generate bucket ID: %w", err)
	}
	skipped := bucket.LookupLocation && bucket.Provider != BucketProviderS3 && bucket.Provider != BucketProviderGCS
	if bucket.LookupLocation && placement.ClientsRead {
		recorded, err := s.recordedReader(ctx, record)
		if err != nil {
			return Resource{}, false, false, err
		}
		if recorded == ReaderClient {
			return Resource{}, false, false, clientLooksUp()
		}
	}
	if bucket.LookupLocation && !skipped {
		storageID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: id}}
		location, err := s.locations(ctx, record)
		if err != nil {
			return Resource{}, false, false, BucketUnreachable(storageID, err)
		}
		skipped = location.Region == nil
		if !skipped {
			if bucket.Provider == BucketProviderS3 {
				bucket.Options = maps.Clone(bucket.Options)
				bucket.Options[OptionRegion] = *location.Region
			} else {
				bucket.Pricing = bucket.Pricing.PriceAt(location)
			}
			record, err = bucket.Record()
			if err != nil {
				return Resource{}, false, false, BucketUnreachable(storageID, &BucketUnreachableError{Reason: "network", Err: err})
			}
		}
	}

	record.ID, record.Slug, record.CreatedAt, record.UpdatedAt = id, slug, now, now
	record.LiveListing = bucket.LiveListing == nil || *bucket.LiveListing
	record.InventoryRetention = RetentionOrDefault(bucket.InventoryRetention)
	record.Reader = reader
	record.Attributes = attributes

	resource, created, err := s.repository.AddBucket(ctx, BucketAddition{
		Record:      record,
		Description: description,
		Tags:        tags,
		Attributes:  attributes,
		Repeat: func(recorded Resource) error {
			return bucket.repeatConflict(record, description, tags, attributes, recorded)
		},
		Admit: func() error {
			return defaultSlugRefusal(slug, explicit)
		},
	})
	if err != nil {
		return Resource{}, false, false, addBucketError(err, record, explicit)
	}

	return resource, created, skipped, nil
}

// clientLooksUp refuses the location lookup of a Bucket that only the server's
// clients read
// (api/v1/spec/api/schemas/CreateStorageRequest.md#lookup_location).
func clientLooksUp() error {
	return invalidBucketMember("lookup_location",
		"is not taken for a Bucket read by the client: this server reads it for no client, which looks its location up itself and states it")
}

// recordedReader is the reader of the Bucket the record holds at the
// identity of given, "" when it holds none.
func (s *Service) recordedReader(ctx context.Context, given BucketRecord) (BucketReader, error) {
	buckets, err := s.repository.ListBuckets(ctx)
	if err != nil {
		return "", err
	}
	for _, recorded := range buckets {
		if recorded.Provider == given.Provider && recorded.Namespace == given.Namespace && recorded.Name == given.Name {
			return recorded.Reader, nil
		}
	}
	return "", nil
}

// addBucketError is a failure of the repository's write of record as the
// contract reports it; explicit says that the request states the slug.
func addBucketError(err error, record BucketRecord, explicit bool) error {
	var conflict *SlugConflictError
	switch {
	case errors.As(err, &conflict) && explicit:
		owner := OwnerKind(conflict.Owner.Type)
		return apierr.New(apierr.CodeSlugInUse, fmt.Sprintf("the slug %q is the %s %s", conflict.Slug, owner, conflict.Owner), map[string]any{
			"slug":     conflict.Slug,
			"resource": owner,
			"id":       conflict.Owner.String(),
		})
	case errors.As(err, &conflict):
		return slugRequired(record.Slug, "in_use")
	case errors.Is(err, ErrCloudAccountMismatch):
		return invalidBucketMember("cloud_account_id", err.Error())
	case errors.Is(err, ErrCloudAccountNotFound):
		return bucketCloudAccountNotFound(*record.CloudAccount)
	}

	return err
}

// slugRefusal says why a slug may not be taken: "invalid" outside the slug
// form; "reserved" for a word that starts a URI, a single letter, or the
// shape of an ID; "" when it may.
func slugRefusal(slug string) string {
	switch {
	case !slugPattern.MatchString(slug):
		return "invalid"
	case ReservedSlug(slug), extid.HasTypedShape(slug):
		return "reserved"
	default:
		return ""
	}
}

// slugProblem is how a refusal of slug for reason is worded after the
// member.
func slugProblem(slug, reason string) string {
	if reason == "reserved" {
		return fmt.Sprintf("%q %s", slug, reservedSlugProblem(slug))
	}
	return fmt.Sprintf("%q is %s", slug, reason)
}

// reservedSlugProblem is how a refusal of a reserved slug (ReservedSlug)
// of a storage or a machine is worded, slugs a target reads before a
// colon: a single letter says why it is reserved.
func reservedSlugProblem(slug string) string {
	if len(slug) == 1 {
		return "is reserved: a single letter before a colon reads as a Windows drive"
	}
	return "is reserved"
}

// defaultSlugRefusal is SLUG_REQUIRED for a new Bucket that states no slug
// and whose name gives none.
func defaultSlugRefusal(slug string, explicit bool) error {
	if explicit {
		return nil
	}
	if reason := slugRefusal(slug); reason != "" {
		return slugRequired(slug, reason)
	}

	return nil
}

func slugRequired(candidate, reason string) error {
	return apierr.New(apierr.CodeSlugRequired, fmt.Sprintf("the bucket name %q gives no slug (%s); state one", candidate, reason), map[string]any{
		"resource":  "bucket",
		"candidate": candidate,
		"reason":    reason,
	})
}

// checkNewBucketCloudAccount refuses a cloud account the Bucket cannot
// belong to, as an invalid cloud_account_id, and one the record does not
// hold. It sets the account profile for any provider read before creation.
func (s *Service) checkNewBucketCloudAccount(ctx context.Context, record *BucketRecord) error {
	if record.CloudAccount == nil {
		return nil
	}

	var account CloudAccountRecord
	err := checkBucketCloudAccountIn(*record, *record.CloudAccount, func(id extid.Payload) (CloudAccountRecord, error) {
		var err error
		account, err = s.repository.GetCloudAccountByID(ctx, id)
		return account, err
	})
	if err == nil {
		record.CloudAccountAWSProfile = account.AWSProfile
	}
	return err
}

// checkBucketCloudAccountIn is the one rule of the cloud account a Bucket
// may belong to, createStorage's and updateStorage's: one the Bucket cannot
// belong to is an invalid cloud_account_id, and one accounts does not find
// is CLOUD_ACCOUNT_NOT_FOUND.
func checkBucketCloudAccountIn(record BucketRecord, id extid.Payload, accounts CloudAccountLookup) error {
	if record.Endpoint() != "" {
		return invalidBucketMember("cloud_account_id", "is taken by no bucket at an endpoint, which is on no cloud")
	}

	account, err := accounts(id)
	if errors.Is(err, ErrCloudAccountNotFound) {
		return bucketCloudAccountNotFound(id)
	}
	if err != nil {
		return err
	}
	if err := ValidateBucketCloudAccount(record, account); err != nil {
		return invalidBucketMember("cloud_account_id", err.Error())
	}

	return nil
}

// bucketCloudAccountNotFound is CLOUD_ACCOUNT_NOT_FOUND for id.
func bucketCloudAccountNotFound(id extid.Payload) error {
	typed := extid.ID{Type: extid.CloudAccount, Payload: id}.String()
	return apierr.New(apierr.CodeCloudAccountNotFound, fmt.Sprintf("no cloud account is %s", typed), map[string]any{"cloud_account": typed})
}

// invalidBucketMember is INVALID_REQUEST for the one request member at
// fault.
func invalidBucketMember(field, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf(`"%s" %s`, field, problem), map[string]any{"field": field})
}

// NewPublicBucketRecord is the transient record of a Bucket at its provider's
// own service that no record holds, read without credentials. It lists live,
// is named by its URI (BucketURI) and is restricted to that service
// (BucketRecord.PublicEndpoint). Its options are plain ones that cost the
// reader nothing.
func NewPublicBucketRecord(bucket NewBucket) (BucketRecord, error) {
	protocol, _ := ProtocolOf(bucket.Provider)
	for _, name := range slices.Sorted(maps.Keys(bucket.Options)) {
		if name == OptionEndpointURL && bucket.publicAliasEndpoint != "" && bucket.Options[name] == bucket.publicAliasEndpoint {
			continue
		}
		if option, known := protocol.Option(name); known && !option.Transient() {
			return BucketRecord{}, invalidOption(name, "is not taken for a Bucket the record does not hold")
		}
	}
	bucket.Anonymous = new(true)
	record, err := bucket.Record()
	if err != nil {
		return BucketRecord{}, err
	}
	record.LiveListing = true
	record.Slug = BucketURI(record)
	record.publicEndpoint = true
	return record, nil
}

// Transient reports whether a read of a Bucket the record does not hold
// takes the option: it is plain, costs the reader nothing, and has text only
// of a pattern, since it can be part of a host's name.
func (option BucketOption) Transient() bool {
	return option.Class == source.ClassPlain && !option.Costs && (option.Type != source.OptionString || option.Pattern != "")
}

// Record is the Bucket's identity and settings in their stored form. A
// public Bucket has no credentials to state: anonymous is refused beside the
// name of one or a cloud account, and for a protocol that needs one.
func (bucket NewBucket) Record() (BucketRecord, error) {
	record, err := bucket.address()
	if err != nil {
		return BucketRecord{}, err
	}

	record.Anonymous = bucket.Anonymous != nil && *bucket.Anonymous
	if !record.Anonymous {
		return record, nil
	}
	protocol, _ := ProtocolOf(record.Provider)
	if !protocol.Anonymous {
		return BucketRecord{}, NoAnonymousReads(protocol)
	}
	if protocol.credentialed(record.Options) || record.CloudAccount != nil {
		return BucketRecord{}, invalidBucketMember("anonymous", "is not taken by a Bucket with a profile or a cloud account, whose credentials it would not use")
	}
	return record, nil
}

// root validates the description and tags to write on the Bucket's root and
// returns them trimmed. Tag keys are checked as a path's are, in key
// order: a key outside the key grammar or in Varve's namespace is refused.
func (bucket NewBucket) root() (*string, map[string]string, error) {
	var description *string
	if bucket.Description != nil {
		cleaned, err := cleanDescription(*bucket.Description)
		if err != nil {
			return nil, nil, invalidBucketMember("description", "is empty, holds U+0000 or is not UTF-8")
		}
		description = &cleaned
	}

	tags := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(bucket.Tags)) {
		if err := checkWriteKey(key); err != nil {
			return nil, nil, err
		}
		value, err := cleanTagValue(bucket.Tags[key])
		if err != nil {
			return nil, nil, atField(err, "tags."+key)
		}
		tags[key] = value
	}

	return description, tags, nil
}

// bucketMember is one member of a request for a Bucket already recorded:
// whether the request states it, and whether it equals the recorded value.
type bucketMember struct {
	name   string
	stated bool
	equal  bool
}

// repeatConflict is STORAGE_CONFLICT for the first member the request
// states that differs from the Bucket recorded, nil when none does.
// An S3 lookup repeat also compares the effective anonymous value.
// The members are taken in the contract's order: slug, description,
// live_listing, inventory_retention, cloud_account_id, anonymous, the
// options by name, the pricing settings, then tags in ascending order
// of their keys' bytes. The members of a Bucket's identity are equal,
// since the Bucket was found by them.
func (bucket NewBucket) repeatConflict(given BucketRecord, description *string, tags map[string]string, attributes map[string]AttributeValue, recorded Resource) error {
	stored := *recorded.Bucket
	compareAnonymous := bucket.Anonymous != nil || (given.Provider == BucketProviderS3 && bucket.LookupLocation)
	members := []bucketMember{
		{"slug", bucket.Slug != nil, given.Slug == stored.Slug},
		{"description", description != nil, sameValue(description, recorded.Description)},
		{"live_listing", bucket.LiveListing != nil, given.LiveListing == stored.LiveListing},
		{"inventory_retention", bucket.InventoryRetention != nil, given.InventoryRetention == stored.InventoryRetention},
		{"cloud_account_id", bucket.CloudAccount != nil, sameValue(given.CloudAccount, stored.CloudAccount)},
		{"anonymous", compareAnonymous, given.Anonymous == stored.Anonymous},
		{"reader", bucket.Reader != nil, given.Reader == stored.Reader},
	}
	protocol, _ := ProtocolOf(stored.Provider)
	for _, name := range slices.Sorted(maps.Keys(bucket.Options)) {
		members = append(members, bucketMember{"options." + name, true, sameOption(protocol, name, given.Options[name], stored.Options[name])})
	}
	for _, member := range given.Pricing.members(stored.Pricing) {
		members = append(members, bucketMember{"pricing_settings." + member.name, member.stated, member.equal})
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value, ok := recorded.Tags[key]
		members = append(members, bucketMember{"tags." + key, true, ok && value == tags[key]})
	}
	recordedAttrs := recorded.Attributes
	if recordedAttrs == nil {
		recordedAttrs = stored.Attributes
	}
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		value, ok := recordedAttrs[key]
		members = append(members, bucketMember{"attributes." + key, true, ok && attributeValuesEqual(value, attributes[key])})
	}

	for _, member := range members {
		if member.stated && !member.equal {
			id := recorded.ID().String()
			return apierr.New(apierr.CodeStorageConflict, fmt.Sprintf("the Bucket %s is recorded with another %s; a change is made with the patch", stored.Slug, member.name), map[string]any{
				"storage_id": id,
				"slug":       stored.Slug,
				"field":      member.name,
			})
		}
	}

	return nil
}

// sameOption reports whether two values of an option are the same, "" being
// none stated, which for a bool is false.
func sameOption(protocol BucketProtocol, name, left, right string) bool {
	if option, _ := protocol.Option(name); option.Type == source.OptionBool {
		left, right = cmp.Or(left, "false"), cmp.Or(right, "false")
	}
	return left == right
}

// sameValue reports whether two optional values are both absent or equal.
func sameValue[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == right
	}

	return *left == *right
}

func cloneValue(value *extid.Payload) *extid.Payload {
	if value == nil {
		return nil
	}

	copied := *value
	return &copied
}
