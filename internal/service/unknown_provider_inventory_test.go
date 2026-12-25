// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/swathtest"
	"github.com/varveio/varve/internal/wire"
)

// TestABucketOfAnUnknownProviderIsNotReadFromItsInventory gives an S3
// Bucket with an inventory in use, as a newer binary of the same schema
// version could, a provider this binary does not know, and finds each read
// of that inventory answered as api/v1/spec/api/refreshPath-buckets.md#what-the-lister-does-not-read says (*What
// the lister does not read*): commitInventory is STORAGE_NOT_LISTABLE, a
// refresh from the inventory INVENTORY_NOT_USABLE, and getUsage and
// listEntries INVALID_REQUEST. A query, with groups or without, reads the
// record alone and still answers.
func TestABucketOfAnUnknownProviderIsNotReadFromItsInventory(t *testing.T) {
	ctx := t.Context()
	client, location := bucketWithInventoryChanged(t, `UPDATE bucket_bindings SET provider = 'r2', settings = '{"jurisdiction": "eu"}'`)

	items, err := client.QueryPathsWithResponse(ctx, apiv1.PathQuery{})
	if err != nil || items.JSON200 == nil {
		t.Fatalf("query without groups = %v %v", err, items)
	}
	if !slices.ContainsFunc(items.JSON200.Items, func(item apiv1.PathQueryItem) bool { return item.Path == "atlas/" }) {
		t.Errorf("query without groups = %s, want atlas/ among its items", items.Body)
	}

	groups := apiv1.PathQuery{Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}), GroupBy: new([]string{"owner"})}
	if grouped, err := client.QueryPathsWithResponse(ctx, groups); err != nil || grouped.JSON200 == nil {
		t.Errorf("grouped query = %v %v, want it answered from the record", err, grouped)
	}
	fromInventory := apiv1.SourceParam(apiv1.SourceInventory)
	reads := []struct {
		name string
		code apierr.Code
		read func() error
	}{
		{"import", apierr.CodeStorageNotListable, func() error {
			_, err := (&swathtest.Record{Client: client}).ImportListing(ctx, "priced", swathtest.Import{Location: location, Use: new(false)})
			return err
		}},
		{"refresh", apierr.CodeInventoryNotUsable, func() error {
			_, err := client.RefreshPathWithResponse(ctx, "priced", &apiv1.RefreshPathParams{Path: "atlas/"}, apiv1.RefreshRequest{Source: new(apiv1.SourceInventory)})
			return err
		}},
		{"usage", apierr.CodeInvalidRequest, func() error {
			// A depth of 2 is read from the listing: stored totals hold
			// the immediate children alone.
			_, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Depth: new(apiv1.UsageDepthParam(2))})
			return err
		}},
		{"entries", apierr.CodeInvalidRequest, func() error {
			_, err := client.ListEntriesWithResponse(ctx, "priced", &apiv1.ListEntriesParams{Source: &fromInventory})
			return err
		}},
	}
	for _, read := range reads {
		var failure *apierr.Error
		if err := read.read(); !errors.As(err, &failure) || failure.Code() != read.code {
			t.Errorf("%s = %v, want %s", read.name, err, read.code)
		}
	}
}

// TestABucketWithAnUnknownSettingIsReadFromItsInventory gives an S3 Bucket
// with an inventory in use, as a newer binary of the same schema version
// could, a setting this binary does not know, and links it to an AWS cloud
// account that has one too. Neither is read from the provider, so neither
// stops a read of the Bucket's inventory: each answers as for any Bucket
// (api/v1/spec/api/refreshPath-buckets.md#what-the-lister-does-not-read).
func TestABucketWithAnUnknownSettingIsReadFromItsInventory(t *testing.T) {
	ctx := t.Context()
	client, _ := bucketWithInventoryChanged(t,
		`INSERT INTO cloud_accounts (cloud_account_id, slug, name, provider, tags, settings, created_at, updated_at)
		VALUES (zeroblob(12), 'lab-aws', 'lab-aws', 'aws', '{}', '{"aws_profile": "lab", "role_session": "nightly"}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`,
		`UPDATE bucket_bindings
		SET cloud_account_pk = (SELECT cloud_account_pk FROM cloud_accounts),
			settings = json_set(settings, '$.jurisdiction', 'eu')`,
	)

	groups := apiv1.PathQuery{Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}), GroupBy: new([]string{"owner"})}
	fromInventory := apiv1.SourceParam(apiv1.SourceInventory)
	reads := []struct {
		name string
		read func() error
	}{
		{"grouped query", func() error {
			_, err := client.QueryPathsWithResponse(ctx, groups)
			return err
		}},
		{"refresh", func() error {
			_, err := client.RefreshPathWithResponse(ctx, "priced", &apiv1.RefreshPathParams{Path: "atlas/"}, apiv1.RefreshRequest{Source: new(apiv1.SourceInventory)})
			return err
		}},
		{"usage", func() error {
			_, err := client.GetUsageWithResponse(ctx, "priced", nil)
			return err
		}},
		{"entries", func() error {
			_, err := client.ListEntriesWithResponse(ctx, "priced", &apiv1.ListEntriesParams{Source: &fromInventory})
			return err
		}},
	}
	for _, read := range reads {
		if err := read.read(); err != nil {
			t.Errorf("%s = %v, want an answer", read.name, err)
		}
	}
}

