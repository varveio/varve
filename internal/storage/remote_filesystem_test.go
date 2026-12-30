// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/varveio/swath/reader"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

func TestRemoteFilesystemProtocolsCatalog(t *testing.T) {
	// Bucket catalog stays strictly Bucket-only (EntryObject && Capabilities.Live).
	for _, p := range Protocols() {
		if p.Name == "hdfs" || p.Name == ExternalFilesystemProtocolName {
			t.Errorf("Bucket Protocols() unexpectedly contains %q", p.Name)
		}
	}

	// RemoteFilesystemProtocols auto-discovers Swath EntryTree protocols (hdfs)
	// and includes the built-in import-only external protocol.
	hdfs, ok := TreeProtocolNamed("hdfs")
	if !ok {
		t.Fatal("TreeProtocolNamed(\"hdfs\") not found")
	}
	if hdfs.Schema != reader.HDFSEntriesV1 || hdfs.SourceKind != "hdfs" || !hdfs.Capabilities.List || hdfs.Capabilities.Live || hdfs.Capabilities.Refresh {
		t.Errorf("hdfs protocol = %+v, want HDFSEntriesV1 List=true Live=false Refresh=false", hdfs)
	}
	if byScheme, ok := TreeProtocolForScheme("hdfs"); !ok || byScheme.Name != "hdfs" {
		t.Errorf("TreeProtocolForScheme(\"hdfs\") = (%+v, %v)", byScheme, ok)
	}

	ext, ok := TreeProtocolNamed(ExternalFilesystemProtocolName)
	if !ok {
		t.Fatal("TreeProtocolNamed(\"external\") not found")
	}
	if ext.Schema != reader.ExternalV1 || ext.SourceKind != "external" || ext.Capabilities.List || ext.Capabilities.Live || ext.Capabilities.Refresh {
		t.Errorf("external protocol = %+v, want ExternalV1 List=false Live=false Refresh=false", ext)
	}
}

func TestParseRemoteFilesystemURI(t *testing.T) {
	parsed, err := ParseRemoteFilesystemURI("hdfs://analytics/")
	if err != nil {
		t.Fatalf("ParseRemoteFilesystemURI(hdfs://analytics/): %v", err)
	}
	if parsed.Protocol.Name != "hdfs" || parsed.URI != "hdfs://analytics" || parsed.SlugCandidate != "analytics" {
		t.Fatalf("got %+v, want (hdfs, hdfs://analytics, analytics)", parsed)
	}

	for _, bad := range []string{
		"hdfs://analytics/sub",
		"hdfs://bad name",
		"hdfs://user@analytics",
		"hdfs://analytics?x=1",
		"s3://example-bucket",
		"not-a-uri",
	} {
		if _, err := ParseRemoteFilesystemURI(bad); err == nil {
			t.Errorf("ParseRemoteFilesystemURI(%q) unexpectedly succeeded", bad)
		}
	}
}

// TestCanonicalRemoteURI gives an address in several spellings, and wants
// one: the same from an address already in it, and from either way to add.
func TestCanonicalRemoteURI(t *testing.T) {
	for _, test := range []struct {
		want    string
		spelled []string
		remote  bool
	}{
		{"hdfs://analytics", []string{"hdfs://analytics/", "HDFS://Analytics", "hdfs://analytics:8020/", "hdfs://ANALYTICS:/"}, true},
		{"hdfs://analytics:9000", []string{"hdfs://Analytics:9000/"}, true},
		{"https://data.example", []string{"https://data.example/", "https://data.example//", "HTTPS://Data.Example:443/", "https://data.example:"}, false},
		{"http://data.example:443", []string{"http://data.example:443/"}, false},
		{"https://data.example/Pub/a%2fb", []string{"https://DATA.example/Pub/a%2fb/"}, false},
		{"https://data.example/a//b/../c", []string{"https://data.example:443/a//b/../c//"}, false},
		{"https://[2001:db8::1]/a", []string{"https://[2001:DB8::1]:443/a/"}, false},
		{"tape:///", []string{"tape:///", "TAPE:////"}, false},
	} {
		for _, spelling := range append(test.spelled, test.want) {
			if got := CanonicalRemoteURI(spelling); got != test.want {
				t.Errorf("CanonicalRemoteURI(%q) = %q, want %q", spelling, got, test.want)
			}
			if got, _, err := ParseExternalURI(spelling); err != nil || got != test.want {
				t.Errorf("ParseExternalURI(%q) = %q, %v, want %q", spelling, got, err, test.want)
			}
			if !test.remote {
				continue
			}
			if got, err := ParseRemoteFilesystemURI(spelling); err != nil || got.URI != test.want {
				t.Errorf("ParseRemoteFilesystemURI(%q) = %q, %v, want %q", spelling, got.URI, err, test.want)
			}
		}
	}
}

