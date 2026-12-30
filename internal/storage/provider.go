// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/source"
	_ "github.com/varveio/swath/source/all"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// BucketProtocol is one Bucket protocol this binary knows: Swath's
// description of it, and what Varve adds (protocolRules). A layer that needs
// something of a protocol asks ProtocolOf rather than spelling the protocol
// itself.
type BucketProtocol struct {
	// Provider is the code the record stores.
	Provider BucketProvider
	// Name is the contract's name: Storage.protocol and varve.protocol.
	Name string
	// Label is the name for people.
	Label string
	// Scheme begins its URI.
	Scheme string
	// Aliases are other address schemes that expand to this protocol at one
	// service, sorted by scheme.
	Aliases []ProtocolAlias
	// Address are the parts of its URI after "://", joined by "/". The last
	// names the Bucket, and those before it the namespace it is in.
	Address []source.AddressPart
	// Options are the options a request can give, sorted by name.
	Options []BucketOption
	// Anonymous reports whether a Bucket can be read without credentials.
	Anonymous bool
	// Credentials says where the machine that reads looks for credentials.
	Credentials string
	// SourceKind and Schema are what a listing of a Bucket records.
	SourceKind string
	Schema     reader.SchemaID
	// Account is the cloud whose accounts a Bucket of it can belong to,
	// "" for a protocol whose Buckets belong to none.
	Account CloudProvider
	// Presets are the named stores it reads beside its own.
	Presets []BucketPreset
	// Pricing are the members of BucketPricing a Bucket of it can have.
	Pricing []string

	rules protocolRules
}

// ProtocolAlias describes an address scheme that expands to a BucketProtocol
// at one service.
type ProtocolAlias = source.Alias

// A BucketOption is an option of a protocol as Swath describes it, with
// what Varve adds.
type BucketOption struct {
	source.Option
	// Flag is the command-line flag that gives it, without the dashes.
	Flag string
	// Required reports that a Bucket cannot do without it.
	Required bool
}

// A BucketPreset is a named store a protocol reads, and the options a Bucket
// there starts from, as text. An uppercase placeholder marks a value the person
// adding it must replace. A label is unique within its protocol.
type BucketPreset struct {
	Label   string
	Options map[string]string
}

// NamespaceInAddress is true when the namespace is part of a Bucket's
// address, as an Azure container's storage account is.
func (protocol BucketProtocol) NamespaceInAddress() bool { return len(protocol.Address) > 1 }

// Option is the option named name, and false when a request cannot give one.
func (protocol BucketProtocol) Option(name string) (BucketOption, bool) {
	at := slices.IndexFunc(protocol.Options, func(option BucketOption) bool { return option.Name == name })
	if at < 0 {
		return BucketOption{}, false
	}
	return protocol.Options[at], true
}

// Protocols are the protocols this binary knows, in the contract's order.
func Protocols() []BucketProtocol { return slices.Clone(bucketProtocols) }

// protocolRules are what Varve adds to Swath's description of a protocol. One
// that has none works: its stored code and its flags' prefix are its name.
type protocolRules struct {
	name    string
	stored  BucketProvider
	account CloudProvider
	// noun names one Bucket of it in a refusal: "an S3 Bucket".
	noun string
	// flags is the prefix of its options' flags, and flag names a flag
	// that has none.
	flags string
	flag  map[string]string
	// help replaces what Swath says of an option where Varve differs.
	help map[string]string
	// required are options a Bucket needs, and set those Varve gives Swath
	// itself, which no request can.
	required []string
	set      map[string]string
	pricing  []string
	presets  []BucketPreset
	// check finishes a new Bucket whose address and options are valid: it
	// refuses what only this protocol refuses, and sets its namespace and
	// defaults.
	check func(*BucketRecord) error
}