// TestAStoppedListingOfABucketThisBinaryCannotListIsSettled leaves a
// managed listing of an S3 Bucket pending with no process to carry it and
// gives the Bucket, as a newer binary of the same schema version could, a
// setting or a provider this binary does not know. Settling the listing
// reads only its folder, so listInventories and getInventory answer it
// interrupted, as they do without the change, and removeStorage removes
// the Bucket, as any other is (listInventories; createInventory, *A
// listing that stopped*; patchStorage, *A Bucket this server does not
// change*).
func TestAStoppedListingOfABucketThisBinaryCannotListIsSettled(t *testing.T) {
	interrupted := func(answer map[string]any, orphan string) bool {
		return answer["id"] == orphan && answer["status"] == "interrupted"
	}
	reads := []struct {
		name   string
		answer func(record *listerRecord, orphan string) (int, map[string]any)
		want   func(answer map[string]any, orphan string) bool
	}{
		{"listInventories", func(record *listerRecord, _ string) (int, map[string]any) {
			return record.serve(http.MethodGet, "/api/v1/inventories", "")
		}, func(page map[string]any, orphan string) bool {
			items, _ := page["items"].([]any)
			return slices.ContainsFunc(items, func(item any) bool { return interrupted(item.(map[string]any), orphan) })
		}},
		{"getInventory", func(record *listerRecord, orphan string) (int, map[string]any) {
			return record.serve(http.MethodGet, "/api/v1/inventories/"+orphan, "")
		}, interrupted},
		{"removeStorage", func(record *listerRecord, _ string) (int, map[string]any) {
			return record.serve(http.MethodDelete, "/api/v1/storage/lab?force=true", "")
		}, func(map[string]any, string) bool { return true }},
	}

	for _, test := range []struct {
		name       string
		statements []string
	}{
		{"no change", nil},
		{"an unknown setting", []string{`UPDATE bucket_bindings SET settings = json_set(settings, '$.jurisdiction', 'eu')`}},
		{"an unknown provider", []string{`UPDATE bucket_bindings SET provider = 'r2', settings = '{"jurisdiction": "eu"}'`}},
	} {
		for _, read := range reads {
			record, orphan := stoppedListingChanged(t, test.statements)

			status, answer := read.answer(record, orphan)
			if status != http.StatusOK || !read.want(answer, orphan) {
				t.Errorf("%s: %s = %d %v, want 200 with %s settled", test.name, read.name, status, answer, orphan)
			}
		}
	}
}

// stoppedListingChanged records an S3 Bucket, lab, with a managed listing
// pending and no process to carry it. It closes the record, runs
// statements in it as a newer binary of the same schema version could
// write, and returns the record opened again and the listing's
// inventory ID.
func stoppedListingChanged(t *testing.T, statements []string) (*listerRecord, string) {
	t.Helper()
	record := newListerRecord(t)
	if status, added := record.serve(http.MethodPost, "/api/v1/storage", `{"slug": "lab", "kind": "bucket", "protocol": "s3", "settings": {"bucket": "example-lab", "region": "us-east-1"}}`); status != http.StatusCreated {
		t.Fatalf("add lab: %d %v", status, added)
	}
	orphan := extid.NewInventoryID(record.recordOrphanOf(t, "lab")).String()
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", record.home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	return openListerRecord(t, record.home, record.work), orphan
}

// bucketWithInventoryChanged records an S3 Bucket, priced, with an
// inventory in use and the path atlas/ registered, and a Filesystem, work,
// with a.txt registered, both tagged owner=dana. It closes the record, runs
// statements in it as a newer binary of the same schema version could
// write, and returns a client of the record opened again and the location
// of the Bucket's inventory.
func bucketWithInventoryChanged(t *testing.T, statements ...string) (*apiv1.ClientWithResponses, string) {
	t.Helper()
	ctx := t.Context()
	record := newListerRecord(t)
	client := pricedUsageClient(t, record, []pricedUsageObject{{"atlas/big.bin", 100, "STANDARD"}})
	if err := os.WriteFile(filepath.Join(record.work, "a.txt"), []byte("ninebytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, request := range map[string]apiv1.CreatePathRequest{
		"priced": {Path: "atlas/", Tags: wire.Of(map[string]*string{"owner": new("dana")}), Refresh: new(false)},
		"work":   {Path: "a.txt", Tags: wire.Of(map[string]*string{"owner": new("dana")})},
	} {
		registered, err := client.RegisterPathWithResponse(ctx, name, request)
		if err != nil || registered.StatusCode() != 201 {
			t.Fatalf("register %s: %v %v", name, registered, err)
		}
	}
	if err := record.closeRecord(); err != nil {
		t.Fatal(err)
	}

	location := changeClosedRecord(t, record.home.DatabasePath(), statements)

	record = openListerRecord(t, record.home, record.work)
	client, err := apiclient.Local(NewAPIHandler(record.backend))
	if err != nil {
		t.Fatal(err)
	}

	return client, location
}

// changeClosedRecord runs statements in the closed record at database and
// returns the location of the inventory its one Bucket has in use.
func changeClosedRecord(t *testing.T, database string, statements []string) string {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, statement := range statements {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	var location string
	if err := db.QueryRowContext(t.Context(), `SELECT location FROM inventory_handles`).Scan(&location); err != nil {
		t.Fatal(err)
	}

	return location
}
