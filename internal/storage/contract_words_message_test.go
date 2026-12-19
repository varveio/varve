// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// refusal is err as the *apierr.Error it has to be, failing the test
// otherwise.
func refusal(t *testing.T, err error) *apierr.Error {
	t.Helper()

	var refused *apierr.Error
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want an *apierr.Error", err)
	}
	return refused
}

// TestBucketSettingsMessages names the provider setting at fault as the
// member in details.field, and in the message as the member for GCS's
// location, which the command line names as its flags, and as the flag for
// Azure's region.
func TestBucketSettingsMessages(t *testing.T) {
	for name, test := range map[string]struct {
		bucket  NewBucket
		message string
		field   string
	}{
		"a GCS location without its type": {
			bucket:  NewBucket{Provider: BucketProviderGCS, Name: "results", Region: new("us")},
			message: `"settings.location_type" is needed with "settings.location": region, dual-region or multi-region`,
			field:   "settings.location_type",
		},
		"a GCS location type without its location": {
			bucket:  NewBucket{Provider: BucketProviderGCS, Name: "results", LocationType: new("region")},
			message: `"settings.location_type" needs "settings.location"`,
			field:   "settings.location_type",
		},
		"an Azure region alone": {
			bucket:  NewBucket{Provider: BucketProviderAzure, StorageAccount: "mediastore", Name: "images", Region: new("eastus")},
			message: "--azure-account-kind is given with --azure-region, --azure-account-kind and --azure-redundancy, all three together",
			field:   "settings.account_kind",
		},
	} {
		_, err := test.bucket.binding()
		refused := refusal(t, err)
		if refused.Code() != apierr.CodeInvalidRequest || refused.Message() != test.message || refused.Details()["field"] != test.field {
			t.Errorf("%s: %s %q %v, want INVALID_REQUEST %q with field %s", name, refused.Code(), refused.Message(), refused.Details(), test.message, test.field)
		}
	}
}

func TestInventoryCreateRefusesAnonymousForFilesystem(t *testing.T) {
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem}}
	lister := &InventoryLister{}
	_, _, err := lister.Create(t.Context(), filesystem, InventoryCreateRequest{AnonymousGiven: true})
	refused := refusal(t, err)
	if refused.Code() != apierr.CodeInvalidRequest || refused.Message() != "--anonymous is not taken for a Filesystem" || refused.Details()["field"] != "anonymous" {
		t.Errorf("anonymous for a Filesystem: %s %q %v", refused.Code(), refused.Message(), refused.Details())
	}
}

// TestCloudAccountConflictsInTheContractsWords words the add and the edit
// conflict as cli.yaml's CLOUD_ACCOUNT_CONFLICT does.
func TestCloudAccountConflictsInTheContractsWords(t *testing.T) {
	lab := CloudAccountRecord{ID: extid.Payload{1}, Slug: "lab", Name: "lab", Provider: CloudProviderAWS, ProviderAccountID: new("111111111111")}
	lab2 := CloudAccountRecord{ID: extid.Payload{2}, Slug: "lab2", Name: "lab2", Provider: CloudProviderAWS, ProviderAccountID: new("222222222222")}

	added := refusal(t, compareCloudAccount(lab, NewCloudAccount{Name: "lab", Provider: CloudProviderAWS, Description: new("other")}))
	if added.Message() != "the cloud account lab is recorded already, and its description is not the one given" {
		t.Errorf("add: %q", added.Message())
	}

	_, err := applyCloudAccountEdit(lab, []CloudAccountRecord{lab, lab2}, CloudAccountEdit{
		ProviderAccountID: PatchMember[string]{Set: true, Value: new("222222222222")},
	})
	edited := refusal(t, err)
	if edited.Code() != apierr.CodeCloudAccountConflict || edited.Message() != "the cloud account lab2 has that account ID" {
		t.Errorf("edit: %s %q", edited.Code(), edited.Message())
	}
}

// notAListing is a reader that finds no listing at any location.
type notAListing struct{}

func (notAListing) ReadListing(context.Context, string, RefreshBinding) (ImportedListing, error) {
	return ImportedListing{}, ErrNotAListing
}

// TestInvalidInventoryNamesTheLocation names the location checked in the
// message of a fixed reason.
func TestInvalidInventoryNamesTheLocation(t *testing.T) {
	importer := &InventoryImporter{listings: notAListing{}}

	_, err := importer.checkListing(t.Context(), extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, "s3://listings/work/", "s3://listings/work/", RefreshBinding{}, "")
	refused := refusal(t, err)
	if refused.Message() != "no listing that Varve can read is at s3://listings/work/" || refused.Details()["reason"] != "not_a_listing" {
		t.Errorf("%q %v", refused.Message(), refused.Details())
	}
}

// anyStorage is an import store whose every storage is one, and that
// answers nothing else.
type anyStorage struct {
	InventoryImportStore
}

func (anyStorage) InventoryAttachmentBinding(context.Context, extid.StorageID) (RefreshBinding, error) {
	return RefreshBinding{}, nil
}

// TestInvalidInventoryEchoesNoSecret names a location that holds a
// credential, a query or a fragment as "the location" in the message and
// in details.location, for a listing refused before it is read and for
// one refused after. The second location is what the command line sends
// for file:///listings/work?q=token#frag.
func TestInvalidInventoryEchoesNoSecret(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	late := now.Add(time.Hour)
	id := extid.StorageID{ID: extid.ID{Type: extid.Bucket}}
	future := listingRead{
		ManifestSHA256:    strings.Repeat("0", 64),
		OfStorage:         true,
		Whole:             true,
		ListingStartedAt:  &now,
		ListingFinishedAt: &late,
	}

	for _, given := range []string{
		"//user:password@host/listing?sig=token#fragment",
		filepath.Join(t.TempDir(), "listings", "work?q=token#frag"),
	} {
		for reason, test := range map[string]struct {
			listings ListingReader
			message  string
		}{
			"not_a_listing":  {notAListing{}, "no listing that Varve can read is at the location"},
			"ends_in_future": {future, "the listing says it ended at 2026-11-27T13:00:00.000000000Z, later than now"},
		} {
			importer := &InventoryImporter{
				store:    anyStorage{},
				listings: test.listings,
				now:      func() time.Time { return now },
			}

			_, _, err := importer.Import(t.Context(), id, InventoryImportRequest{Location: given})
			refused := refusal(t, err)
			details := refused.Details()
			if refused.Message() != test.message || details["reason"] != reason || details["location"] != "the location" {
				t.Errorf("%s, %s: %q %v", given, reason, refused.Message(), details)
			}
		}
	}
}