// knownRules are the protocols Varve adds something to, in the contract's
// order, which any others follow by name.
var knownRules = []protocolRules{
	{
		name:   "s3",
		stored: BucketProviderS3, account: CloudProviderAWS, noun: "an S3 Bucket", flags: "s3",
		flag:     map[string]string{OptionEndpointURL: "endpoint-url"},
		help:     map[string]string{OptionProfile: "A profile in the AWS shared configuration, for its credentials"},
		required: []string{OptionRegion},
		presets: []BucketPreset{
			{"Cloudflare R2", map[string]string{OptionEndpointURL: "https://ACCOUNT_ID.r2.cloudflarestorage.com", OptionRegion: "auto"}},
			{"Backblaze B2", map[string]string{OptionEndpointURL: "https://s3.REGION.backblazeb2.com", OptionRegion: "REGION"}},
			{"Tigris", map[string]string{OptionEndpointURL: "https://t3.storage.dev", OptionRegion: "auto", OptionPathStyle: "false"}},
			{"MinIO", map[string]string{OptionEndpointURL: "https://HOST:9000", OptionRegion: "us-east-1"}},
		},
		check: checkS3,
	},
	{
		name:   "gcs",
		stored: BucketProviderGCS, account: CloudProviderGCP, noun: "a GCS Bucket", flags: "gcs",
		pricing: []string{"location", "location_type", "data_locations"},
		check:   checkGCS,
	},
	{
		name:   "azure_blob",
		stored: BucketProviderAzure, account: CloudProviderAzure, noun: "an Azure container", flags: "azure",
		// Varve lists either namespace, so whether to refuse one is no option.
		set:     map[string]string{"refuse_hns": "false"},
		help:    map[string]string{"assume_flat": "Take the namespace for flat when the storage account does not say"},
		pricing: []string{"region", "account_kind", "redundancy"},
		check:   checkAzure,
	},
	{name: "vercel_blob", noun: "a Vercel Blob store", flags: "vercel"},
}

// bucketProtocols are the protocols compiled into this binary.
var bucketProtocols = describeProtocols(source.Protocols())

func describeProtocols(described []source.Protocol) []BucketProtocol {
	eligible := make([]source.Protocol, 0, len(described))
	for _, p := range described {
		if isBucketProtocol(p) {
			eligible = append(eligible, p)
		}
	}

	rank := func(name string) int {
		at := slices.IndexFunc(knownRules, func(rules protocolRules) bool { return rules.name == name })
		if at < 0 {
			return len(knownRules)
		}
		return at
	}
	slices.SortStableFunc(eligible, func(a, b source.Protocol) int { return rank(a.Name) - rank(b.Name) })

	protocols := make([]BucketProtocol, 0, len(eligible))
	for _, p := range eligible {
		var rules protocolRules
		if at := rank(p.Name); at < len(knownRules) {
			rules = knownRules[at]
		}
		rules.stored = cmp.Or(rules.stored, BucketProvider(p.Name))
		rules.noun = cmp.Or(rules.noun, "a "+p.Label+" Bucket")
		rules.flags = cmp.Or(rules.flags, p.Name)

		protocol := BucketProtocol{
			Provider: rules.stored, Name: p.Name, Label: p.Label, Scheme: p.Scheme, Aliases: p.Aliases, Address: p.Address,
			Anonymous: p.Anonymous, Credentials: p.Credentials, SourceKind: p.SourceKind, Schema: p.Schema,
			Account: rules.account, Presets: rules.presets, Pricing: rules.pricing, rules: rules,
		}
		for _, option := range p.Options {
			if _, set := rules.set[option.Name]; set || !requestClass(option.Class) {
				continue
			}
			option.Help = cmp.Or(rules.help[option.Name], option.Help)
			flag := cmp.Or(rules.flag[option.Name], defaultOptionFlag(rules.flags, option.Name))
			protocol.Options = append(protocol.Options, BucketOption{option, flag, slices.Contains(rules.required, option.Name)})
		}
		protocols = append(protocols, protocol)
	}
	return protocols
}

// defaultOptionFlag is the flag of an option that has no flag of its own: a
// prefix and the option's name, each "_" a "-".
func defaultOptionFlag(prefix, option string) string {
	return strings.ReplaceAll(prefix+"-"+option, "_", "-")
}

