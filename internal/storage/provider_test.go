// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"reflect"
	"testing"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/extid"
)

// TestTheOwnFolderOfABucketNamesItsProtocol finds varve.protocol on a
// Bucket's own folder, as written and as a settled listing expects it, by
// the contract's name for a provider this binary knows and as stored for
// one it does not.
func TestTheOwnFolderOfABucketNamesItsProtocol(t *testing.T) {
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	for provider, want := range map[BucketProvider]string{
		BucketProviderAzure: "azure_blob",
		"r2":                "r2",
	} {
		written := storageFolderRow(OwnFolderPlace{Home: "/home"}, OwnStorage{ID: id, Slug: "archive", Provider: provider})
		listed := listedStorageTags(id, ListedStorage{Bucket: &BucketRecord{Slug: "archive", Provider: provider}})
		if written.Tags[storageProtocolTag] != want || listed[storageProtocolTag] != want {
			t.Errorf("varve.protocol of %s = %q written, %q listed; want %q", provider, written.Tags[storageProtocolTag], listed[storageProtocolTag], want)
		}
	}
}

// inventedProtocol is a protocol Varve adds nothing to, as Swath could
// describe one: its address has three parts, and its options are of each type
// and class.
func inventedProtocol() source.Protocol {
	return source.Protocol{
		Name: "paper_store", Label: "Paper", Scheme: "pp",
		Address: []source.AddressPart{
			{Name: "region", Label: "Region"},
			{Name: "tenancy", Label: "Tenancy", Pattern: "^t[0-9]+$"},
			{Name: "drawer", Label: "Drawer"},
		},
		Options: []source.Option{
			{Name: "ca_file", Type: source.OptionString, Class: source.ClassLocal},
			{Name: "fold", Type: source.OptionBool, Class: source.ClassPlain},
			{Name: "ink_color", Type: source.OptionEnum, Values: []string{"blue", "black"}, Class: source.ClassPlain},
			{Name: "key_name", Type: source.OptionString, Class: source.ClassCredentialRef},
			{Name: "service_url", Type: source.OptionString, Class: source.ClassEndpoint, Identity: true},
			{Name: "stamp", Type: source.OptionString, Class: "wax"},
		},
		SourceKind: "paper", Schema: "swath/paper-objects/v1",
	}
}

// withProtocols makes the protocols this binary knows those described, for
// the test.
func withProtocols(t *testing.T, described ...source.Protocol) {
	t.Helper()
	saved := bucketProtocols
	t.Cleanup(func() { bucketProtocols = saved })
	bucketProtocols = describeProtocols(described)
}

// TestAProtocolWithoutRulesIsDescribedByItsOwnNames follows the protocols
// Varve adds something to by the others in name order, each with its name as
// its stored code and its flags' prefix.
func TestAProtocolWithoutRulesIsDescribedByItsOwnNames(t *testing.T) {
	gcs, _ := ProtocolOf(BucketProviderGCS)
	withProtocols(t, inventedProtocol(), source.Protocol{Name: gcs.Name, Label: gcs.Label, Scheme: gcs.Scheme, Address: gcs.Address})

	protocols := Protocols()
	if len(protocols) != 2 || protocols[0].Provider != "gcs" {
		t.Fatalf("Protocols() = %+v, want gcs and then paper_store", protocols)
	}
	paper := protocols[1]
	if paper.Provider != "paper_store" || paper.Account != "" || paper.Pricing != nil || !paper.NamespaceInAddress() ||
		paper.SourceKind != "paper" || paper.Schema != "swath/paper-objects/v1" {
		t.Errorf("paper_store = %+v", paper)
	}

	type flags struct{ add, edit []OptionFlag }
	want := map[string]flags{
		"fold": {
			add:  []OptionFlag{{Name: "paper-store-fold", Sets: OptionSetTrue}, {Name: "no-paper-store-fold", Sets: OptionSetFalse}},
			edit: []OptionFlag{{Name: "paper-store-fold", Sets: OptionSetTrue}, {Name: "no-paper-store-fold", Sets: OptionSetFalse}},
		},
		"ink_color": {
			add:  []OptionFlag{{Name: "paper-store-ink-color", Value: "COLOR", Sets: OptionSetValue}},
			edit: []OptionFlag{{Name: "paper-store-ink-color", Value: "COLOR", Sets: OptionSetValue}, {Name: "remove-paper-store-ink-color", Sets: OptionRemove}},
		},
		"key_name": {
			add:  []OptionFlag{{Name: "paper-store-key-name", Value: "NAME", Sets: OptionSetValue}},
			edit: []OptionFlag{{Name: "paper-store-key-name", Value: "NAME", Sets: OptionSetValue}, {Name: "remove-paper-store-key-name", Sets: OptionRemove}},
		},
		"service_url": {
			add: []OptionFlag{{Name: "paper-store-service-url", Value: "URL", Sets: OptionSetValue}},
		},
	}
	got := map[string]flags{}
	for _, option := range paper.Options {
		got[option.Name] = flags{option.AddFlags(), option.EditFlags()}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("options and flags = %+v, want %+v: no option of the reading machine, and none of an unknown class", got, want)
	}
}

