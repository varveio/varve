// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
)

// The parameters of a signed URL that are or go with its credential: AWS's
// signature versions 4 and 2, Google's, CloudFront's, those of Azure's shared
// access signature, and a token. A signature itself is one with no value too.
var signedParameter = regexp.MustCompile(`(?i)[?#&;]\s*(?:` +
	`(?:sig|x-amz-signature|x-goog-signature)\s*(?:[=?#&;]|$)|` +
	`(?:x-amz-[a-z0-9-]+|x-goog-[a-z0-9-]+|awsaccesskeyid|googleaccessid|key-pair-id|signature|se|sp|sv|sr|token|access_token|delegation)\s*=)`)

// SignedAddress reports whether a typed address has the query of a signed URL,
// after ? or #, percent-encoded or not
// (api/v1/spec/cli/targets-uris.md#refuse-a-signature-in-a-typed-address). An &
// or a ; before the first of these is of the key. Swath refuses such an address
// by the same parameters.
func SignedAddress(address string) bool {
	plain := unescaped(address)
	query := strings.IndexAny(plain, "?#")
	return query >= 0 && signedParameter.MatchString(plain[query:])
}

var (
	// explicitPath is the start of a word that says it is a path: ./, ../ or one
	// slash.
	explicitPath = regexp.MustCompile(`^(?:\.{1,2}/|/[^/])`)

	// A NAME:SECRET@ at the start of a word, and one after two slashes. SECRET may
	// have a / or an @ of its own.
	credentialFirst       = regexp.MustCompile(`(?s)^[^/:]+:.+@`)
	credentialAfterDouble = regexp.MustCompile(`(?s)//[^/:]+:.+@`)
)

// MistypedAddress reports whether word is an address that lost the colon of its
// scheme, or has a credential where a path has none
// (api/v1/spec/cli/targets-uris.md#refuse-an-address-without-its-colon). What
// follows its first start bytes may be a secret. scheme, in lower case, is the one
// to suggest, and is empty where word may have had another. Only a word that reads
// as a local path is one: no HEAD:REST is, nor a word that begins as a path does.
func MistypedAddress(word string) (scheme string, start int, mistyped bool) {
	slash := strings.IndexByte(word, '/')
	if slash < 0 || strings.Contains(word[:slash], ":") || explicitPath.MatchString(word) {
		return "", 0, false
	}

	if first := strings.ToLower(word[:slash]); len(first) > 1 && ReservedSlug(first) {
		start = len(word) - len(strings.TrimLeft(word[slash:], "/"))
		if start-slash >= len("//") {
			return first, start, true
		}
		if credentialFirst.MatchString(word[start:]) {
			return "", start, true
		}
	}
	if found := credentialAfterDouble.FindStringIndex(word); found != nil {
		return "", found[0] + len("//"), true
	}

	return "", 0, false
}

// addressStart is a scheme, its colon and the slashes after it: two, or as many
// as were typed.
var addressStart = regexp.MustCompile(`(?i)^\s*([a-z][a-z0-9+.-]*):([/\\]*)`)

// RedactAddress is a typed word as a message or a detail prints it, with what
// may be a credential masked, and how many of its bytes precede the mask: all of
// them where nothing is masked. In a word that begins with a scheme and ://, it
// masks the user information, or, where that has no @ to end it
// (HidesCredential), all that follows the scheme. A scheme that no storage's slug
// can be (ReservedSlug) counts with any other number of slashes too, as in
// s3:/USER:SECRET@BUCKET; with another word there, or file, the word is a target
// or a path, whose name may have an @. So may the path of an hdfs address without
// an authority, unless a colon is before the @.
//
// It masks all of a MistypedAddress that may be a secret, and the NAME:SECRET@ a
// word begins with where NAME can be no slug or ID, as an access key or an email
// address cannot. That last mask alone keeps no byte, and its word may still be a
// local name.
func RedactAddress(word string) (shown string, kept int) {
	if _, start, mistyped := MistypedAddress(word); mistyped {
		return word[:start] + "[redacted]", start
	}

	match := addressStart.FindStringSubmatchIndex(word)
	if match == nil {
		return redactName(word)
	}
	scheme, slashes, start := strings.ToLower(word[match[2]:match[3]]), word[match[4]:match[5]], match[1]
	if slashes != "//" && scheme == "file" {
		return word, len(word)
	}
	if !strings.HasPrefix(slashes, "//") && (len(scheme) == 1 || !ReservedSlug(scheme)) {
		return redactName(word)
	}

	rest := word[start:]
	authority := rest
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority = rest[:end]
	}
	at := strings.LastIndexByte(authority, '@')
	if scheme == "hdfs" && len(slashes) > len("//") && (at < 0 || !strings.Contains(authority[:at], ":")) {
		return word, len(word)
	}
	if at >= 0 {
		return word[:start] + "[redacted]" + rest[at:], start
	}
	if HidesCredential(scheme, authority) {
		return word[:start] + "[redacted]", start
	}

	return word, len(word)
}

