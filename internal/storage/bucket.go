// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/objprice"
	"golang.org/x/net/idna"
)

// BucketLocation is where a GCS Bucket keeps its objects: its location, held
// as its region, its location type, and a configurable dual-region's two
// regions. Each is lowercase.
type BucketLocation struct {
	Region       *string
	LocationType *string
	DualRegions  []string
}

// credentialName reports whether value can name a credential of the machine
// that reads: a profile in the AWS shared configuration, or an environment
// variable. It is the contract's AWSProfile, whose pattern counts U+FEFF as
// white space. It is a name only; no credential is read or stored.
func credentialName(value string) bool {
	return utf8.ValidString(value) && value != "" && utf8.RuneCountInString(value) <= 128 && !strings.ContainsFunc(value, func(character rune) bool {
		return unicode.IsSpace(character) || unicode.IsControl(character) || character == '\uFEFF'
	})
}

// notCredentialName is how a refusal of a value that is no credentialName is
// worded after the member.
const notCredentialName = "is not the name of a credential: 1 to 128 characters, without white space or a control character"

// ValidateBucketCloudAccount refuses, with ErrCloudAccountMismatch, a cloud
// account a Bucket cannot belong to: one of another cloud than its
// protocol's (BucketProtocol.Account), any for a protocol on no cloud, and
// any for a Bucket at an endpoint, since one at a custom endpoint is not on
// AWS.
func ValidateBucketCloudAccount(bucket BucketRecord, account CloudAccountRecord) error {
	protocol, known := ProtocolOf(bucket.Provider)
	if known && protocol.Account == "" {
		return cloudAccountMismatch(protocol.rules.noun + " takes no cloud account")
	}
	if want := protocol.Account; account.Provider != want {
		return cloudAccountMismatch(fmt.Sprintf("a %s bucket takes a %s cloud account, and this one is %s", bucket.Provider, want, account.Provider))
	}
	if bucket.Endpoint() != "" {
		return cloudAccountMismatch("a bucket at a custom endpoint is not on AWS and takes no cloud account")
	}

	return nil
}

// cloudAccountMismatch is an ErrCloudAccountMismatch whose text is the
// reason alone, as an invalid request reports it.
type cloudAccountMismatch string

func (reason cloudAccountMismatch) Error() string {
	return string(reason)
}

func (cloudAccountMismatch) Is(target error) bool {
	return target == ErrCloudAccountMismatch
}

// s3Namespace is the scope an S3 Bucket's name is unique in. One with no
// endpoint is named within the AWS partition of its region: `aws-cn` for a
// region that begins `cn-`, `aws-us-gov` for one that begins `us-gov-`, and
// `aws` for any other. One with an endpoint is named within the normalized
// endpoint it was added with.
func s3Namespace(endpoint, region string) string {
	switch {
	case endpoint != "":
		return endpoint
	case strings.HasPrefix(region, "cn-"):
		return "aws-cn"
	case strings.HasPrefix(region, "us-gov-"):
		return "aws-us-gov"
	default:
		return "aws"
	}
}

// NormalizeGCSLocation validates a GCS location and lowercases it, since
// GCS location names are case-insensitive. A location has a region and a
// location type; only a dual-region may name its regions, and then two
// different ones.
func NormalizeGCSLocation(location BucketLocation) (BucketLocation, error) {
	if location.Region == nil || location.LocationType == nil {
		return BucketLocation{}, apierr.New(apierr.CodeInvalidRequest, "a GCS bucket location needs a region and a location type", nil)
	}
	locationType := strings.ToLower(*location.LocationType)
	if locationType != objprice.GCSLocationRegion && locationType != objprice.GCSLocationDualRegion && locationType != objprice.GCSLocationMultiRegion {
		return BucketLocation{}, apierr.New(apierr.CodeInvalidRequest, "bucket location type must be region, dual-region or multi-region", nil)
	}
	if err := validateBucketRegion(*location.Region); err != nil {
		return BucketLocation{}, err
	}
	region := strings.ToLower(*location.Region)
	if location.DualRegions == nil {
		return BucketLocation{Region: &region, LocationType: &locationType}, nil
	}

	if locationType != objprice.GCSLocationDualRegion || len(location.DualRegions) != 2 {
		return BucketLocation{}, apierr.New(apierr.CodeInvalidRequest, "only a dual-region names its regions, and it names two", nil)
	}
	if objprice.GCSPredefinedDualRegion(region) {
		return BucketLocation{}, apierr.New(apierr.CodeInvalidRequest, "a predefined dual-region such as nam4 names no regions; only a configurable dual-region does", nil)
	}
	regions := make([]string, 0, 2)
	for _, value := range location.DualRegions {
		if err := validateBucketRegion(value); err != nil {
			return BucketLocation{}, err
		}
		regions = append(regions, strings.ToLower(value))
	}
	if regions[0] == regions[1] {
		return BucketLocation{}, apierr.New(apierr.CodeInvalidRequest, "a dual-region names two different regions", nil)
	}
	// A pair has no order, so it is kept sorted and compares the same either way.
	slices.Sort(regions)

	return BucketLocation{Region: &region, LocationType: &locationType, DualRegions: regions}, nil
}