// OptionFlagOf is the command-line flag that gives option to a storage of the
// protocol named protocol, without the dashes. One that this binary does not
// know, as a later server may name, has the flag it would have by the rule of
// protocolRules.
func OptionFlagOf(protocol, option string) string {
	known, _ := ProtocolNamed(protocol)
	if described, ok := known.Option(option); ok {
		return described.Flag
	}
	return defaultOptionFlag(cmp.Or(known.rules.flags, protocol), option)
}

// ExternalFilesystemProtocolName is the protocol name of an import-only
// external Filesystem whose datasets carry reader.ExternalV1.
const ExternalFilesystemProtocolName = "external"

// TreeProtocol describes one remote or imported Filesystem protocol this
// binary knows: every Swath EntryTree protocol compiled in (such as hdfs)
// plus the built-in import-only external protocol.
type TreeProtocol struct {
	Name         string
	Label        string
	Scheme       string
	Address      []source.AddressPart
	Options      []source.Option
	Credentials  string
	Capabilities source.Capabilities
	SourceKind   string
	Schema       reader.SchemaID
}

// AddressForm is a URI template of the protocol with its parts named, such as
// "hdfs://NAMESERVICE". Empty for a protocol with no fixed scheme (external).
func (protocol TreeProtocol) AddressForm() string {
	if protocol.Scheme == "" {
		return ""
	}
	parts := make([]string, len(protocol.Address))
	for i, part := range protocol.Address {
		parts[i] = strings.ToUpper(part.Name)
	}
	return protocol.Scheme + "://" + strings.Join(parts, "/")
}

// Option returns the request-settable option named name, and false when no
// request can set one (including ClassLocal options).
func (protocol TreeProtocol) Option(name string) (source.Option, bool) {
	at := slices.IndexFunc(protocol.Options, func(option source.Option) bool { return option.Name == name })
	if at < 0 {
		return source.Option{}, false
	}
	return protocol.Options[at], true
}

// treeProtocols are the remote/imported Filesystem protocols compiled into
// this binary.
var treeProtocols = describeTreeProtocols(source.Protocols())

func describeTreeProtocols(described []source.Protocol) []TreeProtocol {
	protocols := make([]TreeProtocol, 0, len(described)+1)
	for _, p := range described {
		if !IsTreeSchema(p.Schema) {
			continue
		}
		var options []source.Option
		for _, option := range p.Options {
			if requestClass(option.Class) {
				options = append(options, option)
			}
		}
		protocols = append(protocols, TreeProtocol{
			Name:         p.Name,
			Label:        p.Label,
			Scheme:       p.Scheme,
			Address:      slices.Clone(p.Address),
			Options:      options,
			Credentials:  p.Credentials,
			Capabilities: p.Capabilities,
			SourceKind:   p.SourceKind,
			Schema:       p.Schema,
		})
	}
	protocols = append(protocols, TreeProtocol{
		Name:         ExternalFilesystemProtocolName,
		Label:        "External listing",
		Capabilities: source.Capabilities{List: false, Live: false, Refresh: false},
		SourceKind:   ExternalFilesystemProtocolName,
		Schema:       reader.ExternalV1,
	})
	return protocols
}

// ListedTreeProtocols are the remote Filesystem protocols that Varve can
// list, each added by an address of its scheme.
func ListedTreeProtocols() []TreeProtocol {
	return slices.DeleteFunc(slices.Clone(treeProtocols), func(protocol TreeProtocol) bool {
		return protocol.Scheme == "" || !protocol.Capabilities.List
	})
}

// TreeProtocolNamed returns the remote/imported Filesystem protocol named
// name, and false when none has that name.
func TreeProtocolNamed(name string) (TreeProtocol, bool) {
	index := slices.IndexFunc(treeProtocols, func(protocol TreeProtocol) bool {
		return protocol.Name == name
	})
	if index < 0 {
		return TreeProtocol{}, false
	}
	return treeProtocols[index], true
}

// TreeProtocolForScheme returns the Swath EntryTree protocol whose URIs begin
// scheme://, and false when none does. The import-only external protocol has
// no fixed scheme and is never matched here.
func TreeProtocolForScheme(scheme string) (TreeProtocol, bool) {
	if scheme == "" {
		return TreeProtocol{}, false
	}
	index := slices.IndexFunc(treeProtocols, func(protocol TreeProtocol) bool {
		return protocol.Scheme != "" && strings.EqualFold(protocol.Scheme, scheme)
	})
	if index < 0 {
		return TreeProtocol{}, false
	}
	return treeProtocols[index], true
}

