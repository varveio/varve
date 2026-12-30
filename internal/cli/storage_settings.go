// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// bucketRecord is a Bucket the server answered as this command reads it. ok
// is false for a Filesystem, and for a Bucket this varve does not know the
// protocol or an option of, whose record holds only its provider and name.
func bucketRecord(shown apiv1.Storage) (record storage.BucketRecord, ok bool) {
	if shown.Kind != apiv1.StorageKindBucket {
		return storage.BucketRecord{}, false
	}
	bucket, err := storage.ParseBucketURI(shown.URI)
	if err != nil {
		return storage.BucketRecord{}, false
	}
	bucket.Options = storage.OptionValuesToText(shown.Options)
	if record, err = bucket.StoredRecord(); err != nil {
		return storage.BucketRecord{Provider: bucket.Provider, Name: bucket.Name}, false
	}
	return record, true
}

// optionOf is the value of a Bucket's option as text, "" when it has none.
func optionOf(shown apiv1.Storage, name string) string {
	if value, stated := shown.Options[name]; stated {
		return fmt.Sprint(value)
	}
	return ""
}

// isProtocol reports whether shown is a Bucket of the protocol.
func isProtocol(shown apiv1.Storage, provider storage.BucketProvider) bool {
	return shown.Protocol != nil && *shown.Protocol == storage.ProviderName(provider)
}

// isDirectoryBucket reports whether shown is an S3 directory bucket.
func isDirectoryBucket(shown apiv1.Storage) bool {
	bucket, _ := bucketRecord(shown)
	return storage.IsDirectoryBucket(bucket.Provider, bucket.Name)
}

// optionFlags are the flags that give a Bucket's options, each protocol's
// from its description, and the values typed to them.
type optionFlags struct {
	values map[string]*string
}

// add gives command the flags of every option, those of storage add or, with
// edit, those of storage edit.
func (flags *optionFlags) add(command *cobra.Command, edit bool) {
	flags.values = map[string]*string{}
	eachOptionFlag(edit, func(_ storage.BucketProtocol, option storage.BucketOption, form storage.OptionFlag) {
		if form.Sets != storage.OptionSetValue {
			command.Flags().Bool(form.Name, false, option.Help)
			return
		}
		flags.values[form.Name] = new(string)
		stringFlag(command, flags.values[form.Name], form.Name, "", form.Value, option.Help)
	})
}

// typed are the options the flags typed set, with the flags' effects; nil
// for one to remove.
func (flags *optionFlags) typed(changed func(string) bool, edit bool) apiv1.OptionValues {
	options := apiv1.OptionValues{}
	eachOptionFlag(edit, func(_ storage.BucketProtocol, option storage.BucketOption, form storage.OptionFlag) {
		if !changed(form.Name) {
			return
		}
		switch form.Sets {
		case storage.OptionSetValue:
			options[option.Name] = *flags.values[form.Name]
		case storage.OptionRemove:
			options[option.Name] = nil
		default:
			options[option.Name] = form.Sets == storage.OptionSetTrue
		}
	})
	return options
}

func eachOptionFlag(edit bool, visit func(storage.BucketProtocol, storage.BucketOption, storage.OptionFlag)) {
	for _, protocol := range storage.Protocols() {
		for _, option := range protocol.Options {
			forms := option.AddFlags()
			if edit {
				forms = option.EditFlags()
			}
			for _, form := range forms {
				visit(protocol, option, form)
			}
		}
	}
}

// optionFlagNames are the names of every option's flags.
func optionFlagNames(edit bool) []string {
	var names []string
	eachOptionFlag(edit, func(_ storage.BucketProtocol, _ storage.BucketOption, form storage.OptionFlag) {
		names = append(names, form.Name)
	})
	return names
}