// redactName is RedactAddress for a word that begins with no scheme. A single
// letter may be a drive of Windows, and a name with a separator is a path's.
func redactName(word string) (shown string, kept int) {
	name, rest, _ := strings.Cut(word, ":")
	at := strings.LastIndexByte(rest, '@')
	if at < 0 || len(name) == 1 || strings.ContainsAny(name, `/\`) || slugPattern.MatchString(name) {
		return word, len(word)
	}

	return "[redacted]" + rest[at:], 0
}

// HidesCredential reports whether what is before the first / of an address of
// scheme, in any case, may be or hold a credential without an @ to end it: an @
// that is percent-encoded, or a colon that no port follows, as in a secret that
// has a / of its own. A Bucket's address has no port and no escape, so any colon
// or escape does; a tenant's bucket, s3://TENANT:BUCKET, cannot be told from
// s3://NAME:SECRET. The project of a bq address may have a colon.
func HidesCredential(scheme, authority string) bool {
	scheme = strings.ToLower(scheme)
	if _, _, bucket := ProtocolOrAlias(scheme); bucket {
		return !accessPointARN.MatchString(authority) && (strings.Contains(authority, ":") || percentEscape.MatchString(authority))
	}
	if scheme == "bq" || scheme == "file" || strings.Contains(authority, "@") {
		return false
	}
	plain := unescaped(authority)
	_, port, colon := strings.Cut(plain, ":")
	return strings.Contains(plain, "@") || colon && !strings.HasPrefix(plain, "[") && !portNumber.MatchString(port)
}

var (
	percentEscape = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

	accessPointARN = regexp.MustCompile(`^arn:[a-z0-9-]+:[a-z0-9-]+:[a-z0-9-]*:[0-9]*:[A-Za-z0-9:._-]+$`)

	// TENANT:BUCKET, the bucket of a tenant of Ceph's gateway: what Ceph takes for
	// a tenant, but not the ID of an access key, and a bucket's name, but not a port.
	tenantBucket = regexp.MustCompile(`^([A-Za-z0-9_]{1,64}):([a-z0-9][a-z0-9.-]{1,61}[a-z0-9])$`)
	accessKeyID  = regexp.MustCompile(`^[0-9A-Z]{20}$`)
	portNumber   = regexp.MustCompile(`^[0-9]{1,5}$`)
	amazonHost   = regexp.MustCompile(`(?i)(^|\.)amazonaws\.com(\.cn)?\.?$`)
)

// maxEscapes is how many times over an address may be percent-encoded and still
// be read, as Swath reads one.
const maxEscapes = 8

// unescaped is text with its percent-encoding undone, however often it was
// applied. What is no escape stays.
func unescaped(text string) string {
	for range maxEscapes {
		next := percentEscape.ReplaceAllStringFunc(text, func(escape string) string {
			decoded, _ := hex.DecodeString(escape[1:])
			return string(decoded)
		})
		if next == text {
			break
		}
		text = next
	}
	return text
}

// credentialInAddress refuses an address of which a part may hold a credential
// or a port (HidesCredential), without repeating it.
func (protocol BucketProtocol) credentialInAddress() error {
	return invalidStorageMember("uri", "must be "+protocol.addressForm("")+", without a port, a credential or a percent-encoded character")
}

// tenantNeedsEndpoint is the problem of a tenant's bucket without the endpoint
// of its store (withoutTenants).
const tenantNeedsEndpoint = "names a tenant's bucket, TENANT:BUCKET, which needs the endpoint of the store that has the tenant"

// checkTenant refuses the name of an S3 Bucket that may hold a credential or a
// port. A colon is taken in the name of a tenant's bucket, at the endpoint of a
// store that has tenants.
func checkTenant(bucket BucketRecord) error {
	if bucket.Provider != BucketProviderS3 || !HidesCredential("s3", bucket.Name) {
		return nil
	}
	if !tenantName(bucket.Name) {
		protocol, _ := ProtocolOf(bucket.Provider)
		return protocol.credentialInAddress()
	}
	if withoutTenants(bucket.Endpoint()) {
		return invalidStorageMember("uri", tenantNeedsEndpoint)
	}
	return nil
}

// tenantName reports whether an S3 Bucket's name has the form TENANT:BUCKET.
func tenantName(name string) bool {
	parts := tenantBucket.FindStringSubmatch(name)
	return parts != nil && !accessKeyID.MatchString(parts[1]) && !portNumber.MatchString(parts[2])
}

// withoutTenants reports whether endpoint is none, or one of Amazon's, whose
// store has no tenants.
func withoutTenants(endpoint string) bool {
	address, err := url.Parse(endpoint)
	return err != nil || address.Hostname() == "" || amazonHost.MatchString(address.Hostname())
}
