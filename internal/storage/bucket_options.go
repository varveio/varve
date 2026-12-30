// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/objprice"
)

// The options Varve itself reads, by Swath's names. Every other option only
// passes through it.
const (
	OptionRegion      = "region"
	OptionEndpointURL = "endpoint_url"
	OptionPathStyle   = "path_style"
	OptionProfile     = "profile"
)

// BucketPricing is what only the price of a Bucket's objects depends on, as
// the person who added it stated it. The JSON names are the contract's and
// the record's. A protocol says which members its Buckets have
// (BucketProtocol.Pricing).
type BucketPricing struct {
	// Location, LocationType and DataLocations are a GCS bucket's location:
	// the first two together or neither, and two data locations for a
	// configurable dual-region alone.
	Location      *string  `json:"location,omitempty"`
	LocationType  *string  `json:"location_type,omitempty"`
	DataLocations []string `json:"data_locations,omitempty"`
	// Region, AccountKind and Redundancy price an Azure container's storage
	// account: all three or none.
	Region      *string `json:"region,omitempty"`
	AccountKind *string `json:"account_kind,omitempty"`
	Redundancy  *string `json:"redundancy,omitempty"`
}

// pricingMember is one member of a BucketPricing.
type pricingMember struct {
	name   string
	stated bool
	equal  bool
}

// members are pricing's members in the contract's order, compared with
// other's.
func (pricing BucketPricing) members(other BucketPricing) []pricingMember {
	return []pricingMember{
		{"location", pricing.Location != nil, sameValue(pricing.Location, other.Location)},
		{"location_type", pricing.LocationType != nil, sameValue(pricing.LocationType, other.LocationType)},
		{"data_locations", pricing.DataLocations != nil, slices.Equal(pricing.DataLocations, other.DataLocations)},
		{"region", pricing.Region != nil, sameValue(pricing.Region, other.Region)},
		{"account_kind", pricing.AccountKind != nil, sameValue(pricing.AccountKind, other.AccountKind)},
		{"redundancy", pricing.Redundancy != nil, sameValue(pricing.Redundancy, other.Redundancy)},
	}
}

func (pricing BucketPricing) equal(other BucketPricing) bool {
	return !slices.ContainsFunc(pricing.members(other), func(member pricingMember) bool { return !member.equal })
}

// IsZero reports whether nothing was stated.
func (pricing BucketPricing) IsZero() bool { return pricing.equal(BucketPricing{}) }

// location is a GCS Bucket's location as its price is looked up by.
func (pricing BucketPricing) location() BucketLocation {
	return BucketLocation{Region: pricing.Location, LocationType: pricing.LocationType, DualRegions: pricing.DataLocations}
}

// PriceAt returns pricing with a GCS bucket's location.
func (pricing BucketPricing) PriceAt(location BucketLocation) BucketPricing {
	pricing.Location, pricing.LocationType, pricing.DataLocations = location.Region, location.LocationType, location.DualRegions
	return pricing
}

// Region is the region requests for an S3 Bucket are signed for, "" for a
// Bucket of another protocol.
func (record BucketRecord) Region() string { return record.Options[OptionRegion] }

// Endpoint is the URL of the S3-compatible store a Bucket is at, "" for one
// at its provider's own service.
func (record BucketRecord) Endpoint() string { return record.Options[OptionEndpointURL] }

// Location is where the Bucket's objects are, as far as it is stated: an S3
// Bucket's region, or a GCS Bucket's location.
func (record BucketRecord) Location() *BucketLocation {
	location := record.Pricing.location()
	if region := record.Region(); region != "" {
		location.Region = &region
	}
	return &location
}

// URI is the address of the Bucket to add.
func (bucket NewBucket) URI() string {
	return BucketURI(BucketRecord{Provider: bucket.Provider, Namespace: bucket.Namespace, Name: bucket.Name})
}

// WithOption returns record with one option changed; its other options are
// not shared with the result.
func (record BucketRecord) WithOption(name, value string) BucketRecord {
	record.Options = maps.Clone(record.Options)
	if record.Options == nil {
		record.Options = map[string]string{}
	}
	record.Options[name] = value
	return record
}

