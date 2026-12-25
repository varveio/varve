// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// The settings a record stores as one JSON object beside a Bucket's or a
// cloud account's identity. Every record of a storage service writes and
// reads them here, so that one reads what another wrote.

// bucketSettings is the JSON object a Bucket's binding stores in its settings
// column: everything about the Bucket that the database neither enforces nor
// looks a row up by. An absent key is no value; no key is ever null.
type bucketSettings struct {
	Region       *string  `json:"region,omitempty"`
	EndpointURL  *string  `json:"endpoint_url,omitempty"`
	UsePathStyle *bool    `json:"use_path_style,omitempty"`
	AWSProfile   *string  `json:"aws_profile,omitempty"`
	LocationType *string  `json:"location_type,omitempty"`
	DualRegions  []string `json:"dual_regions,omitempty"`
	AccountKind  *string  `json:"account_kind,omitempty"`
	Redundancy   *string  `json:"redundancy,omitempty"`
	// Anonymous is stored only when true: the Bucket is read without
	// credentials.
	Anonymous bool `json:"anonymous,omitempty"`
}

// EncodeBucketSettings is record's settings as the stored JSON object. It
// refuses a provider this binary does not know, which a record may hold,
// and settings a read of the Bucket would reject, so nothing is stored
// that cannot be read back, and an endpoint that is not in its normalized form
// or a namespace its provider and endpoint do not give, so one real bucket has
// one identity (ValidStoredBucket).
func EncodeBucketSettings(record BucketRecord) ([]byte, error) {
	if !ValidStoredBucket(record) {
		return nil, errors.New("invalid bucket binding")
	}

	return encodeSettings(bucketSettings{
		Region:       record.Region,
		EndpointURL:  record.EndpointURL,
		UsePathStyle: record.UsePathStyle,
		AWSProfile:   record.AWSProfile,
		LocationType: record.LocationType,
		DualRegions:  record.DualRegions,
		AccountKind:  record.AccountKind,
		Redundancy:   record.Redundancy,
		Anonymous:    record.Anonymous,
	})
}

// DecodeBucketSettings reads a Bucket's stored settings into record, whose
// provider says which it can have, and leaves its other members alone. It
// refuses ones a Bucket of a provider this binary knows cannot have
// (validBucketSettings). A setting this binary does not know, which a
// newer binary wrote, is passed over, and record.UnreadSettings reports
// it. Of a Bucket of any other provider it reads only whether it is read
// anonymously, the one setting every Bucket has.
func DecodeBucketSettings(record *BucketRecord, stored []byte) error {
	if !record.Provider.Known() {
		var settings struct {
			Anonymous bool `json:"anonymous"`
		}
		if _, err := decodeSettings(stored, &settings); err != nil {
			return fmt.Errorf("database contains invalid bucket settings: %w", err)
		}
		record.Anonymous = settings.Anonymous
		return nil
	}

	var settings bucketSettings
	unread, err := decodeSettings(stored, &settings)
	if err != nil {
		return fmt.Errorf("database contains invalid bucket settings: %w", err)
	}
	if !validBucketSettings(record.Provider, settings) {
		return errors.New("database contains invalid bucket binding")
	}

	record.Region = settings.Region
	record.EndpointURL = settings.EndpointURL
	record.UsePathStyle = settings.UsePathStyle
	record.AWSProfile = settings.AWSProfile
	record.LocationType = settings.LocationType
	record.DualRegions = settings.DualRegions
	record.AccountKind = settings.AccountKind
	record.Redundancy = settings.Redundancy
	record.Anonymous = settings.Anonymous
	record.UnreadSettings = unread
	return nil
}