// optionExcludes are the pairs of option flags that exclude each other: the
// two ways one option is given, and --anonymous with one that names a
// credential.
func optionExcludes(edit bool) [][2]string {
	var pairs [][2]string
	for _, protocol := range storage.Protocols() {
		for _, option := range protocol.Options {
			forms := option.AddFlags()
			if edit {
				forms = option.EditFlags()
			}
			if len(forms) == 2 {
				pairs = append(pairs, [2]string{forms[0].Name, forms[1].Name})
			}
			if protocol.Anonymous && option.NamesCredential() && len(forms) > 0 {
				pairs = append(pairs, [2]string{"anonymous", option.Flag})
			}
		}
	}
	return pairs
}

// pricingFlags are the flags that give a Bucket's pricing settings, each with
// the member it gives and the provider whose Buckets take it.
var pricingFlags = []struct {
	name     string
	member   string
	provider storage.BucketProvider
}{
	{"gcs-location", "location", storage.BucketProviderGCS},
	{"gcs-location-type", "location_type", storage.BucketProviderGCS},
	{"gcs-data-location", "data_locations", storage.BucketProviderGCS},
	{"azure-region", "region", storage.BucketProviderAzure},
	{"azure-account-kind", "account_kind", storage.BucketProviderAzure},
	{"azure-redundancy", "redundancy", storage.BucketProviderAzure},
}

// pricingValues are the values of pricingFlags.
type pricingValues struct {
	location      string
	locationType  string
	dataLocations []string
	azureRegion   string
	accountKind   string
	redundancy    string
}

func (given *pricingValues) add(command *cobra.Command) {
	stringFlag(command, &given.location, "gcs-location", "", "LOCATION", "The bucket's location, such as us-central1")
	stringFlag(command, &given.locationType, "gcs-location-type", "", "TYPE", "region, dual-region or multi-region")
	arrayFlag(command, &given.dataLocations, "gcs-data-location", "", "REGION", "One of the two regions of a dual-region")
	stringFlag(command, &given.azureRegion, "azure-region", "", "REGION", "The storage account's region, such as eastus")
	stringFlag(command, &given.accountKind, "azure-account-kind", "", "KIND", "StorageV2 or BlobStorage")
	stringFlag(command, &given.redundancy, "azure-redundancy", "", "REDUNDANCY", "LRS, ZRS, GRS, RA-GRS, GZRS or RA-GZRS")
}

// settings are the pricing settings of a new Bucket, nil when none is typed.
func (given *pricingValues) settings(changed func(string) bool) *apiv1.PricingSettings {
	pricing := apiv1.PricingSettings{}
	if changed("gcs-location") {
		pricing.Location = &given.location
	}
	if changed("gcs-location-type") {
		pricing.LocationType = new(apiv1.GCSLocationType(given.locationType))
	}
	if changed("gcs-data-location") {
		pricing.DataLocations = &given.dataLocations
	}
	if changed("azure-region") {
		pricing.Region = &given.azureRegion
	}
	if changed("azure-account-kind") {
		pricing.AccountKind = new(apiv1.AzureAccountKind(given.accountKind))
	}
	if changed("azure-redundancy") {
		pricing.Redundancy = new(apiv1.AzureRedundancy(given.redundancy))
	}
	if pricing == (apiv1.PricingSettings{}) {
		return nil
	}
	return &pricing
}

// patch is the patch of a Bucket's pricing settings, unset when no flag of
// them is typed.
func (given *pricingValues) patch(changed func(string) bool) wire.Field[apiv1.PricingSettingsPatch] {
	patch, stated := apiv1.PricingSettingsPatch{}, false
	if changed("remove-gcs-location") {
		patch.Location, patch.LocationType, patch.DataLocations = wire.Null[string](), wire.Null[string](), wire.Null[[]string]()
		stated = true
	}
	if changed("remove-azure-pricing") {
		patch.Region, patch.AccountKind, patch.Redundancy = wire.Null[string](), wire.Null[string](), wire.Null[string]()
		stated = true
	}
	text := func(flag, value string, field *wire.Field[string]) {
		if changed(flag) {
			*field, stated = wire.Of(value), true
		}
	}
	text("gcs-location", given.location, &patch.Location)
	text("gcs-location-type", given.locationType, &patch.LocationType)
	text("azure-region", given.azureRegion, &patch.Region)
	text("azure-account-kind", given.accountKind, &patch.AccountKind)
	text("azure-redundancy", given.redundancy, &patch.Redundancy)
	if changed("gcs-data-location") {
		patch.DataLocations, stated = wire.Of(given.dataLocations), true
	}
	if !stated {
		return wire.Field[apiv1.PricingSettingsPatch]{}
	}
	return wire.Of(patch)
}

