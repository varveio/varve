// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
)

// ParseBucketTarget parses a whole Bucket URI and its text options, expanding
// any registered alias scheme offline via Swath before identity checks and
// validation. An alias that requires reader-side discovery (Pending != nil) is
// refused with INVALID_REQUEST naming the explicit options needed on the API.
func ParseBucketTarget(uri string, options map[string]string) (NewBucket, error) {
	scheme, _, ok := strings.Cut(uri, "://")
	protocol, alias, isAlias := ProtocolOfAlias(scheme)
	if !ok || !isAlias {
		bucket, err := ParseBucketURI(uri)
		if err != nil {
			return NewBucket{}, err
		}
		if len(options) > 0 {
			bucket.Options = maps.Clone(options)
		}
		return bucket, nil
	}

	for _, name := range slices.Sorted(maps.Keys(options)) {
		if _, known := protocol.Option(name); !known {
			return NewBucket{}, invalidOption(name, "is not an option of "+protocol.rules.noun)
		}
	}

	exp, err := source.ExpandAlias(uri, options)
	if err != nil {
		return NewBucket{}, mapAliasExpansionError(err, alias, protocol)
	}
	if exp.Pending != nil {
		return NewBucket{}, pendingAliasError(exp.Pending)
	}

	bucket, err := ParseBucketURI(exp.Address)
	if err != nil {
		return NewBucket{}, err
	}
	bucket.Options = exp.Options
	return bucket, nil
}

// SplitPublicBucketURI splits a Bucket URI and its literal key for a
// public/anonymous read. For an alias scheme, it requires every caller option
// to be transient (plain, zero-cost) and requires source.ExpandAlias to
// complete offline with Pending == nil and PublicSafe == true. The returned
// NewBucket carries an unexported proof of the provider-owned implied endpoint
// so NewPublicBucketRecord admits it while continuing to refuse arbitrary
// endpoint_url values. Key bytes are preserved byte-for-byte.
func SplitPublicBucketURI(uri string, options map[string]string) (bucket NewBucket, path string, aliased bool, err error) {
	scheme, _, ok := strings.Cut(uri, "://")
	protocol, alias, isAlias := ProtocolOfAlias(scheme)
	if !ok || !isAlias {
		bucket, path, err = SplitBucketURI(uri)
		return bucket, path, false, err
	}

	for _, name := range slices.Sorted(maps.Keys(options)) {
		option, known := protocol.Option(name)
		if !known {
			return NewBucket{}, "", true, invalidOption(name, "is not an option of "+protocol.rules.noun)
		}
		if !option.Transient() {
			return NewBucket{}, "", true, invalidOption(name, "is not taken for a Bucket the record does not hold")
		}
	}

	exp, err := source.ExpandAlias(uri, options)
	if err != nil {
		return NewBucket{}, "", true, mapAliasExpansionError(err, alias, protocol)
	}
	if exp.Pending != nil || !exp.PublicSafe {
		return NewBucket{}, "", true, publicAliasError(alias, exp.Pending)
	}

	bucket, path, err = SplitBucketURI(exp.Address)
	if err != nil {
		return NewBucket{}, "", true, err
	}
	bucket.Options = exp.Options
	bucket.publicAliasEndpoint = exp.Options[OptionEndpointURL]
	return bucket, path, true, nil
}

// mapAliasExpansionError translates a Swath ExpandAlias refusal into a
// contract INVALID_REQUEST error without echoing secrets.
func mapAliasExpansionError(err error, alias source.Alias, protocol BucketProtocol) error {
	var optErr *source.OptionError
	if errors.As(err, &optErr) {
		return invalidOption(optErr.Option, "is refused: "+optErr.Err.Error())
	}
	parts := make([]string, len(protocol.Address))
	for i, part := range protocol.Address {
		parts[i] = strings.ToUpper(part.Name)
	}
	return invalidBucketMember("uri", "must be "+alias.Scheme+"://"+strings.Join(parts, "/"))
}

// pendingAliasError refuses an alias URI on the HTTP API when completing it
// requires reader-side environment, profile, or network discovery.
func pendingAliasError(pending *source.AliasLookup) error {
	var message string
	switch pending.Resolution {
	case source.AliasReaderLookup:
		message = fmt.Sprintf(`"uri" %s:// needs an explicit options.region or options.endpoint_url on the API, or use the varve CLI to look up the endpoint on your machine`, pending.Scheme)
	case source.AliasReaderEnv:
		message = fmt.Sprintf(`"uri" %s:// needs an explicit options.endpoint_url on the API, or use the varve CLI to resolve it from your environment`, pending.Scheme)
	default:
		message = fmt.Sprintf(`"uri" %s:// needs explicit options on the API, or use the varve CLI to resolve it on your machine`, pending.Scheme)
	}
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": "uri"})
}

// publicAliasError refuses an alias URI for a stateless anonymous read when no
// offline provider-owned public endpoint is available.
func publicAliasError(alias source.Alias, pending *source.AliasLookup) error {
	var message string
	switch {
	case !alias.Public:
		message = fmt.Sprintf(`"uri" %s:// cannot be read anonymously without adding it: %s has no public endpoint without account settings`, alias.Scheme, alias.Label)
	case pending != nil && pending.Resolution == source.AliasReaderLookup:
		message = fmt.Sprintf(`"uri" %s:// needs an explicit region (options.region or --s3-region) for an anonymous read`, alias.Scheme)
	default:
		message = fmt.Sprintf(`"uri" %s:// cannot be read anonymously without explicit offline options`, alias.Scheme)
	}
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": "uri"})
}