// RemoteFilesystemNotListable is STORAGE_NOT_LISTABLE for starting a managed
// listing of a remote/imported Filesystem whose protocol cannot be listed by
// Varve (such as external, or an unknown protocol).
func RemoteFilesystemNotListable(id extid.StorageID, remote RemoteFilesystemBinding) error {
	return remoteFilesystemNotListable(id, remote, fmt.Sprintf("Varve cannot list this %s Filesystem: import an inventory instead", remote.Protocol))
}

// RemoteFilesystemNotLiveListable is STORAGE_NOT_LISTABLE for a live read of
// a remote/imported Filesystem whose protocol does not support live reads
// (such as hdfs or external).
func RemoteFilesystemNotLiveListable(id extid.StorageID, remote RemoteFilesystemBinding) error {
	return remoteFilesystemNotListable(id, remote, fmt.Sprintf("Varve cannot read this %s Filesystem live; read it from an inventory in use instead", remote.Protocol))
}

func remoteFilesystemNotListable(id extid.StorageID, remote RemoteFilesystemBinding, message string) error {
	if _, known := TreeProtocolNamed(remote.Protocol); !known {
		message = fmt.Sprintf("this varve does not know the protocol %q; use the varve that added it", remote.Protocol)
	}
	return apierr.New(apierr.CodeStorageNotListable, message, map[string]any{
		"storage_id": id.String(),
		"protocol":   remote.Protocol,
	})
}

// isBucketProtocol reports whether p is a live-readable object-store protocol
// that belongs to Varve's Bucket storage kind. Tree or listing-only protocols
// (such as HDFS) belong to TreeProtocol instead.
func isBucketProtocol(p source.Protocol) bool {
	if !p.Capabilities.Live {
		return false
	}
	spec, ok := reader.Schema(p.Schema)
	return ok && spec.EntryModel == reader.EntryObject
}

// IsTreeSchema reports whether id is a Swath schema whose entries form a
// hierarchical tree without local filesystem allocation or mount-boundary
// semantics (reader.EntryTree, such as HDFS or an external tree listing).
func IsTreeSchema(id reader.SchemaID) bool {
	spec, ok := reader.Schema(id)
	return ok && spec.EntryModel == reader.EntryTree
}

// requestClass reports whether a request can give an option of class. One
// that names something only the reading machine may choose, and a class this
// binary does not know, are left to that machine's environment.
func requestClass(class source.OptionClass) bool {
	return class == source.ClassPlain || class == source.ClassEndpoint || class == source.ClassCredentialRef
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

// ProtocolOrAlias returns the protocol whose canonical scheme or registered
// alias matches scheme. When scheme is an alias, the returned alias is
// non-nil; when scheme is canonical, alias is nil.
func ProtocolOrAlias(scheme string) (BucketProtocol, *ProtocolAlias, bool) {
	if protocol, ok := ProtocolOfScheme(scheme); ok {
		return protocol, nil, true
	}
	for _, protocol := range bucketProtocols {
		for _, alias := range protocol.Aliases {
			if alias.Scheme == scheme {
				matched := alias
				matched.Defaults = maps.Clone(alias.Defaults)
				return protocol, &matched, true
			}
		}
	}
	return BucketProtocol{}, nil, false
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
// gives the same namespace, name and settings. Its cloud account, its
// anonymity and the name of a credential are not checked.
func ValidStoredBucket(record BucketRecord) bool {
	added, err := newBucketFrom(record).address(false)
	if err != nil {
		return false
	}
	added.Anonymous = record.Anonymous

	return added.Namespace == record.Namespace && added.Name == record.Name && SameBucketSettings(added, record)
}

// SameBucketSettings reports whether two records have the same settings and
// cloud account.
func SameBucketSettings(left, right BucketRecord) bool {
	return maps.Equal(left.Options, right.Options) &&
		left.Pricing.equal(right.Pricing) &&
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