// address is the Bucket's identity and settings in their stored form.
// requested says that a request gives them, so that checkCredentialName and
// checkTenant hold.
func (bucket NewBucket) address(requested bool) (BucketRecord, error) {
	protocol, known := ProtocolOf(bucket.Provider)
	if !known {
		return BucketRecord{}, fmt.Errorf("unknown bucket provider %q", bucket.Provider)
	}
	namespace := string(protocol.Provider)
	if protocol.NamespaceInAddress() {
		namespace = bucket.Namespace
	}
	record := BucketRecord{
		Provider:     protocol.Provider,
		Namespace:    namespace,
		Name:         bucket.Name,
		Pricing:      bucket.Pricing,
		CloudAccount: cloneValue(bucket.CloudAccount),
	}
	if err := protocol.checkAddress(record); err != nil {
		return BucketRecord{}, err
	}
	options, err := protocol.checkOptions(bucket.Options, requested)
	if err != nil {
		return BucketRecord{}, err
	}
	record.Options = options
	if requested {
		if err := checkTenant(record); err != nil {
			return BucketRecord{}, err
		}
	}

	for _, member := range record.Pricing.members(BucketPricing{}) {
		if member.stated && !slices.Contains(protocol.Pricing, member.name) {
			return BucketRecord{}, invalidStorageMember("pricing_settings."+member.name, "is not taken by "+protocol.rules.noun)
		}
	}
	if protocol.rules.check != nil {
		if err := protocol.rules.check(&record); err != nil {
			return BucketRecord{}, err
		}
	}
	return record, nil
}

// checkAddress refuses an address part that is no name, or that does not
// match the pattern Swath holds it to.
func (protocol BucketProtocol) checkAddress(record BucketRecord) error {
	parts := []string{record.Name}
	if protocol.NamespaceInAddress() {
		parts = append(strings.Split(record.Namespace, "/"), record.Name)
	}
	if len(parts) != len(protocol.Address) {
		return invalidStorageMember("uri", "must be "+protocol.addressForm(""))
	}
	for i, part := range protocol.Address {
		// A name with a character no name has can hold a credential, as
		// user:password@bucket does, so the refusal does not repeat it.
		if validateBucketName(parts[i]) != nil {
			return invalidStorageMember("uri", "must be "+protocol.addressForm(""))
		}
		if HidesCredential(protocol.Scheme, parts[i]) && protocol.Provider != BucketProviderS3 {
			return protocol.credentialInAddress()
		}
		if part.Pattern != "" && !regexp.MustCompile(part.Pattern).MatchString(parts[i]) {
			return invalidStorageMember("uri", fmt.Sprintf("must be %s, and %q is not a valid %s", protocol.addressForm(""), parts[i], strings.ToLower(part.Label)))
		}
	}
	return nil
}

// addressForm is a URI of the protocol with scheme and its parts named:
// az://ACCOUNT/CONTAINER. An empty scheme uses protocol.Scheme.
func (protocol BucketProtocol) addressForm(scheme string) string {
	if scheme == "" {
		scheme = protocol.Scheme
	}
	parts := make([]string, len(protocol.Address))
	for i, part := range protocol.Address {
		parts[i] = strings.ToUpper(part.Name)
	}
	return scheme + "://" + strings.Join(parts, "/")
}

// checkOptions checks given and returns the options to store. An endpoint is
// stored in its normalized form. requested is as address takes it.
func (protocol BucketProtocol) checkOptions(given map[string]string, requested bool) (map[string]string, error) {
	options := maps.Clone(given)
	for _, name := range slices.Sorted(maps.Keys(options)) {
		if requested {
			if err := protocol.checkCredentialName(name, options[name]); err != nil {
				return nil, err
			}
		}
		value, err := protocol.optionValue(name, options[name])
		if err != nil {
			return nil, err
		}
		options[name] = value
	}
	if err := protocol.checkRequired(options); err != nil {
		return nil, err
	}

	if _, err := protocol.decode(options); err != nil {
		return nil, err
	}
	if len(options) == 0 {
		return nil, nil
	}
	return options, nil
}

// checkRequired refuses options without one a Bucket cannot do without.
func (protocol BucketProtocol) checkRequired(options map[string]string) error {
	for _, option := range protocol.Options {
		if _, stated := options[option.Name]; option.Required && !stated {
			return invalidOption(option.Name, "is needed by "+protocol.rules.noun)
		}
	}
	return nil
}

