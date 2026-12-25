// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"
	"maps"
	"net/url"
	"strings"

	"github.com/varveio/swath/source"
)

// GCSEmulatorVariable names the environment variable of the GCS emulator, as
// Google's client library reads it. Swath does not read it.
const GCSEmulatorVariable = "STORAGE_EMULATOR_HOST"

// Source returns the address and options Swath opens the Bucket by, whatever
// for: a live read, a listing, a host check or a location lookup. An emulator,
// the value of GCSEmulatorVariable, takes the place of Google's service for a
// GCS Bucket that is not restricted to it (PublicEndpoint). With anonymous, or
// for a Bucket recorded so, the options name no credential, and a protocol
// that has no reads without one is refused.
func (record BucketRecord) Source(anonymous bool, emulator string) (address string, options source.Options, err error) {
	protocol, known := ProtocolOf(record.Provider)
	if !known {
		return "", source.Options{}, fmt.Errorf("no source for the Bucket provider %q", record.Provider)
	}

	anonymous = anonymous || record.Anonymous
	stored := record.ReadOptions()
	if anonymous {
		if !protocol.Anonymous {
			return "", source.Options{}, errNoAnonymousReads(protocol)
		}
		stored = protocol.PublicOptions(stored)
	}
	if err := protocol.checkRequired(stored); err != nil {
		return "", source.Options{}, err
	}
	options, err = protocol.decode(stored)
	if err != nil {
		return "", source.Options{}, err
	}
	options.Anonymous = anonymous

	// The emulator is reached without credentials, as Google's client
	// library does.
	if record.Provider == BucketProviderGCS && emulator != "" && !record.PublicEndpoint() {
		options.Endpoint, options.Anonymous = gcsEmulatorEndpoint(emulator), true
	}
	return BucketURI(record), options, nil
}

// ReadOptions is the Bucket's options with its cloud account's AWS profile
// when it has none of its own.
func (record BucketRecord) ReadOptions() map[string]string {
	if record.CloudAccountAWSProfile == nil || record.Provider != BucketProviderS3 || record.Options[OptionProfile] != "" {
		return maps.Clone(record.Options)
	}
	return record.WithOption(OptionProfile, *record.CloudAccountAWSProfile).Options
}

// gcsEmulatorEndpoint is the JSON API's base URL at host, a host or URL as
// GCSEmulatorVariable gives it. Swath refuses one that does not parse.
func gcsEmulatorEndpoint(host string) string {
	if !strings.Contains(host, "://") {
		host = "http://" + host
	}
	endpoint, err := url.Parse(host)
	if err != nil {
		return host
	}
	endpoint.Path = "/storage/v1/"
	return endpoint.String()
}