// TestAPresetsOptionsAreItsProtocols holds each named store to options a Bucket
// of its protocol can be added with, its words in capitals taken as they are.
func TestAPresetsOptionsAreItsProtocols(t *testing.T) {
	for _, protocol := range Protocols() {
		labels := map[string]bool{"": true, protocol.Label: true}
		for _, preset := range protocol.Presets {
			if labels[preset.Label] {
				t.Errorf("%s: the label %q is empty or taken", protocol.Name, preset.Label)
			}
			labels[preset.Label] = true
			for name := range preset.Options {
				if _, ok := protocol.Option(name); !ok {
					t.Errorf("%s: %s has no option %s", preset.Label, protocol.Name, name)
				}
			}
			if _, err := source.DecodeOptions(protocol.Scheme, preset.Options); err != nil {
				t.Errorf("%s: %v", preset.Label, err)
			}
		}
	}
}

// TestAProtocolWithoutRulesIsAddressedByItsParts splits the URI of an
// invented protocol's Bucket into its namespace, name and key, and refuses an
// address and options its description does not have.
func TestAProtocolWithoutRulesIsAddressedByItsParts(t *testing.T) {
	withProtocols(t, inventedProtocol())
	paper, _ := ProtocolOfScheme("pp")

	bucket, path, err := SplitBucketURI("pp://north/t7/proofs/2026/a b")
	if err != nil || bucket.Provider != "paper_store" || bucket.Namespace != "north/t7" || bucket.Name != "proofs" || path != "2026/a b" {
		t.Fatalf("SplitBucketURI() = %+v, %q, %v", bucket, path, err)
	}
	if bucket.URI() != "pp://north/t7/proofs" {
		t.Errorf("URI() = %q, want pp://north/t7/proofs", bucket.URI())
	}
	if err := paper.checkAddress(BucketRecord{Namespace: "north/t7", Name: "proofs"}); err != nil {
		t.Errorf("checkAddress() = %v", err)
	}

	for _, test := range []struct {
		uri     string
		options map[string]string
		field   string
		message string
	}{
		{uri: "pp://north/t7", field: "uri", message: `"uri" must be pp://REGION/TENANCY/DRAWER`},
		{uri: "pp://north/t7/", field: "uri", message: `"uri" must be pp://REGION/TENANCY/DRAWER`},
		{uri: "pp://north/x/proofs", field: "uri", message: `"uri" must be pp://REGION/TENANCY/DRAWER, and "x" is not a valid tenancy`},
		{uri: "pp://north/t7/proofs/2026", field: "uri", message: `"uri" names a path inside a Bucket; give the Bucket's own address`},
		{uri: "pp://north/t7/proofs", options: map[string]string{"region": "north"}, field: "options.region", message: `"options.region" is not an option of a Paper Bucket`},
		{uri: "pp://north/t7/proofs", options: map[string]string{"ca_file": "/ca.pem"}, field: "options.ca_file", message: `"options.ca_file" is not an option of a Paper Bucket`},
		{uri: "pp://north/t7/proofs", options: map[string]string{"stamp": "red"}, field: "options.stamp", message: `"options.stamp" is not an option of a Paper Bucket`},
		{uri: "pp://north/t7/proofs", options: map[string]string{"key_name": "my key"}, field: "options.key_name", message: `"options.key_name" is not the name of a credential`},
		{uri: "pp://north/t7/proofs", options: map[string]string{"service_url": "ftp://paper.example"}, field: "options.service_url", message: `"options.service_url" is not an endpoint: invalid bucket endpoint URL`},
	} {
		bucket, err := ParseBucketURI(test.uri)
		if err == nil {
			bucket.Options = test.options
			_, err = bucket.Record()
		}
		if refused := refusal(t, err); refused.Message() != test.message || refused.Details()["field"] != test.field {
			t.Errorf("%s %v: %q %v, want %q", test.uri, test.options, refused.Message(), refused.Details(), test.message)
		}
	}

	err = ValidateBucketCloudAccount(BucketRecord{Provider: "paper_store"}, CloudAccountRecord{Provider: CloudProviderAWS})
	if !errors.Is(err, ErrCloudAccountMismatch) || err.Error() != "a Paper Bucket takes no cloud account" {
		t.Errorf("cloud account of a Paper Bucket: %v", err)
	}
}
