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
	"github.com/varveio/varve/internal/objprice"
)

// NewBucket is a Bucket that createStorage adds, as the request states it.
// A nil member was not stated: a new Bucket takes its default for it, and a
// repeat does not compare it.
type NewBucket struct {
	Provider BucketProvider
	// Name is the bucket's name, or an Azure container's.
	Name string
	// StorageAccount is an Azure container's storage account, "" for S3 and
	// GCS.
	StorageAccount string

	Slug        *string
	Description *string
	// Tags are written on the Bucket's root; nil and empty state none.
	Tags        map[string]string
	LiveListing *bool
	// InventoryRetention is the new Bucket's; nil takes RetentionTwo.
	InventoryRetention *InventoryRetention
	CloudAccount       *extid.Payload
	// Anonymous records the Bucket as public, read without credentials.
	Anonymous *bool
	// Reader is where the Bucket is read; nil takes the server's default
	// (Placement.DefaultBucketReader).
	Reader *BucketReader

	// Region is an S3 bucket's region, a GCS bucket's location, or the
	// region an Azure container is priced at.
	Region        *string
	EndpointURL   *string
	PathStyle     *bool
	AWSProfile    *string
	LocationType  *string
	DataLocations []string
	AccountKind   *string
	Redundancy    *string

	// LookupLocation requests a read of location settings with the server client.
	LookupLocation bool
}

