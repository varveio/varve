// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
)

// TestARecordWithAnUnknownProviderIsReadAndShown writes two live-listed
// Buckets and a cloud account, then, as a newer binary of the same schema
// version could, gives the first Bucket and the account a provider this
// binary does not know and a setting it does not know, and the second
// Bucket a setting it does not know. Through the client in process and over
// HTTP, each is listed and shown: the first Bucket and the account with
// their provider as stored and no URI or settings, the second with the
// settings this binary knows. A refresh of a path in either Bucket is
// STORAGE_NOT_LISTABLE, a change to any of them INVALID_REQUEST, and the
// stored settings stay as they were, byte for byte.
func TestARecordWithAnUnknownProviderIsReadAndShown(t *testing.T) {
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "db", "varve.db")

	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}

	archiveSlug, logsSlug, region, live := "archive", "logs", "eu-west-1", true
	service := unknownProviderService(store)
	archive := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &archiveSlug, Region: &region, LiveListing: &live})
	logs := addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-logs", Slug: &logsSlug, Region: &region, LiveListing: &live})
	off := false
	for _, storageParam := range []string{"archive", "logs"} {
		registered, err := localClient(t, Backend{Service: service, Store: store}).RegisterPathWithResponse(ctx, storageParam, apiv1.CreatePathRequest{Path: "projects/atlas", Refresh: &off})
		if err != nil || registered.JSON201 == nil {
			t.Fatalf("register = %v %v", err, registered)
		}
	}
	if _, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	stored := giveUnknownProviders(t, database)

	store, err = sqlite.Open(ctx, database)
	if err != nil {
		t.Fatalf("open the record again: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	service = unknownProviderService(store)
	refresher := storage.NewRefresher(store, liveFilesystem{localfs.NewSource("test")}, service, nil)
	backend := Backend{Service: service, Store: store, Observer: refresher, Refresher: refresher}

	for name, client := range clients(t, NewHandler(backend)) {
		t.Run(name, func(t *testing.T) {
			listed, err := client.ListStorageWithResponse(ctx, nil)
			if err != nil || listed.JSON200 == nil || len(listed.JSON200.Items) != 2 {
				t.Fatalf("list storage = %v %v", err, listed)
			}
			for _, storageParam := range []string{"archive", "logs"} {
				shown, err := client.GetStorageWithResponse(ctx, storageParam)
				if err != nil || shown.JSON200 == nil {
					t.Fatalf("show %s = %v %v", storageParam, err, shown)
				}
				listed.JSON200.Items = append(listed.JSON200.Items, *shown.JSON200)
			}
			for _, bucket := range listed.JSON200.Items {
				switch slugOf(bucket) {
				case "archive":
					settings, err := bucket.Settings.AsOpaqueStorageSettings()
					if bucket.Protocol == nil || *bucket.Protocol != "r2" || bucket.URI != "" || err != nil || settings == nil || len(settings) != 0 {
						t.Errorf("archive = provider %s, uri %q, settings %v (decode: %v); want r2, empty URI and empty settings object", providerText(bucket.Protocol), bucket.URI, settings, err)
					}
				case "logs":
					settings, err := bucket.Settings.AsS3Settings()
					if bucket.Protocol == nil || *bucket.Protocol != apiv1.StorageProtocolS3 || bucket.URI != "s3://example-logs" || err != nil || settings.Region != region {
						t.Errorf("logs = provider %s, uri %q, settings %+v (decode: %v); want s3 in %s", providerText(bucket.Protocol), bucket.URI, settings, err, region)
					}
				default:
					t.Errorf("unexpected storage %s", slugOf(bucket))
				}
			}

			accounts := listCloudAccounts(t, client)
			account, err := client.GetCloudAccountWithResponse(ctx, "lab-aws")
			if err != nil || account.JSON200 == nil {
				t.Fatalf("show cloud account = %v %v", err, account)
			}
			if len(accounts) != 1 || accounts[0].Provider != "oci" || account.JSON200.Provider != "oci" || account.JSON200.Aws != nil {
				t.Errorf("cloud accounts = %+v, shown %+v; want provider oci and no settings", accounts, account.JSON200)
			}

			for storageParam, want := range map[string]map[string]any{
				"archive": {"storage_id": archive.String(), "protocol": "r2"},
				"logs":    {"storage_id": logs.String(), "protocol": "s3"},
			} {
				_, err = client.RefreshPathWithResponse(ctx, storageParam, &apiv1.RefreshPathParams{Path: "projects/atlas"}, apiv1.RefreshRequest{})
				failure := wantFailure(t, err, apierr.CodeStorageNotListable, http.StatusConflict)
				wantFailureDetails(t, failure, want)
			}

			for _, change := range []struct{ storage, body, names string }{
				{"archive", `{"description": "changed"}`, `"r2"`},
				{"archive", `{"slug": "renamed"}`, `"r2"`},
				{"logs", `{"description": "changed"}`, `s3 Bucket`},
			} {
				_, err = client.UpdateStorageWithBodyWithResponse(ctx, change.storage, nil, "application/merge-patch+json", strings.NewReader(change.body))
				wantRefusalNaming(t, "change "+change.storage, err, change.names)
			}

			allContainers := true
			params := &apiv1.UpdateStorageParams{AllContainers: &allContainers}
			_, err = client.UpdateStorageWithBodyWithResponse(ctx, "logs", params, "application/merge-patch+json", strings.NewReader("{}"))
			failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
			if field, present := failure.Details()["field"]; present || !strings.Contains(failure.Error(), "s3 Bucket") {
				t.Errorf("patch logs with all_containers: got %q (field %v), want unread-settings refusal with no field", failure.Error(), field)
			}

			_, err = patchCloudAccount(t, client, "lab-aws", `{"name": "changed"}`)
			wantRefusalNaming(t, "change the cloud account", err, `"oci"`)
		})
	}

	if after := storedSettings(t, database); after != stored {
		t.Errorf("stored settings after the reads and refusals = %s, want %s", after, stored)
	}
}

// TestAnUnknownProviderIsRefusedOnCreate adds a cloud account and a Bucket
// of a provider this binary does not know and finds each refused as before
// the schema left the provider open.
func TestAnUnknownProviderIsRefusedOnCreate(t *testing.T) {
	record := newTestRecord(t)
	client := localClient(t, record.backend)

	_, err := client.AddCloudAccountWithBodyWithResponse(t.Context(), "application/json", strings.NewReader(`{"name": "lab-oci", "provider": "oci"}`))
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if failure.Error() != "provider is not aws, gcp or azure" {
		t.Errorf("cloud account refusal = %q", failure.Error())
	}

	slug := "archive"
	_, _, err = record.backend.Service.AddBucket(t.Context(), storage.NewBucket{Provider: "r2", Name: "example-archive", Slug: &slug})
	if err == nil || err.Error() != `unknown bucket provider "r2"` {
		t.Errorf("bucket refusal = %v", err)
	}
	if accounts := listCloudAccounts(t, client); len(accounts) != 0 {
		t.Errorf("cloud accounts after the refusals = %+v", accounts)
	}
}

// TestABucketOfAnUnknownProviderCanBeRemoved removes a Bucket a newer
// binary gave a provider this binary does not know, and finds it removed
// as one of a known provider is: the answer shows it, and the record no
// longer holds it.
func TestABucketOfAnUnknownProviderCanBeRemoved(t *testing.T) {
	ctx := t.Context()
	client := localClient(t, unknownProviderRecord(t))

	removed, err := client.RemoveStorageWithResponse(ctx, "archive", nil)
	if err != nil || removed.JSON200 == nil {
		t.Fatalf("remove archive = %v %v", err, removed)
	}
	if slugOf(removed.JSON200.Storage) != "archive" || providerText(removed.JSON200.Storage.Protocol) != "r2" {
		t.Errorf("removed = %s of %s, want archive of r2", slugOf(removed.JSON200.Storage), providerText(removed.JSON200.Storage.Protocol))
	}

	listed, err := client.ListStorageWithResponse(ctx, nil)
	if err != nil || listed.JSON200 == nil || len(listed.JSON200.Items) != 0 {
		t.Fatalf("list storage after the removal = %v %v", err, listed)
	}
}

// TestACloudAccountOfAnUnknownProviderCanBeRemoved removes a cloud account
// a newer binary gave a provider this binary does not know, and finds it
// removed as one of a known provider is.
func TestACloudAccountOfAnUnknownProviderCanBeRemoved(t *testing.T) {
	client := localClient(t, unknownProviderRecord(t))

	removed, err := client.RemoveCloudAccountWithResponse(t.Context(), "lab-aws")
	if err != nil || removed.JSON200 == nil {
		t.Fatalf("remove the cloud account = %v %v", err, removed)
	}
	if removed.JSON200.Slug != "lab-aws" || removed.JSON200.Provider != "oci" {
		t.Errorf("removed = %s of %s, want lab-aws of oci", removed.JSON200.Slug, removed.JSON200.Provider)
	}
	if accounts := listCloudAccounts(t, client); len(accounts) != 0 {
		t.Errorf("cloud accounts after the removal = %+v", accounts)
	}
}

// TestACloudAccountWithAnUnknownSettingIsReadAndNotChanged gives an aws
// cloud account, as a newer binary of the same schema version could, a
// setting this binary does not know beside its profile. Through the client
// in process and over HTTP it is listed and shown with its profile, a
// change to it is INVALID_REQUEST naming no field, and its stored settings
// stay as they were, byte for byte.
func TestACloudAccountWithAnUnknownSettingIsReadAndNotChanged(t *testing.T) {
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "db", "varve.db")

	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	profile := "lab"
	account := storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS, AWS: true, AWSProfile: &profile}
	if _, _, err := unknownProviderService(store).AddCloudAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	stored := updateRecord(t, database, `UPDATE cloud_accounts SET settings = '{"aws_profile": "lab", "role_session":  "nightly"}'`)

	store, err = sqlite.Open(ctx, database)
	if err != nil {
		t.Fatalf("open the record again: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	backend := Backend{Service: unknownProviderService(store), Store: store}

	for name, client := range clients(t, NewHandler(backend)) {
		t.Run(name, func(t *testing.T) {
			accounts := listCloudAccounts(t, client)
			shown, err := client.GetCloudAccountWithResponse(ctx, "lab-aws")
			if err != nil || shown.JSON200 == nil || len(accounts) != 1 {
				t.Fatalf("list %+v, show %v %v", accounts, err, shown)
			}
			for _, account := range []apiv1.CloudAccount{accounts[0], *shown.JSON200} {
				if account.Provider != apiv1.CloudProviderAws || account.Aws == nil || account.Aws.Profile == nil || *account.Aws.Profile != profile {
					t.Errorf("cloud account = %+v, want aws with the profile %s", account, profile)
				}
			}

			_, err = patchCloudAccount(t, client, "lab-aws", `{"name": "changed"}`)
			wantRefusalNaming(t, "change the cloud account", err, "aws cloud account")
			var failure *apierr.Error
			if errors.As(err, &failure) && failure.Details()["field"] != nil {
				t.Errorf("refusal names the field %v", failure.Details()["field"])
			}
		})
	}

	if after := storedSettings(t, database); after != stored {
		t.Errorf("stored settings after the reads and refusals = %s, want %s", after, stored)
	}
}

// unknownProviderRecord is a record holding the Bucket archive of the
// provider r2, with no path, and the cloud account lab-aws of the provider
// oci, which no Bucket belongs to, as a newer binary could write them.
func unknownProviderRecord(t *testing.T) Backend {
	t.Helper()
	ctx := t.Context()
	database := filepath.Join(t.TempDir(), "db", "varve.db")

	store, err := sqlite.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	slug, region := "archive", "eu-west-1"
	service := unknownProviderService(store)
	addTestBucket(t, service, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "example-archive", Slug: &slug, Region: &region})
	if _, _, err := service.AddCloudAccount(ctx, storage.NewCloudAccount{Name: "lab-aws", Provider: storage.CloudProviderAWS}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	giveUnknownProviders(t, database)

	store, err = sqlite.Open(ctx, database)
	if err != nil {
		t.Fatalf("open the record again: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	return Backend{Service: unknownProviderService(store), Store: store}
}

// giveUnknownProviders makes, in the closed record at database, what a
// newer binary could write: the Bucket example-archive of the provider r2
// and the cloud account of the provider oci, each with a setting this
// binary does not know, and a setting it does not know beside the settings
// of the Bucket example-logs. It returns the settings stored then.
func giveUnknownProviders(t *testing.T, database string) string {
	t.Helper()
	return updateRecord(t, database,
		`UPDATE bucket_bindings SET provider = 'r2', settings = '{"jurisdiction":  "eu"}' WHERE bucket_name = 'example-archive'`,
		`UPDATE bucket_bindings SET settings = substr(settings, 1, length(settings) - 1) || ', "checksum": "crc64"}' WHERE bucket_name = 'example-logs'`,
		`UPDATE cloud_accounts SET provider = 'oci', settings = '{"tenancy":  "ocid1.tenancy.oc1..example"}'`,
	)
}

// updateRecord runs statements, as a newer binary could, in the closed
// record at database, and returns the settings stored then.
func updateRecord(t *testing.T, database string, statements ...string) string {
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
	return storedSettings(t, database)
}

// storedSettings is the settings text of every Bucket and cloud account in
// the record at database, as stored.
func storedSettings(t *testing.T, database string) string {
	t.Helper()
	db, err := sql.Open("sqlite", database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var settings string
	query := `SELECT group_concat(settings, ' | ') FROM (SELECT settings FROM bucket_bindings UNION ALL SELECT settings FROM cloud_accounts)`
	if err := db.QueryRowContext(t.Context(), query).Scan(&settings); err != nil {
		t.Fatal(err)
	}
	return settings
}

// providerText is the provider a Bucket is shown with, or <none>.
func providerText(provider *apiv1.StorageProtocol) string {
	if provider == nil {
		return "<none>"
	}
	return string(*provider)
}

// unknownProviderService is the storage service over store, without a
// machine to read Filesystems on.
func unknownProviderService(store *sqlite.Store) *storage.Service {
	return teststorage.New(store, storage.Machine{}, storage.Readers{}, nil, nil)
}

// wantRefusalNaming fails unless err is the INVALID_REQUEST refusal of a
// change to a record this binary cannot write again, whose message holds
// names.
func wantRefusalNaming(t *testing.T, operation string, err error, names string) {
	t.Helper()
	failure := wantFailure(t, err, apierr.CodeInvalidRequest, http.StatusBadRequest)
	if !strings.Contains(failure.Error(), names) {
		t.Errorf("%s: refusal %q does not name %s", operation, failure.Error(), names)
	}
}
