// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"testing"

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

// TestBucketSettingsMessages names the pricing setting at fault as the
// member, in details.field and in the message, which the command line names
// as its flags.
func TestBucketSettingsMessages(t *testing.T) {
	for name, test := range map[string]struct {
		bucket  NewBucket
		message string
		field   string
	}{
		"a GCS location without its type": {
			bucket:  NewBucket{Provider: BucketProviderGCS, Name: "results", Pricing: BucketPricing{Location: new("us")}},
			message: `"pricing_settings.location_type" is needed with "pricing_settings.location": region, dual-region or multi-region`,
			field:   "pricing_settings.location_type",
		},
		"a GCS location type without its location": {
			bucket:  NewBucket{Provider: BucketProviderGCS, Name: "results", Pricing: BucketPricing{LocationType: new("region")}},
			message: `"pricing_settings.location_type" needs "pricing_settings.location"`,
			field:   "pricing_settings.location_type",
		},
		"an Azure region alone": {
			bucket:  NewBucket{Provider: BucketProviderAzure, Namespace: "mediastore", Name: "images", Pricing: BucketPricing{Region: new("eastus")}},
			message: `"pricing_settings.account_kind" is given with the region, account kind and redundancy, all three together`,
			field:   "pricing_settings.account_kind",
		},
	} {
		_, err := test.bucket.Record()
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

// TestMachineConflictsInTheContractsWords words MACHINE_CONFLICT, which the
// command line prints as the server sends it, with the machine's slug and the
// member that differs.
func TestMachineConflictsInTheContractsWords(t *testing.T) {
	sandbox := MachineRecord{
		ID:          extid.Payload{1},
		Name:        "sandbox",
		Description: new("The build sandbox"),
		Tags:        map[string]string{"owner": "dana"},
	}
	machineID := extid.NewMachineID(sandbox.ID).String()

	for _, test := range []struct {
		name    string
		request NewMachine
		field   string
		message string
	}{
		{
			name:    "description",
			request: NewMachine{Slug: "sandbox", Description: new("Another")},
			field:   "description",
			message: "the machine sandbox is recorded already, and its description is not the one given",
		},
		{
			name:    "tag",
			request: NewMachine{Slug: "sandbox", Tags: map[string]string{"owner": "ari"}},
			field:   "tags.owner",
			message: "the machine sandbox is recorded already, and its tags.owner is not the one given",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			conflict := refusal(t, test.request.repeatConflict(sandbox))
			if conflict.Code() != apierr.CodeMachineConflict || conflict.Message() != test.message ||
				conflict.Details()["machine_id"] != machineID || conflict.Details()["field"] != test.field {
				t.Errorf("%s %q %v, want MACHINE_CONFLICT %q for %s/%s", conflict.Code(), conflict.Message(), conflict.Details(), test.message, machineID, test.field)
			}
		})
	}
}

// notAListing is a reader that finds no listing at any location.
type notAListing struct{}

func (notAListing) ReadListing(context.Context, string, RefreshBinding, ManifestCheck) (ImportedListing, error) {
	return ImportedListing{}, ErrNotAListing
}

// TestInvalidInventoryNamesTheLocation names the location checked in the
// message of a fixed reason.
func TestInvalidInventoryNamesTheLocation(t *testing.T) {
	importer := &InventoryImporter{listings: notAListing{}}

	_, err := importer.checkListing(t.Context(), extid.StorageID{ID: extid.ID{Type: extid.Bucket}}, "s3://listings/work/", RefreshBinding{}, "")
	refused := refusal(t, err)
	if refused.Message() != "no listing that Varve can read is at s3://listings/work/" || refused.Details()["reason"] != "not_a_listing" {
		t.Errorf("%q %v", refused.Message(), refused.Details())
	}
}
