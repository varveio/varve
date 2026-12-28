// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// listingRead is a ListingReader that answers one listing wherever it is
// asked.
type listingRead ImportedListing

func (read listingRead) ReadListing(context.Context, string, RefreshBinding, ManifestCheck) (ImportedListing, error) {
	return ImportedListing(read), nil
}

// TestImportRefusesAListingThatEndsInTheFuture refuses a listing that
// began or ended more than 5 minutes after the server's clock with
// ends_in_future, in words that give the manifest's time, and admits one
// exactly 5 minutes late, or late by less than the microsecond the record
// keeps (Instant). A listing refused for an earlier reason is
// refused for that reason first.
func TestImportRefusesAListingThatEndsInTheFuture(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	late := now.Add(5*time.Minute + time.Microsecond)
	id, err := extid.ParseStorageID("fs_ck000000041061050o3g")
	if err != nil {
		t.Fatal(err)
	}

	for name, test := range map[string]struct {
		started, finished time.Time
		published         *time.Time
		report            string
		whole             bool
		reason            string
		message           string
	}{
		"ended late": {
			started:  now,
			finished: late,
			whole:    true,
			reason:   "ends_in_future",
			message:  "the listing says it ended at 2026-11-27T12:05:00.000001000Z, later than now",
		},
		"began and ended late": {
			started:  late,
			finished: late.Add(time.Hour),
			whole:    true,
			reason:   "ends_in_future",
			message:  "the listing says it ended at 2026-11-27T13:05:00.000001000Z, later than now",
		},
		"began late, ended within the allowance": {
			started:  late,
			finished: now.Add(time.Minute),
			whole:    true,
			reason:   "ends_in_future",
			message:  "the listing says it began at 2026-11-27T12:05:00.000001000Z, later than now",
		},
		"published late, ended within the allowance": {
			started:   now,
			finished:  now,
			published: &late,
			whole:     true,
			reason:    "ends_in_future",
			message:   "the listing says it was published at 2026-11-27T12:05:00.000001000Z, later than now",
		},
		"ended exactly 5 minutes late": {
			started:  now.Add(5 * time.Minute),
			finished: now.Add(5 * time.Minute),
			whole:    true,
		},
		"ended less than a microsecond late": {
			started:  now,
			finished: late.Add(-time.Nanosecond),
			whole:    true,
		},
		"a report stated late": {
			started:  late,
			finished: late,
			report:   "s3-inventory",
			whole:    true,
			reason:   "ends_in_future",
			message:  "the listing says it is dated 2026-11-27T12:05:00.000001000Z, later than now",
		},
		"a report published late": {
			started:   now,
			finished:  now,
			published: &late,
			report:    "s3-inventory",
			whole:     true,
			reason:    "ends_in_future",
			message:   "the listing says it was published at 2026-11-27T12:05:00.000001000Z, later than now",
		},
		"ended late, of one prefix": {
			started:  now,
			finished: late,
			reason:   "scoped",
			message:  "the listing at s3://listings/work/ is of part of the storage, not of the whole of it",
		},
	} {
		importer := &InventoryImporter{
			listings: listingRead{
				ManifestSHA256:    strings.Repeat("0", 64),
				OfStorage:         true,
				Whole:             test.whole,
				ListingStartedAt:  &test.started,
				ListingFinishedAt: &test.finished,
				PublishedAt:       test.published,
				ReportFormat:      test.report,
			},
			now: func() time.Time { return now },
		}

		_, err := importer.checkListing(t.Context(), id, "s3://listings/work/", RefreshBinding{}, "")
		if test.reason == "" {
			if err != nil {
				t.Errorf("%s: checkListing = %v, want it admitted", name, err)
			}
			continue
		}
		var refused *apierr.Error
		if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidInventory || refused.Details()["reason"] != test.reason {
			t.Errorf("%s: checkListing = %v, want INVALID_INVENTORY/%s", name, err, test.reason)
			continue
		}
		if refused.Message() != test.message {
			t.Errorf("%s: message = %q, want %q", name, refused.Message(), test.message)
		}
	}
}

// TestImportRefusesExternalAndStatedProvenance ensures that external datasets
// and stated time bases never masquerade as lagging store reports during
// import checks or lag calculation.
func TestImportRefusesExternalAndStatedProvenance(t *testing.T) {
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	id, err := extid.ParseStorageID("bk_ck000000041061050o3g")
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)

	for _, tc := range []struct {
		name       string
		listing    ImportedListing
		wantReason string
		wantLag    bool
	}{
		{
			name: "store report with report time is admitted with store-report lag",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceStoreReport,
				TimeBasis:         TimeBasisReport,
				ReportFormat:      "s3-inventory",
			},
			wantLag: true,
		},
		{
			name: "store report with stated time is refused as missing report time",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceStoreReport,
				TimeBasis:         TimeBasisStated,
				ReportFormat:      "s3-inventory",
			},
			wantReason: string(InventoryReportTimeMissing),
			wantLag:    false,
		},
		{
			name: "external listing with stated time is refused as not_a_listing",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceExternal,
				TimeBasis:         TimeBasisStated,
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "external listing with unknown time is refused as not_a_listing",
			listing: ImportedListing{
				ManifestSHA256: digest,
				OfStorage:      true,
				Whole:          true,
				Provenance:     ProvenanceExternal,
				TimeBasis:      TimeBasisUnknown,
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "invalid provenance kind is refused as not_a_listing",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceKind("bogus"),
				TimeBasis:         TimeBasisListing,
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "invalid time basis is refused as not_a_listing",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceStoreReport,
				TimeBasis:         TimeBasis("bogus"),
				ReportFormat:      "s3-inventory",
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "explicit provenance without time basis fails closed",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceListing,
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "explicit time basis without provenance fails closed",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				TimeBasis:         TimeBasisListing,
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "contradictory listing provenance with report format is refused",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceListing,
				TimeBasis:         TimeBasisListing,
				ReportFormat:      "s3-inventory",
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "contradictory store report provenance without report format is refused",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceStoreReport,
				TimeBasis:         TimeBasisReport,
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "contradictory external provenance with report format is refused",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceExternal,
				TimeBasis:         TimeBasisStated,
				ReportFormat:      "s3-inventory",
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "unrecognized report format with explicit store report provenance fails closed",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				Provenance:        ProvenanceStoreReport,
				TimeBasis:         TimeBasisReport,
				ReportFormat:      "bogus",
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
		{
			name: "unrecognized report format in legacy zero-value provenance fails closed",
			listing: ImportedListing{
				ManifestSHA256:    digest,
				OfStorage:         true,
				Whole:             true,
				ListingStartedAt:  &now,
				ListingFinishedAt: &now,
				ReportFormat:      "bogus",
			},
			wantReason: string(InventoryNotAListing),
			wantLag:    false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.listing.usesStoreReportLag(); got != tc.wantLag {
				t.Errorf("usesStoreReportLag() = %t, want %t", got, tc.wantLag)
			}
			importer := &InventoryImporter{
				listings: listingRead(tc.listing),
				now:      func() time.Time { return now },
			}
			_, err := importer.checkListing(t.Context(), id, "s3://listings/work/", RefreshBinding{}, "")
			if tc.wantReason == "" {
				if err != nil {
					t.Errorf("checkListing() = %v, want admitted", err)
				}
				return
			}
			var refused *apierr.Error
			if !errors.As(err, &refused) || refused.Code() != apierr.CodeInvalidInventory || refused.Details()["reason"] != tc.wantReason {
				t.Errorf("checkListing() = %v, want INVALID_INVENTORY/%s", err, tc.wantReason)
			}
		})
	}
}
