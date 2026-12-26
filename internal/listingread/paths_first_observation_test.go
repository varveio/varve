// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// TestFirstObservationOfADeniedBucket registers a path of a Bucket whose
// provider denies the live listing, through the composed backend: its
// first observation failed with STORAGE_UNREACHABLE naming the Bucket and
// access_denied, as refreshPath of the path answers.
func TestFirstObservationOfADeniedBucket(t *testing.T) {
	ctx := context.Background()
	opened := openV1Record(t)
	home := opened.home
	id := swathtest.StorageIDOf(t, opened.SwathTestBucket(t, "denied-bucket"))
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	record := composeRecord(store, home, "test", nil)
	t.Cleanup(func() { _ = record.close() })
	listingread.SetResolverOpenLiveForTest(record.Resolver, func(context.Context, storage.BucketRecord, bool) (swathsource.Lister, error) {
		return &walkLister{walkErr: fmt.Errorf("secret provider message: %w", listing.ErrAuth)}, nil
	})
	client, err := apiclient.Local(apiHandler(record.backend()))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"storage_id": id.String(), "reason": "access_denied"}

	created, err := client.RegisterPathWithResponse(ctx, id.String(), apiv1.CreatePathRequest{Path: "runs/"})
	if err != nil || created.JSON201 == nil {
		t.Fatalf("createPath = %v %s", err, created.Body)
	}
	refresh := created.JSON201.Refresh
	if refresh.Outcome != apiv1.RegistrationRefreshOutcomeFailed || refresh.Error == nil || refresh.Error.Code != apiv1.ErrorCodeSTORAGEUNREACHABLE || fmt.Sprint(refresh.Error.Details) != fmt.Sprint(want) {
		t.Fatalf("createPath refresh = %+v", refresh.Error)
	}
	if strings.Contains(string(created.Body), "secret") {
		t.Fatalf("createPath = %s, with the provider's message", created.Body)
	}

	_, err = client.RefreshPathWithBodyWithResponse(ctx, id.String(), &apiv1.RefreshPathParams{Path: "runs/"}, "application/json", strings.NewReader(`{}`))
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeStorageUnreachable || fmt.Sprint(failure.Details()) != fmt.Sprint(want) {
		t.Fatalf("refreshPath = %v", err)
	}
}
