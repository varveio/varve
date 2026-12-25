// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"
	"slices"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// BucketProtocol is one Bucket protocol this binary knows, described once
// in api/v1/providers and generated into bucketProtocols: the code the
// record stores, the name the contract and the tags give it, the scheme of
// its URI, the cloud its accounts belong to, and the members that say which
// bucket it is. A layer that needs one of these asks ProtocolOf rather than
// spelling the protocol itself.
type BucketProtocol struct {
	// Provider is the code the record stores.
	Provider BucketProvider
	// Name is the contract's name: the request and patch member that holds
	// its settings, the response's protocol and varve.protocol.
	Name string
	// Scheme begins its URI.
	Scheme string
	// Account is the cloud whose accounts a Bucket of it can belong to,
	// "" for a protocol whose Buckets belong to none.
	Account CloudProvider
	// NamespaceInAddress is true when the namespace is part of a Bucket's
	// address, as an Azure container's storage account is: its URI names
	// the namespace before the name, and its listing is given both.
	NamespaceInAddress bool

	// noun names one Bucket of it in a refusal: "an S3 Bucket".
	noun string
	// identity are the settings members that say which bucket it is, the
	// namespace's first when it is in the address, then the name's.
	identity []string
}

// protocolRules are the rules of a protocol whose Buckets have settings
// beyond their identity: binding validates a new Bucket's members of it and
// gives its identity and settings in their stored form, settings are those
// members, unprefixed, in their schema's order, as a repeat compares them,
// and source gives the options Swath opens a Bucket of it by
// (BucketRecord.Source). A protocol it does not list has identityBinding, no
// settings and no source.
type protocolRules struct {
	binding  func(NewBucket) (BucketRecord, error)
	settings func(bucket NewBucket, given, stored BucketRecord) []bucketMember
	source   func(record BucketRecord, emulator string) (source.Options, error)
}

// bucketRules are the rules of each protocol whose Buckets have settings
// beyond their identity.
var bucketRules = map[BucketProvider]protocolRules{
	BucketProviderS3:    {NewBucket.s3Binding, NewBucket.s3Settings, BucketRecord.s3Source},
	BucketProviderGCS:   {NewBucket.gcsBinding, NewBucket.gcsSettings, BucketRecord.gcsSource},
	BucketProviderAzure: {NewBucket.azureBinding, NewBucket.azureSettings, BucketRecord.azureSource},
}

// binding validates bucket's members of the protocol and gives its identity
// and settings in their stored form.
func (protocol BucketProtocol) binding(bucket NewBucket) (BucketRecord, error) {
	if rules, found := bucketRules[protocol.Provider]; found {
		return rules.binding(bucket)
	}
	return bucket.identityBinding(protocol)
}

// settings are the protocol's setting members of bucket, as a repeat
// compares them with stored.
func (protocol BucketProtocol) settings(bucket NewBucket, given, stored BucketRecord) []bucketMember {
	if rules, found := bucketRules[protocol.Provider]; found {
		return rules.settings(bucket, given, stored)
	}
	return nil
}

// IdentityMembers are the settings members that say which bucket a Bucket
// of the protocol is, the namespace's first when it is in the address.
func (protocol BucketProtocol) IdentityMembers() []string {
	return slices.Clone(protocol.identity)
}

// ProtocolOf is the protocol whose stored code is provider, and false for
// a provider this binary does not know.
func ProtocolOf(provider BucketProvider) (BucketProtocol, bool) {
	return protocolWhere(func(protocol BucketProtocol) bool { return protocol.Provider == provider })
}

// ProtocolNamed is the protocol the contract names name, and false for a
// name no protocol this binary knows has.
func ProtocolNamed(name string) (BucketProtocol, bool) {
	return protocolWhere(func(protocol BucketProtocol) bool { return protocol.Name == name })
}

// ProtocolOfScheme is the protocol whose URIs begin scheme://, and false
// for a scheme no protocol this binary knows has.
func ProtocolOfScheme(scheme string) (BucketProtocol, bool) {
	return protocolWhere(func(protocol BucketProtocol) bool { return protocol.Scheme == scheme })
}

// protocolWhere is the first protocol, in the contract's order, that match
// reports true for, and false when none does.
func protocolWhere(match func(BucketProtocol) bool) (BucketProtocol, bool) {
	index := slices.IndexFunc(bucketProtocols, match)
	if index < 0 {
		return BucketProtocol{}, false
	}

	return bucketProtocols[index], true
}

