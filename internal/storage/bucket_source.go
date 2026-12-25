// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"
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
// for a Bucket recorded so, the options hold no profile. It is an error for a
// provider without a source rule.
func (record BucketRecord) Source(anonymous bool, emulator string) (address string, options source.Options, err error) {
	rules, found := bucketRules[record.Provider]
	if !found {
		return "", source.Options{}, fmt.Errorf("no source for the Bucket provider %q", record.Provider)
	}
	options, err = rules.source(record, emulator)
	if err != nil {
		return "", source.Options{}, err
	}

	if anonymous || record.Anonymous {
		options.Anonymous, options.S3.Profile = true, ""
	}
	return BucketURI(record), options, nil
}

func (record BucketRecord) s3Source(string) (source.Options, error) {
	if record.Region == nil || record.UsePathStyle == nil {
		return source.Options{}, errors.New("S3 Bucket without region or path style")
	}

	options := source.Options{S3: source.S3Options{Region: *record.Region, PathStyle: *record.UsePathStyle}}
	if record.EndpointURL != nil {
		options.Endpoint = *record.EndpointURL
	}
	if profile := record.ReadProfile(); profile != nil {
		options.S3.Profile = *profile
	}
	return options, nil
}

// gcsSource reaches an emulator without credentials, as Google's client
// library does.
func (record BucketRecord) gcsSource(emulator string) (source.Options, error) {
	if emulator == "" || record.PublicEndpoint() {
		return source.Options{}, nil
	}
	return source.Options{Endpoint: gcsEmulatorEndpoint(emulator), Anonymous: true}, nil
}

// azureSource has Swath refuse a walk, before any listing request, of a
// storage account whose namespace is hierarchical or cannot be established
// flat, which Varve does not list.
func (record BucketRecord) azureSource(string) (source.Options, error) {
	return source.Options{Azure: source.AzureOptions{RefuseHNS: true}}, nil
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