// settingFlag is the flag of storage add and storage edit that gives a
// member of a request for a Bucket of the protocol, "" for none.
func settingFlag(protocol, field string) string {
	known, _ := storage.ProtocolNamed(protocol)
	if name, isOption := strings.CutPrefix(field, "options."); isOption {
		option, _ := known.Option(name)
		return option.Flag
	}
	member, _ := strings.CutPrefix(field, "pricing_settings.")
	for _, flag := range pricingFlags {
		if flag.provider == known.Provider && flag.member == member {
			return flag.name
		}
	}
	return ""
}

// flagProvider is the provider whose Buckets alone take the flag name of
// storage add or storage edit, "" for a flag of any storage.
func flagProvider(name string, edit bool) storage.BucketProvider {
	var provider storage.BucketProvider
	eachOptionFlag(edit, func(protocol storage.BucketProtocol, _ storage.BucketOption, form storage.OptionFlag) {
		if form.Name == name {
			provider = protocol.Provider
		}
	})
	switch name {
	case "remove-gcs-location":
		return storage.BucketProviderGCS
	case "remove-azure-pricing", "all-containers":
		return storage.BucketProviderAzure
	}
	for _, flag := range pricingFlags {
		if flag.name == name {
			return flag.provider
		}
	}
	return provider
}

// preparedBucketURI is the offline-prepared canonical URI and options for a
// Bucket operand of storage add or storage check, plus any pending alias
// discovery that must run on the CLI machine before the API call.
type preparedBucketURI struct {
	protocol storage.BucketProtocol
	uri      string
	options  apiv1.OptionValues
	pending  *source.AliasLookup
}

// prepareBucketURI validates word and its option flags for protocol (or its
// alias), expanding offline alias defaults and returning any pending
// reader-side lookup to resolve before sending the request.
func prepareBucketURI(protocol storage.BucketProtocol, alias *storage.ProtocolAlias, word string, given apiv1.OptionValues, changed func(string) bool, requireRequired bool) (preparedBucketURI, error) {
	rawScheme := protocol.Scheme
	if alias != nil {
		rawScheme = alias.Scheme
	}
	scheme := rawScheme + "://"
	name, err := uriBucket(word, scheme, len(protocol.Address))
	if err != nil {
		return preparedBucketURI{}, err
	}
	if alias != nil {
		exp, err := source.ExpandAlias(scheme+name, storage.OptionValuesToText(given))
		if err != nil {
			return preparedBucketURI{}, aliasMistake(err, protocol, word)
		}
		if exp.Pending != nil {
			return preparedBucketURI{protocol: protocol, uri: exp.Address, pending: exp.Pending}, nil
		}
		return preparedBucketURI{
			protocol: protocol,
			uri:      exp.Address,
			options:  apiv1.OptionValues(protocol.OptionValuesFromText(exp.Options)),
		}, nil
	}

	if requireRequired {
		for _, option := range protocol.Options {
			if option.Required && !changed(option.Flag) {
				return preparedBucketURI{}, mistakef("%s needs --%s", displayWord(word), option.Flag)
			}
		}
	}
	if region, named := given[storage.OptionRegion].(string); named && protocol.Provider == storage.BucketProviderS3 && !changed("endpoint-url") {
		if err := checkAWSRegion(region); err != nil {
			return preparedBucketURI{}, err
		}
	}
	return preparedBucketURI{protocol: protocol, uri: scheme + name, options: given}, nil
}

