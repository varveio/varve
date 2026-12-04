// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"slices"
	"strings"
	"testing"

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

// TestAProtocolWithoutRulesBindsByIdentity adds a Bucket of a protocol that
// only its description gives: its identity is bound and stored as it is,
// its namespace is its stored code or the one its address names, a name
// that is no bucket name is refused as its own member, and no cloud account
// is taken.
func TestAProtocolWithoutRulesBindsByIdentity(t *testing.T) {
	saved := bucketProtocols
	t.Cleanup(func() { bucketProtocols = saved })
	bucketProtocols = append(slices.Clone(saved),
		BucketProtocol{Provider: "paper", Name: "paper", Scheme: "pp", noun: "a paper Bucket", identity: []string{"bucket"}},
		BucketProtocol{Provider: "slate", Name: "slate", Scheme: "sl", NamespaceInAddress: true, noun: "a slate Bucket", identity: []string{"account", "bucket"}},
	)

	for _, c := range []struct {
		bucket    NewBucket
		namespace string
		refused   string
	}{
		{bucket: NewBucket{Provider: "paper", Name: "proof"}, namespace: "paper"},
		{bucket: NewBucket{Provider: "slate", StorageAccount: "lab", Name: "proof"}, namespace: "lab"},
		{bucket: NewBucket{Provider: "paper", Name: "a/b"}, refused: "settings.bucket"},
		{bucket: NewBucket{Provider: "slate", Name: "proof"}, refused: "settings.account"},
	} {
		record, err := c.bucket.binding()
		if c.refused != "" {
			if err == nil || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("binding(%+v) error = %v, want one naming %s", c.bucket, err, c.refused)
			}
			continue
		}
		if err != nil || record.Namespace != c.namespace || record.Name != "proof" || !ValidStoredBucket(record) {
			t.Errorf("binding(%+v) = %+v, %v; want namespace %q, name proof, valid when stored", c.bucket, record, err, c.namespace)
		}
	}

	err := ValidateBucketCloudAccount(BucketRecord{Provider: "paper"}, CloudAccountRecord{Provider: CloudProviderAWS})
	if !errors.Is(err, ErrCloudAccountMismatch) || err.Error() != "a paper Bucket takes no cloud account" {
		t.Errorf("cloud account of a paper Bucket: %v", err)
	}
}