// validBucketSettings reports whether stored settings are ones a Bucket of
// provider can have: an S3 Bucket has a region and a path style and no GCS
// location, and a GCS Bucket has no S3 setting and a region and location type
// together, with two regions named only by a dual-region. Azure pricing is
// stored as a complete set or omitted. It checks the form a setting is
// stored in, not that the add rule would admit its value.
func validBucketSettings(provider BucketProvider, settings bucketSettings) bool {
	if provider == BucketProviderAzure {
		if settings.EndpointURL != nil || settings.UsePathStyle != nil || settings.AWSProfile != nil || settings.LocationType != nil || settings.DualRegions != nil {
			return false
		}
		if settings.Region == nil && settings.AccountKind == nil && settings.Redundancy == nil {
			return true
		}

		return settings.Region != nil && settings.AccountKind != nil && settings.Redundancy != nil &&
			CanonicalAzurePricing(*settings.Region, *settings.AccountKind, *settings.Redundancy)
	}
	if settings.AccountKind != nil || settings.Redundancy != nil {
		return false
	}
	if provider == BucketProviderS3 {
		return settings.Region != nil && settings.UsePathStyle != nil && settings.LocationType == nil && settings.DualRegions == nil
	}
	if settings.EndpointURL != nil || settings.UsePathStyle != nil || settings.AWSProfile != nil {
		return false
	}
	if (settings.Region == nil) != (settings.LocationType == nil) {
		return false
	}

	return settings.DualRegions == nil || len(settings.DualRegions) == 2 && settings.LocationType != nil && *settings.LocationType == "dual-region"
}

// CloudAccountSettings are the settings a cloud account stores.
type CloudAccountSettings struct {
	AWSProfile *string
}

// cloudAccountSettings is the JSON object a cloud account stores in its
// settings column. An absent key is no value; no key is ever null. A
// decoding error names this type.
type cloudAccountSettings struct {
	AWSProfile *string `json:"aws_profile,omitempty"`
}

// EncodeCloudAccountSettings is settings as the stored JSON object.
func EncodeCloudAccountSettings(settings CloudAccountSettings) ([]byte, error) {
	return encodeSettings(cloudAccountSettings(settings))
}

// DecodeCloudAccountSettings reads a cloud account's stored settings. A
// setting this binary does not know, which a newer binary wrote, is passed
// over, and unread reports it.
func DecodeCloudAccountSettings(stored []byte) (settings CloudAccountSettings, unread bool, err error) {
	var decoded cloudAccountSettings
	unread, err = decodeSettings(stored, &decoded)
	if err != nil {
		return CloudAccountSettings{}, false, fmt.Errorf("database contains invalid cloud account settings: %w", err)
	}

	return CloudAccountSettings(decoded), unread, nil
}

// encodeSettings writes one settings object as JSON text.
func encodeSettings(settings any) ([]byte, error) {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return nil, fmt.Errorf("encode settings: %w", err)
	}

	return encoded, nil
}

// DecodeStoredObject reads one stored JSON object into target, refusing
// anything but an object and anything after it.
func DecodeStoredObject(stored []byte, target any) error {
	text := bytes.TrimLeft(stored, " \t\r\n")
	if len(text) == 0 || text[0] != '{' {
		return errors.New("settings are not a JSON object")
	}

	return json.Unmarshal(text, target)
}

// decodeSettings reads one stored settings object into the struct target
// points to. A key is read only when it is exactly a field's JSON name, as
// this binary writes it; any other key, which a newer binary wrote, is
// passed over, and unread reports it.
func decodeSettings(stored []byte, target any) (unread bool, err error) {
	var fields map[string]json.RawMessage
	if err := DecodeStoredObject(stored, &fields); err != nil {
		return false, err
	}

	declared := settingNames(reflect.TypeOf(target).Elem())
	known := make(map[string]json.RawMessage, len(fields))
	for key, value := range fields {
		if declared[key] {
			known[key] = value
		} else {
			unread = true
		}
	}

	// encoding/json matches a key to a field without regard to case, so
	// only exact names reach it.
	text, err := json.Marshal(known)
	if err != nil {
		return false, err
	}

	return unread, json.Unmarshal(text, target)
}

// settingNames are the JSON names of the fields of the struct settings.
func settingNames(settings reflect.Type) map[string]bool {
	names := make(map[string]bool, settings.NumField())
	for i := range settings.NumField() {
		name, _, _ := strings.Cut(settings.Field(i).Tag.Get("json"), ",")
		names[name] = true
	}

	return names
}