// resolve completes any pending reader-side alias discovery on the CLI machine
// and updates p with the canonical URI and merged options.
func (p *preparedBucketURI) resolve(ctx context.Context, anonymous bool) error {
	if p.pending == nil {
		return nil
	}
	address, resolvedOptions, err := resolvePendingAlias(ctx, p.protocol, p.pending, anonymous)
	if err != nil {
		return err
	}
	p.uri = address
	p.options = resolvedOptions
	p.pending = nil
	return nil
}

// apply copies the prepared canonical URI and options onto uri and options.
func (p preparedBucketURI) apply(uri *string, options **apiv1.OptionValues) {
	*uri = p.uri
	if len(p.options) > 0 {
		copied := p.options
		*options = &copied
	}
}

// aliasMistake turns an offline ExpandAlias refusal into a command-line mistake
// without echoing secrets.
func aliasMistake(err error, protocol storage.BucketProtocol, word string) error {
	var optErr *source.OptionError
	if errors.As(err, &optErr) {
		if opt, known := protocol.Option(optErr.Option); known && opt.Flag != "" {
			return mistakef("--%s: %s", opt.Flag, optErr.Err.Error())
		}
		return mistakef("%s", optErr.Error())
	}
	return mistakef("%q is not a Bucket URI", displayWord(word))
}

// resolvePendingAlias completes reader-side discovery for a pending alias on
// the CLI machine before sending canonical URI and options to the API.
func resolvePendingAlias(ctx context.Context, protocol storage.BucketProtocol, pending *source.AliasLookup, anonymous bool) (string, apiv1.OptionValues, error) {
	resolved, err := source.ResolveAlias(ctx, pending, source.ResolveAliasOptions{
		Anonymous: anonymous,
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		switch {
		case errors.Is(err, listing.ErrAuth):
			return "", nil, newFailure(apierr.CodeStorageUnreachable, map[string]any{"reason": "access_denied"}, err.Error())
		case errors.Is(err, listing.ErrUnavailable):
			return "", nil, newFailure(apierr.CodeStorageUnreachable, map[string]any{"reason": "network"}, err.Error())
		default:
			return "", nil, newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "uri"}, err.Error())
		}
	}
	return resolved.Address, apiv1.OptionValues(protocol.OptionValuesFromText(resolved.Options)), nil
}

// writeStorageEdit sets the members of an updateStorage patch that only one
// kind of storage takes, and returns the protocol whose flags were typed, ""
// for none. Flags of two kinds or protocols are refused.
func writeStorageEdit(h host, patch *apiv1.StoragePatch, given storageEditFlags, flags *pflag.FlagSet) (string, error) {
	changed := typedFlags(flags)
	var kinds []string
	if changed("path") {
		kinds = append(kinds, "")
	}
	flags.Visit(func(flag *pflag.Flag) {
		provider := flagProvider(flag.Name, true)
		if provider == "" || !changed(flag.Name) {
			return
		}
		if name := storage.ProviderName(provider); !slices.Contains(kinds, name) {
			kinds = append(kinds, name)
		}
	})
	switch {
	case len(kinds) > 1:
		return "", newFailure(apierr.CodeInvalidRequest, nil, "settings flags for different storage kinds or protocols cannot be combined")
	case len(kinds) == 0:
		return "", nil
	}
	if changed("path") {
		path, err := serverPath(h, "PATH", given.path)
		if err != nil {
			return "", err
		}
		patch.Filesystem = &apiv1.FilesystemPatch{Path: wire.Of(path)}
		return "", nil
	}

	if options := given.options.typed(changed, true); len(options) > 0 {
		patch.Options = &options
	}
	patch.PricingSettings = given.pricing.patch(changed)
	return kinds[0], nil
}