func validateBucketName(value string) error {
	if !utf8.ValidString(value) || value == "" || len(value) > 255 || strings.TrimFunc(value, unicode.IsSpace) != value {
		return apierr.New(apierr.CodeInvalidRequest, "invalid bucket name", nil)
	}
	for _, character := range value {
		if character <= 0x1f || character == 0x7f || strings.ContainsRune(`/\?#@`, character) {
			return apierr.New(apierr.CodeInvalidRequest, "invalid bucket name", nil)
		}
	}
	return nil
}

func validateBucketRegion(value string) error {
	if value == "" || len(value) > 128 {
		return apierr.New(apierr.CodeInvalidRequest, "invalid bucket region", nil)
	}
	for _, character := range value {
		if !((character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9') || character == '-') {
			return apierr.New(apierr.CodeInvalidRequest, "invalid bucket region", nil)
		}
	}
	return nil
}

// CanonicalEndpoint normalizes an endpoint URL to the stored form a Bucket
// uses for identity comparison: the scheme and host in lowercase, the
// scheme's own port dropped and the path without a '/' at its end. Its scheme
// is https, or http to whatever host the user names; the scheme is kept, so
// the two are different endpoints. A host that is a link-local or unspecified
// address, or the instance metadata service's IPv6 address, is refused
// whatever the scheme, and so is a numeric host in any form but the canonical
// one.
func CanonicalEndpoint(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" || parsed.User != nil || parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(value, "#") {
		return "", apierr.New(apierr.CodeInvalidRequest, "invalid bucket endpoint URL", nil)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", apierr.New(apierr.CodeInvalidRequest, "invalid bucket endpoint URL", nil)
	}
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return "", apierr.New(apierr.CodeInvalidRequest, "invalid bucket endpoint URL", nil)
	}
	dialed := dialedHostname(hostname)
	if nonCanonicalNumericHost(dialed) {
		return "", apierr.New(apierr.CodeInvalidRequest, "bucket endpoint names a numeric address in a form other than its canonical one", nil)
	}
	if linkLocalOrUnspecified(dialed) {
		return "", apierr.New(apierr.CodeInvalidRequest, "bucket endpoint names a link-local, unspecified or instance metadata address", nil)
	}

	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	host := hostname
	if strings.Contains(hostname, ":") {
		host = "[" + hostname + "]"
	}
	if port != "" {
		host = net.JoinHostPort(hostname, port)
	}

	// Every '/' at the end of the path is dropped, however many there are.
	path := strings.TrimRight(parsed.EscapedPath(), "/")

	return (&url.URL{Scheme: scheme, Host: host}).String() + path, nil
}

// dialedHostname is hostname as Go's HTTP transport dials it: a hostname
// with a character outside ASCII is mapped by the IDNA lookup profile, as
// net/http maps it, so that a fullwidth spelling of an address is checked as
// the address it is dialed as. A hostname the profile refuses is kept as it
// is, as the transport keeps it.
func dialedHostname(hostname string) string {
	outsideASCII := func(character rune) bool { return character >= utf8.RuneSelf }
	if !strings.ContainsFunc(hostname, outsideASCII) {
		return hostname
	}

	mapped, err := idna.Lookup.ToASCII(hostname)
	if err != nil {
		return hostname
	}

	return mapped
}

// awsMetadataIPv6 is the IPv6 address of the AWS instance metadata service.
// It is a unique local address, not a link-local one.
var awsMetadataIPv6 = netip.MustParseAddr("fd00:ec2::254")

// linkLocalOrUnspecified reports whether hostname is a literal address in
// 169.254.0.0/16 or fe80::/10, 0.0.0.0 or ::, or fd00:ec2::254, an IPv4
// address mapped into IPv6 included. Such an address names the machine or
// its link, an instance metadata service among them, not a storage service.
// A name is not resolved.
func linkLocalOrUnspecified(hostname string) bool {
	address, err := netip.ParseAddr(hostname)
	if err != nil {
		return false
	}
	address = address.WithZone("").Unmap()

	return address.IsLinkLocalUnicast() || address.IsUnspecified() || address == awsMetadataIPv6
}

// nonCanonicalNumericHost reports whether hostname is one a resolver or a
// URL parser reads as an IPv4 address but netip.ParseAddr does not:
// 2852039166, 0xa9fea9fe, 0251.0376.0251.0376 or 169.254.169.254. with its
// trailing dot. As the WHATWG URL standard has it, a host whose last label,
// one trailing dot dropped, is a decimal number or 0x and hex digits is an
// IPv4 address.
func nonCanonicalNumericHost(hostname string) bool {
	if _, err := netip.ParseAddr(hostname); err == nil {
		return false
	}

	labels := strings.Split(strings.TrimSuffix(hostname, "."), ".")
	last := labels[len(labels)-1]
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}

	return last != "" && strings.Trim(last, "0123456789") == ""
}