// TakesOption reports whether value is one the option named name can have.
func (protocol BucketProtocol) TakesOption(name, value string) bool {
	_, err := protocol.optionValue(name, value)
	return err == nil
}

// checkCredentialName refuses a value a request gives the option named name
// when the option names a credential and value is no credentialName. It is a
// rule of requests alone: a name already stored is read as it is, and can be
// replaced or removed.
func (protocol BucketProtocol) checkCredentialName(name, value string) error {
	if option, _ := protocol.Option(name); option.Class == source.ClassCredentialRef && !credentialName(value) {
		return invalidOption(name, notCredentialName)
	}
	return nil
}

// optionValue is value as the option named name stores it, or the refusal of
// an option the protocol does not have or a value it does not take. The name
// of a credential is checked by checkCredentialName.
func (protocol BucketProtocol) optionValue(name, value string) (string, error) {
	option, known := protocol.Option(name)
	if !known {
		return "", invalidOption(name, "is not an option of "+protocol.rules.noun)
	}
	switch option.Class {
	case source.ClassEndpoint:
		endpoint, err := CanonicalEndpoint(value)
		if err != nil {
			return "", invalidOption(name, "is not an endpoint: "+err.Error())
		}
		value = endpoint
	}
	_, err := protocol.decode(map[string]string{name: value})
	return value, err
}

// decode is options, and those Varve sets itself, as Swath takes them.
func (protocol BucketProtocol) decode(options map[string]string) (source.Options, error) {
	all := maps.Clone(options)
	if all == nil {
		all = map[string]string{}
	}
	maps.Copy(all, protocol.rules.set)
	decoded, err := source.DecodeOptions(protocol.Scheme, all)
	var refused *source.OptionError
	if errors.As(err, &refused) {
		return source.Options{}, invalidOption(refused.Option, "is refused: "+refused.Err.Error())
	}
	return decoded, err
}

func invalidOption(name, problem string) error {
	return invalidStorageMember("options."+name, problem)
}

// credentialed reports whether options name a credential.
func (protocol BucketProtocol) credentialed(options map[string]string) bool {
	return slices.ContainsFunc(protocol.Options, func(option BucketOption) bool {
		return option.Class == source.ClassCredentialRef && options[option.Name] != ""
	})
}

// PublicOptions is options without those that name a credential, which a
// read-only server does not show.
func (protocol BucketProtocol) PublicOptions(options map[string]string) map[string]string {
	shown := maps.Clone(options)
	maps.DeleteFunc(shown, func(name, _ string) bool {
		option, known := protocol.Option(name)
		return !known || option.Class == source.ClassCredentialRef
	})
	return shown
}

// OptionValuesToText converts typed wire option values (strings and booleans,
// skipping nil entries) into the text representation Swath and storage use.
func OptionValuesToText(values map[string]any) map[string]string {
	if len(values) == 0 {
		return nil
	}
	text := make(map[string]string, len(values))
	for name, value := range values {
		if value == nil {
			continue
		}
		text[name] = fmt.Sprint(value)
	}
	return text
}

// OptionValuesFromText converts Swath/storage text option values into typed
// wire values (booleans for bool options, strings otherwise) for protocol.
func (protocol BucketProtocol) OptionValuesFromText(options map[string]string) map[string]any {
	values := make(map[string]any, len(options))
	for name, value := range options {
		if option, known := protocol.Option(name); known && option.Type == source.OptionBool {
			values[name] = value == "true"
		} else {
			values[name] = value
		}
	}
	return values
}

// checkS3 writes out the path style of a Bucket at an endpoint, so that a
// later default moves no Bucket.
func checkS3(record *BucketRecord) error {
	if record.Endpoint() != "" && record.Options[OptionPathStyle] == "" {
		*record = record.WithOption(OptionPathStyle, "true")
	}
	record.Namespace = s3Namespace(record.Endpoint(), record.Region())
	return nil
}

