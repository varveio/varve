// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/varveio/swath/reader/listing"
	"github.com/varveio/varve/internal/storage"
)

// TestOpenRefuses checks that Open returns a nil Lister when a backend
// fails to open.
func TestOpenRefuses(t *testing.T) {
	ctx := context.Background()

	if lister, err := Open(ctx, Request{}); lister != nil || err == nil {
		t.Errorf("live without a resource: %v, %v; want nil and an error", lister, err)
	}
	noAccount := storage.BucketRecord{Provider: storage.BucketProviderAzure, Name: "fixture-container"}
	if lister, err := Open(ctx, Request{Bucket: &noAccount}); lister != nil || !errors.Is(err, listing.ErrInvalidRequest) {
		t.Errorf("live Azure container without its storage account: %v, %v; want nil, ErrInvalidRequest", lister, err)
	}

	file, err := os.Create(filepath.Join(t.TempDir(), "file"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if lister, err := Open(ctx, Request{Root: file}); lister != nil || !errors.Is(err, listing.ErrNotDirectory) {
		t.Errorf("live root that is a file: %v, %v; want nil, ErrNotDirectory", lister, err)
	}
}

// TestOpenAzureContainer opens an Azure container live by its storage
// account and name. Opening sends nothing, so no account is reached; the
// resolver, which Open asks for the account's host, answers it here.
func TestOpenAzureContainer(t *testing.T) {
	t.Cleanup(UseHostLookup(func(context.Context, string) ([]string, error) { return []string{"192.0.2.1"}, nil }))

	azure := storage.BucketRecord{Provider: storage.BucketProviderAzure, Namespace: "fixtureacct", Name: "fixture-container"}
	lister, err := Open(context.Background(), Request{Bucket: &azure})
	if err != nil || lister == nil {
		t.Fatalf("live Azure container: %v, %v; want a lister", lister, err)
	}
	if err := lister.Close(); err != nil {
		t.Fatal(err)
	}
}

func describe(entry listing.Entry) string {
	return fmt.Sprintf("%s %q", entry.Kind, entry.Key)
}

// askedWorkers is an Inventory that keeps the workers its last Walk or
// Summarize was asked for.
type askedWorkers struct {
	Inventory
	workers int
}

func (inventory *askedWorkers) Walk(_ context.Context, request listing.WalkRequest, _ func(listing.WalkBatch) error) (listing.WalkSummary, error) {
	inventory.workers = request.Workers
	return listing.WalkSummary{}, nil
}

func (inventory *askedWorkers) Summarize(_ context.Context, _ []listing.Target, options listing.SummaryOptions) ([]listing.TargetSummary, listing.Evidence, error) {
	inventory.workers = options.Workers
	return nil, listing.Evidence{}, nil
}

// TestBoundWorkers checks the workers a bounded inventory's walk and
// summary use, whose zero is one for each processor.
func TestBoundWorkers(t *testing.T) {
	for _, test := range []struct{ bound, asked, want int }{
		{bound: 2, asked: 0, want: 2},
		{bound: 2, asked: 1, want: 1},
		{bound: 2, asked: 8, want: 2},
		{bound: 0, asked: 0, want: 0},
		{bound: 0, asked: 8, want: 8},
	} {
		inner := &askedWorkers{}
		bounded := BoundWorkers(inner, test.bound)
		if _, err := bounded.Walk(t.Context(), listing.WalkRequest{Workers: test.asked}, nil); err != nil || inner.workers != test.want {
			t.Errorf("a walk of %d workers bounded to %d uses %d, %v; want %d", test.asked, test.bound, inner.workers, err, test.want)
		}
		inner.workers = -1
		if _, _, err := bounded.Summarize(t.Context(), nil, listing.SummaryOptions{Workers: test.asked}); err != nil || inner.workers != test.want {
			t.Errorf("a summary of %d workers bounded to %d uses %d, %v; want %d", test.asked, test.bound, inner.workers, err, test.want)
		}
	}
}
