// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/swathsource"
	"github.com/varveio/varve/internal/swathtest"
)

// stalledInventory is an inventory whose page reads stall until their
// context ends: it says on started when one begins, and on ended what
// ended it.
type stalledInventory struct {
	swathsource.Inventory
	started chan<- struct{}
	ended   chan<- error
	// release ends a stall the context did not, once the test has
	// failed, so that the server can close.
	release <-chan struct{}
}

func (inventory stalledInventory) Page(ctx context.Context, _ listing.PageRequest) (listing.Page, error) {
	select {
	case inventory.started <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
	case <-inventory.release:
	}
	inventory.ended <- ctx.Err()
	return listing.Page{}, ctx.Err()
}

// TestAnInventoryPageReadEndsWithItsRequest serves, over HTTP, a Bucket
// whose inventory's page reads stall (Inventory.Page), and has the client
// give up once a page is being read: that read, in the inventory reader,
// ends with the request's cancellation. The admission that ends a read a
// read-only server holds too long, or that no one waits for, is
// service's (TestAReadOnlyServerEndsAReadThatStalls and
// TestAReadOnlyServerEndsReadsNoOneWaitsFor); this is the cancellation it
// relies on reaching the reader.
func TestAnInventoryPageReadEndsWithItsRequest(t *testing.T) {
	ctx := t.Context()
	home := Home(t.TempDir())
	store, err := sqlite.Open(ctx, home.DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	record := composeRecord(store, home, "test", nil)
	t.Cleanup(func() { _ = record.close() })
	backend := record.backend()
	created := v1Over(t, backend, home).SwathTestBucket(t, "fixture-bucket")
	seedGroupInventory(t, backend, swathtest.StorageIDOf(t, created), swathtest.Copy(t, swathtest.Dataset(t, swathtest.S3Objects)))

	started, ended, release := make(chan struct{}, 1), make(chan error, 1), make(chan struct{})
	listingread.SetOpenInventoryForTest(record.Reads, func(dataset *reader.Dataset) (swathsource.Inventory, error) {
		inventory, err := swathsource.OpenInventory(dataset)
		return stalledInventory{Inventory: inventory, started: started, ended: ended, release: release}, err
	})
	endpoint := httptest.NewServer(apiHandler(backend))
	t.Cleanup(endpoint.Close)
	t.Cleanup(func() { close(release) })

	asked, giveUp := context.WithCancel(ctx)
	request, err := http.NewRequestWithContext(asked, http.MethodGet, endpoint.URL+"/api/v1/storage/"+created.ID+"/entries?path=a/", nil)
	if err != nil {
		t.Fatal(err)
	}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		if response, err := http.DefaultClient.Do(request); err == nil {
			_ = response.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("no page of the inventory was read")
	}
	giveUp()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the page read ended with %v, want the request's cancellation", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the page read went on after its request was given up")
	}
	<-answered
}