// ValidStoredBucket reports whether record's identity and settings are in
// the form its protocol stores them: adding the Bucket again as it is
// gives the same namespace, name and settings. An S3 bucket with no
// endpoint that the old surface named within `aws`, whatever its region's
// partition, is valid too. Its cloud account and anonymity are not checked.
func ValidStoredBucket(record BucketRecord) bool {
	protocol, known := ProtocolOf(record.Provider)
	if !known {
		return false
	}
	added, err := protocol.binding(newBucketFrom(record))
	if err != nil {
		return false
	}

	legacy := record.Provider == BucketProviderS3 && record.EndpointURL == nil && record.Namespace == "aws"
	added.Anonymous = record.Anonymous

	return (added.Namespace == record.Namespace || legacy) && added.Name == record.Name && SameBucketSettings(added, record)
}

// SameBucketSettings reports whether two records have the same settings and
// cloud account.
func SameBucketSettings(left, right BucketRecord) bool {
	return sameValue(left.Region, right.Region) &&
		sameValue(left.EndpointURL, right.EndpointURL) &&
		sameValue(left.UsePathStyle, right.UsePathStyle) &&
		sameValue(left.LocationType, right.LocationType) &&
		slices.Equal(left.DualRegions, right.DualRegions) &&
		sameValue(left.AccountKind, right.AccountKind) &&
		sameValue(left.Redundancy, right.Redundancy) &&
		sameValue(left.AWSProfile, right.AWSProfile) &&
		left.Anonymous == right.Anonymous &&
		sameValue(left.CloudAccount, right.CloudAccount)
}

// Known reports whether this binary has the code for provider. The schema
// does not close the list, so a record may hold another value, written by a
// newer binary of the same schema version; such a Bucket is read and shown
// with its provider as stored and no URI, a listing of it is refused with
// ProviderNotListable and a change to it with UnknownProvider. Nothing
// writes a provider this reports unknown.
func (provider BucketProvider) Known() bool {
	_, known := ProtocolOf(provider)
	return known
}

// Known reports whether this binary has the code for provider, as
// BucketProvider.Known does for a Bucket's.
func (provider CloudProvider) Known() bool {
	switch provider {
	case CloudProviderAWS, CloudProviderGCP, CloudProviderAzure:
		return true
	default:
		return false
	}
}

// ProviderName is provider by the name the contract gives it, which the
// wire and varve.protocol carry, and a provider this binary does not know
// as it is stored.
func ProviderName(provider BucketProvider) string {
	if protocol, known := ProtocolOf(provider); known {
		return protocol.Name
	}
	return string(provider)
}

// UnknownProvider is INVALID_REQUEST for a change to a Bucket or a cloud
// account of a provider this binary does not know, naming the provider as
// stored. It is raised before anything of the record is written again.
func UnknownProvider(provider string) error {
	return apierr.New(apierr.CodeInvalidRequest, unknownProviderMessage(provider), nil)
}

// UnreadSettings is INVALID_REQUEST for a change to a Bucket whose stored
// settings hold one this binary does not know, which writing them again
// would lose.
func UnreadSettings(provider BucketProvider) error {
	return apierr.New(apierr.CodeInvalidRequest, unreadSettingsMessage(provider), nil)
}

// UnreadCloudAccountSettings is INVALID_REQUEST for a change to a cloud
// account whose stored settings hold one this binary does not know, which
// writing them again would lose.
func UnreadCloudAccountSettings(provider CloudProvider) error {
	message := fmt.Sprintf("this varve does not know every setting of this %s cloud account; use the varve that added it", provider)
	return apierr.New(apierr.CodeInvalidRequest, message, nil)
}

// ProviderNotListable is STORAGE_NOT_LISTABLE for a listing of the Bucket
// id, of provider, that this binary has no lister for: the provider is one
// it does not know, or the Bucket has a setting it does not know. It is
// raised before the provider is asked anything.
func ProviderNotListable(id extid.StorageID, provider BucketProvider) error {
	message := unreadSettingsMessage(provider)
	if !provider.Known() {
		message = unknownProviderMessage(string(provider))
	}

	return apierr.New(apierr.CodeStorageNotListable, message, map[string]any{
		"storage_id": id.String(),
		"protocol":   ProviderName(provider),
	})
}

// IsProviderNotListable reports whether err is STORAGE_NOT_LISTABLE, as
// ProviderNotListable's is. A read of a Bucket's inventory asks the
// provider nothing, so it takes this refusal of a provider this binary
// does not know as a Bucket with no listing to read.
func IsProviderNotListable(err error) bool {
	var refusal *apierr.Error
	return errors.As(err, &refusal) && refusal.Code() == apierr.CodeStorageNotListable
}

func unknownProviderMessage(provider string) string {
	return fmt.Sprintf("this varve does not know the provider %q; use the varve that added it", provider)
}

func unreadSettingsMessage(provider BucketProvider) string {
	return fmt.Sprintf("this varve does not know every setting of this %s Bucket; use the varve that added it", ProviderName(provider))
}