// BucketAddition is one Bucket for the repository to add, with what is
// written on its root.
type BucketAddition struct {
	// Record is the new Bucket, its ID, slug and times set.
	Record      BucketRecord
	Description *string
	Tags        map[string]string

	// Repeat judges the Bucket the record already holds at Record's
	// identity; that Bucket is answered as it is unless Repeat refuses it.
	// Admit refuses a Bucket the record does not hold yet before it is
	// added. Both run inside the repository's transaction and must not call
	// the repository.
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
		bucket.Region, bucket.LocationType, bucket.DataLocations = nil, nil, nil
	}
	record, err := bucket.binding()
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
			bucket.Region, bucket.LocationType, bucket.DataLocations = location.Region, location.LocationType, location.DualRegions
			record, err = bucket.binding()
			if err != nil {
				return Resource{}, false, false, BucketUnreachable(storageID, &BucketUnreachableError{Reason: "network", Err: err})
			}
		}
	}

	record.ID, record.Slug, record.CreatedAt, record.UpdatedAt = id, slug, now, now
	record.LiveListing = bucket.LiveListing == nil || *bucket.LiveListing
	record.InventoryRetention = RetentionOrDefault(bucket.InventoryRetention)
	record.Reader = reader

	resource, created, err := s.repository.AddBucket(ctx, BucketAddition{
		Record:      record,
		Description: description,
		Tags:        tags,
		Repeat: func(recorded Resource) error {
			return bucket.repeatConflict(record, description, tags, recorded)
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
	if record.EndpointURL != nil {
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

// invalidBucketFlag is INVALID_REQUEST for the one request member at fault
// that the command line gives by flag: the message names flag, as a person
// types it, and details.field the member.
func invalidBucketFlag(field, flag, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, flag+" "+problem, map[string]any{"field": field})
}

// NewPublicBucketRecord constructs the validated transient BucketRecord of
// a provider Bucket that no record holds, read without credentials: the
// Bucket name, or an Azure container in storageAccount, and an S3 Bucket's
// region, "" for none. The record is anonymous, lists live, is named by its
// URI (BucketURI) and restricts access to the provider service
// (BucketRecord.PublicEndpoint).
func NewPublicBucketRecord(provider BucketProvider, storageAccount, name, region string) (BucketRecord, error) {
	bucket := NewBucket{Provider: provider, StorageAccount: storageAccount, Name: name, Anonymous: new(true)}
	if region != "" {
		bucket.Region = &region
	}
	record, err := bucket.binding()
	if err != nil {
		return BucketRecord{}, err
	}
	record.LiveListing = true
	record.Slug = BucketURI(record)
	record.publicEndpoint = true
	return record, nil
}

// binding validates the provider's members and returns the Bucket's
// identity and settings in their stored form. A public Bucket has no
// credentials to state: anonymous is refused beside a profile or a cloud
// account.
func (bucket NewBucket) binding() (BucketRecord, error) {
	protocol, known := ProtocolOf(bucket.Provider)
	if !known {
		return BucketRecord{}, fmt.Errorf("unknown bucket provider %q", bucket.Provider)
	}
	record, err := protocol.binding(bucket)
	if err != nil {
		return BucketRecord{}, err
	}

	record.Anonymous = bucket.Anonymous != nil && *bucket.Anonymous
	if record.Anonymous && (record.AWSProfile != nil || record.CloudAccount != nil) {
		return BucketRecord{}, invalidBucketMember("anonymous", "is not taken by a Bucket with a profile or a cloud account, whose credentials it would not use")
	}
	return record, nil
}

func (bucket NewBucket) s3Binding() (BucketRecord, error) {
	if validateBucketName(bucket.Name) != nil {
		return BucketRecord{}, invalidBucketMember("settings.bucket", "is not a bucket name")
	}
	if bucket.Region == nil || validateBucketRegion(*bucket.Region) != nil {
		return BucketRecord{}, invalidBucketMember("settings.region", "is not a region: letters, digits and '-'")
	}
	if bucket.AWSProfile != nil && validateAWSProfile(*bucket.AWSProfile) != nil {
		return BucketRecord{}, invalidBucketMember("settings.profile", "is not a profile name")
	}

	record := BucketRecord{
		Provider:     BucketProviderS3,
		Name:         bucket.Name,
		Region:       cloneString(bucket.Region),
		AWSProfile:   cloneString(bucket.AWSProfile),
		CloudAccount: cloneValue(bucket.CloudAccount),
	}
	if bucket.EndpointURL != nil {
		endpoint, err := normalizeBucketEndpoint(*bucket.EndpointURL)
		if err != nil {
			return BucketRecord{}, invalidBucketMember("settings.endpoint_url", "is not an endpoint: "+err.Error())
		}
		record.EndpointURL = &endpoint
	}

	// Left out, path style is the default of the endpoint: in the URL path
	// for http to a host that is not loopback, so a signed request goes to
	// the host the user gave and not to one named after the bucket.
	pathStyle := record.EndpointURL != nil && plainHTTPToRemoteHost(*record.EndpointURL)
	if bucket.PathStyle != nil {
		pathStyle = *bucket.PathStyle
	}
	record.UsePathStyle = &pathStyle

	record.Namespace = s3Namespace(record.EndpointURL, record.Region)

	return record, nil
}

func (bucket NewBucket) gcsBinding() (BucketRecord, error) {
	if validateBucketName(bucket.Name) != nil {
		return BucketRecord{}, invalidBucketMember("settings.bucket", "is not a bucket name")
	}

	record := BucketRecord{
		Provider:     BucketProviderGCS,
		Namespace:    "gcs",
		Name:         bucket.Name,
		CloudAccount: cloneValue(bucket.CloudAccount),
	}
	if bucket.Region != nil && bucket.LocationType == nil {
		return BucketRecord{}, invalidBucketMember("settings.location_type", `is needed with "settings.location": region, dual-region or multi-region`)
	}
	if bucket.Region == nil && bucket.LocationType != nil {
		return BucketRecord{}, invalidBucketMember("settings.location_type", `needs "settings.location"`)
	}
	if bucket.Region == nil {
		if bucket.DataLocations != nil {
			return BucketRecord{}, invalidBucketFlag("settings.data_locations", "--gcs-data-location", "is given only with a dual-region location")
		}
		return record, nil
	}

	if validateBucketRegion(*bucket.Region) != nil {
		return BucketRecord{}, invalidBucketFlag("settings.location", "--gcs-location", "is not a location: letters, digits and '-'")
	}
	switch strings.ToLower(*bucket.LocationType) {
	case objprice.GCSLocationRegion, objprice.GCSLocationDualRegion, objprice.GCSLocationMultiRegion:
	default:
		return BucketRecord{}, invalidBucketFlag("settings.location_type", "--gcs-location-type", "is not region, dual-region or multi-region")
	}
	location, err := NormalizeGCSLocation(BucketLocation{Region: bucket.Region, LocationType: bucket.LocationType, DualRegions: bucket.DataLocations})
	if err != nil {
		// The location and its type are valid, so what is refused is the
		// regions it names.
		return BucketRecord{}, invalidBucketFlag("settings.data_locations", "--gcs-data-location", "does not fit the location: "+err.Error())
	}
	record.Region, record.LocationType, record.DualRegions = location.Region, location.LocationType, location.DualRegions

	return record, nil
}

func (bucket NewBucket) azureBinding() (BucketRecord, error) {
	if !ValidAzureStorageAccount(bucket.StorageAccount) {
		return BucketRecord{}, invalidBucketMember("settings.storage_account", "is not a storage account: 3 to 24 lowercase letters and digits")
	}
	if !ValidAzureContainerName(bucket.Name) {
		return BucketRecord{}, invalidBucketMember("settings.container", "is not a container name")
	}

	record := BucketRecord{
		Provider:     BucketProviderAzure,
		Namespace:    bucket.StorageAccount,
		Name:         bucket.Name,
		CloudAccount: cloneValue(bucket.CloudAccount),
	}
	if bucket.Region == nil && bucket.AccountKind == nil && bucket.Redundancy == nil {
		return record, nil
	}

	for _, member := range []struct {
		name  string
		flag  string
		value *string
	}{
		{"settings.region", "--azure-region", bucket.Region},
		{"settings.account_kind", "--azure-account-kind", bucket.AccountKind},
		{"settings.redundancy", "--azure-redundancy", bucket.Redundancy},
	} {
		if member.value == nil {
			return BucketRecord{}, invalidBucketFlag(member.name, member.flag, "is given with --azure-region, --azure-account-kind and --azure-redundancy, all three together")
		}
	}
	if validateBucketRegion(*bucket.Region) != nil {
		return BucketRecord{}, invalidBucketFlag("settings.region", "--azure-region", "is not a region: letters, digits and '-'")
	}
	if *bucket.AccountKind != objprice.AzureStorageV2 && *bucket.AccountKind != objprice.AzureBlobStorage {
		return BucketRecord{}, invalidBucketFlag("settings.account_kind", "--azure-account-kind", "is not StorageV2 or BlobStorage")
	}
	if !slices.Contains(azureRedundancies, *bucket.Redundancy) {
		return BucketRecord{}, invalidBucketFlag("settings.redundancy", "--azure-redundancy", "is not LRS, ZRS, GRS, RA-GRS, GZRS or RA-GZRS")
	}
	region := strings.ToLower(*bucket.Region)
	record.Region, record.AccountKind, record.Redundancy = &region, cloneString(bucket.AccountKind), cloneString(bucket.Redundancy)

	return record, nil
}

// identityBinding is the binding of a protocol whose Buckets have no
// settings beyond their identity (protocolRules): the bucket's name, and
// the namespace before it when its address holds one, each refused as its
// own member when it is no bucket name. A namespace not in the address is
// the protocol's stored code.
func (bucket NewBucket) identityBinding(protocol BucketProtocol) (BucketRecord, error) {
	if validateBucketName(bucket.Name) != nil {
		return BucketRecord{}, invalidBucketMember("settings."+protocol.identity[len(protocol.identity)-1], "is not a bucket name")
	}

	namespace := string(protocol.Provider)
	if protocol.NamespaceInAddress {
		if validateBucketName(bucket.StorageAccount) != nil {
			return BucketRecord{}, invalidBucketMember("settings."+protocol.identity[0], "is not a namespace name")
		}
		namespace = bucket.StorageAccount
	}

	return BucketRecord{
		Provider:     protocol.Provider,
		Namespace:    namespace,
		Name:         bucket.Name,
		CloudAccount: cloneValue(bucket.CloudAccount),
	}, nil
}

// CanonicalAzurePricing reports whether an Azure container's pricing
// settings are valid and in the form azureBinding stores them, the region
// lowercase.
func CanonicalAzurePricing(region, accountKind, redundancy string) bool {
	return validateBucketRegion(region) == nil && region == strings.ToLower(region) &&
		(accountKind == objprice.AzureStorageV2 || accountKind == objprice.AzureBlobStorage) &&
		slices.Contains(azureRedundancies, redundancy)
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
		value := strings.TrimSpace(bucket.Tags[key])
		if value == "" || strings.ContainsRune(value, '\x00') {
			return nil, nil, invalidBucketMember("tags."+key, "is empty or holds U+0000")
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
// provider's members in their schema's order, then tags in ascending order
// of their keys' bytes. The members of a Bucket's identity are equal,
// since the Bucket was found by them.
func (bucket NewBucket) repeatConflict(given BucketRecord, description *string, tags map[string]string, recorded Resource) error {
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
	protocol, _ := ProtocolOf(given.Provider)
	for _, member := range protocol.settings(bucket, given, stored) {
		member.name = "settings." + member.name
		members = append(members, member)
	}
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		value, ok := recorded.Tags[key]
		members = append(members, bucketMember{"tags." + key, true, ok && value == tags[key]})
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

// s3Settings are an S3 Bucket's setting members, in their schema's order.
func (bucket NewBucket) s3Settings(given, stored BucketRecord) []bucketMember {
	return []bucketMember{
		{"region", true, sameValue(given.Region, stored.Region)},
		{"path_style", bucket.PathStyle != nil, sameValue(given.UsePathStyle, stored.UsePathStyle)},
		{"profile", bucket.AWSProfile != nil, sameValue(given.AWSProfile, stored.AWSProfile)},
	}
}

// gcsSettings are a GCS Bucket's setting members, in their schema's order.
func (bucket NewBucket) gcsSettings(given, stored BucketRecord) []bucketMember {
	return []bucketMember{
		{"location", bucket.Region != nil, sameValue(given.Region, stored.Region)},
		{"location_type", bucket.LocationType != nil, sameValue(given.LocationType, stored.LocationType)},
		{"data_locations", bucket.DataLocations != nil, slices.Equal(given.DualRegions, stored.DualRegions)},
	}
}

// azureSettings are an Azure container's setting members, in their
// schema's order.
func (bucket NewBucket) azureSettings(given, stored BucketRecord) []bucketMember {
	return []bucketMember{
		{"region", bucket.Region != nil, sameValue(given.Region, stored.Region)},
		{"account_kind", bucket.AccountKind != nil, sameValue(given.AccountKind, stored.AccountKind)},
		{"redundancy", bucket.Redundancy != nil, sameValue(given.Redundancy, stored.Redundancy)},
	}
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
