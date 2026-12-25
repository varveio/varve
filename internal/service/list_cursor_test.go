// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// TestListCursorsAreTheirOwnLists pages machines, storage and cloud
// accounts of a record the production backend serves, two of each, and
// sends each list's first next_cursor to the other two lists: a cursor is
// valid only with the request that issued it.
func TestListCursorsAreTheirOwnLists(t *testing.T) {
	ctx := t.Context()
	client, cursors := firstCursors(t)

	one := 1
	for name, cursor := range cursors {
		if name != "listMachines" {
			_, err := client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Limit: &one, Cursor: cursor})
			wantInvalidCursor(t, name+" to listMachines", err)
		}
		if name != "listStorage" {
			_, err := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{Limit: &one, Cursor: cursor})
			wantInvalidCursor(t, name+" to listStorage", err)
		}
		if name != "listCloudAccounts" {
			_, err := client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Limit: &one, Cursor: cursor})
			wantInvalidCursor(t, name+" to listCloudAccounts", err)
		}
	}
}

// TestListCursorsEndAtASlug replays each list's first next_cursor with
// its fingerprint kept and its last key replaced by one that is not a
// slug, so no list could have issued it: it is refused, not read as a
// place in the list.
func TestListCursorsEndAtASlug(t *testing.T) {
	ctx := t.Context()
	client, cursors := firstCursors(t)

	one := 1
	_, err := client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Limit: &one, Cursor: endingAt(t, cursors["listMachines"], "!")})
	wantInvalidCursor(t, "listMachines", err)
	_, err = client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{Limit: &one, Cursor: endingAt(t, cursors["listStorage"], "!")})
	wantInvalidCursor(t, "listStorage", err)
	_, err = client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Limit: &one, Cursor: endingAt(t, cursors["listCloudAccounts"], "!")})
	wantInvalidCursor(t, "listCloudAccounts", err)
}

// firstCursors serves a record of two machines, two Buckets and two cloud
// accounts through the production backend, and returns the next_cursor of
// each list's first page of one.
func firstCursors(t *testing.T) (*apiv1.ClientWithResponses, map[string]*string) {
	t.Helper()
	ctx := t.Context()
	home := Home(t.TempDir())
	backend, closeBackend, err := OpenBackend(ctx, home, "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeBackend() })

	for _, slug := range []string{"aa-aws", "zz-aws"} {
		if _, _, err := backend.Service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: slug, Slug: &slug, Provider: storage.CloudProviderAWS}); err != nil {
			t.Fatal(err)
		}
	}
	gcs, region, locationType := storage.BucketProviderGCS, "us", "multi-region"
	for _, name := range []string{"aa-results", "zz-results"} {
		addTestBucket(t, backend.Service, storage.NewBucket{Provider: gcs, Name: name, Pricing: storage.BucketPricing{Location: &region, LocationType: &locationType}})
	}
	addMachines(t, home, "aa-box", "zz-box")

	client, err := apiclient.Local(NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	one := 1
	machines, err := client.ListMachinesWithResponse(ctx, &apiv1.ListMachinesParams{Limit: &one})
	if err != nil || machines.JSON200 == nil || machines.JSON200.NextCursor == nil {
		t.Fatalf("machines = %v", err)
	}
	listed, err := client.ListStorageWithResponse(ctx, &apiv1.ListStorageParams{Limit: &one})
	if err != nil || listed.JSON200 == nil || listed.JSON200.NextCursor == nil {
		t.Fatalf("storage = %v", err)
	}
	accounts, err := client.ListCloudAccountsWithResponse(ctx, &apiv1.ListCloudAccountsParams{Limit: &one})
	if err != nil || accounts.JSON200 == nil || accounts.JSON200.NextCursor == nil {
		t.Fatalf("cloud accounts = %v", err)
	}

	return client, map[string]*string{
		"listMachines":      machines.JSON200.NextCursor,
		"listStorage":       listed.JSON200.NextCursor,
		"listCloudAccounts": accounts.JSON200.NextCursor,
	}
}

// endingAt is cursor with its last key replaced by after and its
// fingerprint kept, spelled as the server spells a cursor.
func endingAt(t *testing.T, cursor *string, after string) *string {
	t.Helper()
	data, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Fingerprint string `json:"f"`
		After       string `json:"a"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil || decoded.Fingerprint == "" || decoded.After == "" {
		t.Fatalf("cursor %s: %v", data, err)
	}

	decoded.After = after
	data, err = json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	forged := base64.RawURLEncoding.EncodeToString(data)

	return &forged
}

// addMachines records machines that are not the server's, a state no
// operation of the contract makes.
func addMachines(t *testing.T, home Home, slugs ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for _, slug := range slugs {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO machines (machine_id, name, created_at, updated_at)
VALUES (randomblob(12), ?, '2026-11-03T12:00:00.000000000Z', '2026-11-03T12:00:00.000000000Z')`, slug); err != nil {
			t.Fatal(err)
		}
	}
}

func wantInvalidCursor(t *testing.T, exchange string, err error) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidCursor || failure.HTTPStatus() != http.StatusBadRequest {
		t.Errorf("%s: %v, want 400 INVALID_CURSOR", exchange, err)
	}
}