func checkGCS(record *BucketRecord) error {
	pricing := record.Pricing
	switch {
	case pricing.Location != nil && pricing.LocationType == nil:
		return invalidStorageMember("pricing_settings.location_type", `is needed with "pricing_settings.location": region, dual-region or multi-region`)
	case pricing.Location == nil && pricing.LocationType != nil:
		return invalidStorageMember("pricing_settings.location_type", `needs "pricing_settings.location"`)
	case pricing.Location == nil && pricing.DataLocations != nil:
		return invalidStorageMember("pricing_settings.data_locations", "is given only with a dual-region location")
	case pricing.Location == nil:
		return nil
	}

	if validateBucketRegion(*pricing.Location) != nil {
		return invalidStorageMember("pricing_settings.location", "is not a location: letters, digits and '-'")
	}
	switch strings.ToLower(*pricing.LocationType) {
	case objprice.GCSLocationRegion, objprice.GCSLocationDualRegion, objprice.GCSLocationMultiRegion:
	default:
		return invalidStorageMember("pricing_settings.location_type", "is not region, dual-region or multi-region")
	}
	location, err := NormalizeGCSLocation(pricing.location())
	if err != nil {
		// The location and its type are valid, so what is refused is the
		// regions it names.
		return invalidStorageMember("pricing_settings.data_locations", "does not fit the location: "+err.Error())
	}
	record.Pricing = pricing.PriceAt(location)
	return nil
}

func checkAzure(record *BucketRecord) error {
	if !validAzureContainerName(record.Name) {
		return invalidStorageMember("uri", "must be az://ACCOUNT/CONTAINER, and "+fmt.Sprintf("%q is not a valid container", record.Name))
	}

	pricing := record.Pricing
	if pricing.Region == nil && pricing.AccountKind == nil && pricing.Redundancy == nil {
		return nil
	}
	for _, member := range pricing.members(BucketPricing{})[3:] {
		if !member.stated {
			return invalidStorageMember("pricing_settings."+member.name, "is given with the region, account kind and redundancy, all three together")
		}
	}
	if validateBucketRegion(*pricing.Region) != nil {
		return invalidStorageMember("pricing_settings.region", "is not a region: letters, digits and '-'")
	}
	if *pricing.AccountKind != objprice.AzureStorageV2 && *pricing.AccountKind != objprice.AzureBlobStorage {
		return invalidStorageMember("pricing_settings.account_kind", "is not StorageV2 or BlobStorage")
	}
	if !slices.Contains(azureRedundancies, *pricing.Redundancy) {
		return invalidStorageMember("pricing_settings.redundancy", "is not LRS, ZRS, GRS, RA-GRS, GZRS or RA-GZRS")
	}
	record.Pricing.Region = new(strings.ToLower(*pricing.Region))
	return nil
}

// NoAnonymousReads is INVALID_REQUEST for an unsigned read of a protocol
// that has none.
func NoAnonymousReads(protocol BucketProtocol) error {
	return apierr.New(apierr.CodeInvalidRequest, `"anonymous" is not taken by `+protocol.rules.noun+": "+protocol.Label+" has no reads without credentials", map[string]any{"field": "anonymous"})
}

// NamesCredential reports whether the option's value names a credential.
func (option BucketOption) NamesCredential() bool { return option.Class == source.ClassCredentialRef }

// An OptionFlag is one command-line flag of an option.
type OptionFlag struct {
	// Name is the flag without its dashes, and Value the placeholder of what
	// it takes, "" for nothing.
	Name  string
	Value string
	Sets  OptionEffect
}

// OptionEffect is what giving an OptionFlag does to its option.
type OptionEffect int

// The effects of an option's flags: the value typed, true, false, or the
// default again.
const (
	OptionSetValue OptionEffect = iota
	OptionSetTrue
	OptionSetFalse
	OptionRemove
)

// AddFlags are the option's flags when a Bucket is added.
func (option BucketOption) AddFlags() []OptionFlag {
	if option.Type == source.OptionBool {
		return []OptionFlag{{Name: option.Flag, Sets: OptionSetTrue}, {Name: "no-" + option.Flag, Sets: OptionSetFalse}}
	}
	words := strings.Split(option.Name, "_")
	return []OptionFlag{{Name: option.Flag, Value: strings.ToUpper(words[len(words)-1]), Sets: OptionSetValue}}
}

// EditFlags are the option's flags when a Bucket is edited: none for one
// that says which Bucket it is.
func (option BucketOption) EditFlags() []OptionFlag {
	flags := option.AddFlags()
	switch {
	case option.Identity:
		return nil
	case option.Required || option.Type == source.OptionBool:
		return flags
	default:
		return append(flags, OptionFlag{Name: "remove-" + option.Flag, Sets: OptionRemove})
	}
}