func TestParseExternalURI(t *testing.T) {
	for _, good := range []string{
		"https://opendata.dwd.de/",
		"ftp://ftp.example.org/pub/data",
		"custom+scheme://archive-01/root",
	} {
		if _, _, err := ParseExternalURI(good); err != nil {
			t.Errorf("ParseExternalURI(%q) = %v, want nil", good, err)
		}
	}

	for _, bad := range []string{
		"",
		"/srv/local",
		"no-scheme-here",
		"1bad://host",
		"https://host/with\x00nul",
		"https://host/with\nnewline",
		"https://example.com/" + strings.Repeat("a", maxExternalURIBytes),
		"https://user:supersecret@example.org/data/",
		"https://apitoken123@example.org/data/",
		"https://example.org/data/?X-Amz-Signature=supersecret",
		"https://example.org/data/?token=apitoken123",
		"https://example.org/data/?",
		"https://example.org/data/#supersecret",
		"https://example.org/data/#",
		"file:///srv/data",
		"FILE://host/share",
	} {
		if _, _, err := ParseExternalURI(bad); err == nil {
			t.Errorf("ParseExternalURI(%q) unexpectedly succeeded", bad)
		} else if strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "apitoken123") {
			t.Errorf("ParseExternalURI(%q) leaked credential in error: %v", bad, err)
		}
	}
}

func TestProvenanceExternalAdmissionRule(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	importer := &InventoryImporter{now: func() time.Time { return now }}
	listing := ImportedListing{
		ManifestSHA256:    strings.Repeat("a", 64),
		Whole:             true,
		OfStorage:         true,
		ListingStartedAt:  &now,
		ListingFinishedAt: &now,
		Provenance:        ProvenanceExternal,
		TimeBasis:         TimeBasisStated,
	}

	fsID := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{1}}}
	bkID := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{2}}}

	// Admitted on remote/imported Filesystem (allowExternal: true, imported: true).
	if err := importer.refusal(importedListing(fsID, "/tmp/ds"), listing, listingTerms{imported: true, allowExternal: true, maxBytes: maxListingBytes}); err != nil {
		t.Fatalf("remote fs external dataset unexpectedly refused: %v", err)
	}

	// Refused on Bucket and local Filesystem (allowExternal: false).
	for _, tc := range []struct {
		name string
		id   extid.StorageID
	}{
		{"bucket", bkID},
		{"local filesystem", fsID},
	} {
		err := importer.refusal(importedListing(tc.id, "/tmp/ds"), listing, listingTerms{imported: true, allowExternal: false, maxBytes: maxListingBytes})
		var apiErr *apierr.Error
		if !errors.As(err, &apiErr) || apiErr.Code() != apierr.CodeInvalidInventory || apiErr.Details()["reason"] != string(InventoryNotAListing) {
			t.Errorf("%s: refusal = %v, want INVALID_INVENTORY not_a_listing", tc.name, err)
		}
	}

	// Refused when TimeBasis is unknown even on remote fs (must have stated/report time or fallback).
	undated := listing
	undated.TimeBasis = TimeBasisUnknown
	if err := importer.refusal(importedListing(fsID, "/tmp/ds"), undated, listingTerms{imported: true, allowExternal: true, maxBytes: maxListingBytes}); err == nil {
		t.Error("expected external dataset with TimeBasisUnknown to be refused")
	}
}
