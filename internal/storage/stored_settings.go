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

// The settings a record stores as JSON beside a storage's or a cloud
// account's identity. Every record of a storage service writes and
// reads them here, so that one reads what another wrote.

// StoredBucketSettings are a Bucket's settings as its row holds them:
// everything about the Bucket that the database does not look a row up by.
// In both JSON objects an absent key is no value, and no key is ever null.
type StoredBucketSettings struct {
	// Options is the JSON object of the protocol's options, {} for none.
	Options []byte
	// Pricing is the JSON object of the pricing settings, nil for none.
	Pricing []byte
	// Anonymous reports that the Bucket is read without credentials.
	Anonymous bool
}

// EncodeBucketSettings is record's settings as its row holds them. It
// refuses a provider this binary does not know, which a record may hold,
// and settings a read of the Bucket would reject, so nothing is stored
// that cannot be read back, and an endpoint that is not in its normalized form
// or a namespace its provider and endpoint do not give, so one real bucket has
// one identity (ValidStoredBucket).
func EncodeBucketSettings(record BucketRecord) (StoredBucketSettings, error) {
	if !ValidStoredBucket(record) {
		return StoredBucketSettings{}, errors.New("invalid bucket")
	}

	options, err := EncodeStoredOptions(record.Options)
	if err != nil {
		return StoredBucketSettings{}, err
	}
	settings := StoredBucketSettings{Options: options, Anonymous: record.Anonymous}
	if !record.Pricing.IsZero() {
		if settings.Pricing, err = encodeSettings(record.Pricing); err != nil {
			return StoredBucketSettings{}, err
		}
	}
	return settings, nil
}

// EncodeStoredOptions is a storage's options, as text by name, as the
// stored JSON object.
func EncodeStoredOptions(options map[string]string) ([]byte, error) {
	if len(options) == 0 {
		return []byte("{}"), nil
	}
	return encodeSettings(options)
}

// DecodeStoredOptions reads a storage's stored options, nil for none.
func DecodeStoredOptions(stored []byte) (map[string]string, error) {
	var options map[string]string
	if err := DecodeStoredObject(stored, &options); err != nil {
		return nil, fmt.Errorf("database contains invalid options: %w", err)
	}
	if len(options) == 0 {
		return nil, nil
	}
	return options, nil
}

// DecodeBucketSettings reads a Bucket's stored settings into record, whose
// provider says which it can have, and leaves its other members alone. An
// option or a pricing setting this binary does not know, or whose value it
// does not take, which another binary wrote, is left out, but for an
// endpoint, and record.UnreadSettings reports it. Of a Bucket of a provider
// it does not know it reads only whether the Bucket is read anonymously, the
// one setting every Bucket has.
func DecodeBucketSettings(record *BucketRecord, settings StoredBucketSettings) error {
	record.Anonymous = settings.Anonymous
	protocol, known := ProtocolOf(record.Provider)
	if !known {
		return nil
	}

	options, err := DecodeStoredOptions(settings.Options)
	if err != nil {
		return err
	}
	unread := false
	record.Options, record.Pricing = nil, BucketPricing{}
	for name, value := range options {
		if taken, err := protocol.optionValue(name, value); err != nil || taken != value {
			unread = true
			// A Bucket whose endpoint is not read is still not one of the
			// provider's own service, at whose prices it would be shown.
			if _, has := protocol.Option(name); !has || name != OptionEndpointURL {
				continue
			}
		}
		if record.Options == nil {
			record.Options = make(map[string]string, len(options))
		}
		record.Options[name] = value
	}
	if settings.Pricing != nil {
		unreadPricing, err := decodeSettings(settings.Pricing, &record.Pricing)
		if err != nil {
			return fmt.Errorf("database contains invalid bucket pricing settings: %w", err)
		}
		unread = unread || unreadPricing
	}
	if !ValidStoredBucket(*record) {
		unread = true
		record.Pricing = BucketPricing{}
	}
	record.UnreadSettings = unread
	return nil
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