// bucketLocator is a Bucket's derived address: s3://name, gs://name, or
// az://storage-account/container, the form swath records for a listing,
// and empty for a provider this binary does not know, whose address it
// cannot tell.
func bucketLocator(record BucketRecord) string {
	protocol, known := ProtocolOf(record.Provider)
	switch {
	case !known:
		return ""
	case protocol.NamespaceInAddress():
		return protocol.Scheme + "://" + record.Namespace + "/" + record.Name
	default:
		return protocol.Scheme + "://" + record.Name
	}
}

// azureRedundancies are the redundancy options Azure prices block blobs by.
var azureRedundancies = []string{"LRS", "ZRS", "GRS", "RA-GRS", "GZRS", "RA-GZRS"}

var azureContainerPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// validAzureContainerName reports whether value has the form of a container
// name: 3 to 63 lowercase letters, digits and single hyphens, beginning and
// ending with a letter or digit, or one of the service's own containers.
func validAzureContainerName(value string) bool {
	if value == "$root" || value == "$web" || value == "$logs" {
		return true
	}

	return len(value) >= 3 && len(value) <= 63 && azureContainerPattern.MatchString(value)
}

// SplitBucketURI separates the address of a Bucket from its literal key. Key
// bytes are never URL-decoded, path-cleaned or interpreted as an option.
func SplitBucketURI(uri string) (bucket NewBucket, path string, err error) {
	scheme, rest, ok := strings.Cut(uri, "://")
	protocol, known := ProtocolOfScheme(scheme)
	if !ok || !known {
		return NewBucket{}, "", invalidStorageMember("uri", "must begin with "+schemeList())
	}
	parts := strings.SplitN(rest, "/", len(protocol.Address)+1)
	if len(parts) < len(protocol.Address) {
		return NewBucket{}, "", invalidStorageMember("uri", "must be "+protocol.addressForm(""))
	}
	if len(parts) > len(protocol.Address) {
		path = parts[len(protocol.Address)]
		parts = parts[:len(protocol.Address)]
	}
	// A user, a query or a fragment is no part of an address, and can hold a secret.
	if strings.ContainsAny(strings.Join(parts, "/"), "@?#") {
		return NewBucket{}, "", invalidStorageMember("uri", "must be "+protocol.addressForm(""))
	}
	bucket = NewBucket{Provider: protocol.Provider, Name: parts[len(parts)-1], Namespace: strings.Join(parts[:len(parts)-1], "/")}
	return bucket, path, nil
}

// ParseBucketURI reads the address of a whole Bucket. One '/' may end it.
func ParseBucketURI(uri string) (NewBucket, error) {
	bucket, path, err := SplitBucketURI(uri)
	if err == nil && path != "" {
		err = invalidStorageMember("uri", "names a path inside a Bucket; give the Bucket's own address")
	}
	return bucket, err
}

func schemeList() string {
	var schemes []string
	for _, protocol := range bucketProtocols {
		schemes = append(schemes, protocol.Scheme+"://")
	}
	return strings.Join(schemes[:len(schemes)-1], ", ") + " or " + schemes[len(schemes)-1]
}

var awsRegionName = regexp.MustCompile(`^([a-z0-9]+-){2,}[0-9]+$`)

// ValidAWSRegion checks the shape of an AWS region before using it to select
// a provider endpoint, including regions reported by S3 redirects.
func ValidAWSRegion(region string) bool {
	return len(region) <= 63 && awsRegionName.MatchString(region)
}

// BucketPrices returns the price line for a Bucket's recorded settings, nil
// when none applies, as for a provider no card prices (objprice.Lookup).
func BucketPrices(bucket BucketRecord) (*objprice.Prices, error) {
	facts := objprice.BucketFacts{Provider: string(bucket.Provider)}
	switch pricing := bucket.Pricing; bucket.Provider {
	case BucketProviderS3:
		facts.Region = optional(bucket.Region())
		facts.EndpointURL = optional(bucket.Endpoint())
	case BucketProviderGCS:
		facts.Region, facts.LocationType, facts.DualRegions = pricing.Location, pricing.LocationType, pricing.DataLocations
	case BucketProviderAzure:
		facts.Region, facts.AccountKind, facts.Redundancy = pricing.Region, pricing.AccountKind, pricing.Redundancy
		facts.HierarchicalNamespace = bucket.HierarchicalNamespace
		if facts.HierarchicalNamespace == nil && bucket.Options["assume_flat"] == "true" {
			facts.HierarchicalNamespace = new(false)
		}
	}

	return objprice.Lookup(facts)
}

// optional is nil for "".
func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
