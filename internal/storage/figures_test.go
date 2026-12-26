// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/usage"
)

// figuresRepository holds one storage's figures source and answers a
// publication with published.
type figuresRepository struct {
	Repository
	source    FiguresSource
	sourced   bool
	published error
}

func (repository *figuresRepository) FiguresSource(context.Context, extid.StorageID) (FiguresSource, error) {
	repository.sourced = true
	return repository.source, nil
}

func (repository *figuresRepository) PublishFigures(context.Context, FiguresPublication) (int, error) {
	return len(repository.source.Automatic), repository.published
}

// GetInventoryRecord is the record of a listing that began and ended,
// whose read of the registered paths the publication carries.
func (repository *figuresRepository) GetInventoryRecord(_ context.Context, id extid.Payload) (InventoryRecord, error) {
	started := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	return InventoryRecord{ID: id, Result: &InventoryResult{ListingStartedAt: &started, ListingFinishedAt: started.Add(time.Hour)}}, nil
}

// figuresListing counts a listing, or fails with failed.
type figuresListing struct {
	FiguresCounter
	read   bool
	failed error
}

func (listing *figuresListing) ReadFigures(context.Context, extid.StorageID, FiguresSource, usage.FiguresRequest) (usage.Figures, error) {
	listing.read = true
	return usage.Figures{Paths: map[string]usage.PathFigures{"": {}}}, listing.failed
}

func (*figuresListing) ReadFiguresWindows(context.Context, extid.StorageID, FiguresSource, map[string]observation.Kind, *time.Time, *time.Time) (map[string]ObservationWindow, error) {
	return nil, nil
}

// AnalyzeInventory refuses in the order of the contract's checks, before it
// reads the listing: a Filesystem first, then a storage with no inventory
// in use, then an imported listing of one prefix, even with no location,
// then a listing with no location; and it answers a count the record
// refused, or one whose listing moved to a later version, as
// INVENTORY_CONFLICT with the reason.
func TestAnalyzeInventoryChecksInOrder(t *testing.T) {
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	filesystem := extid.StorageID{ID: extid.ID{Type: extid.Filesystem, Payload: extid.Payload{2}}}
	inventory := extid.Payload{3}
	prefix := "a/"
	inUse := InventoryHandleRecord{InventoryID: &inventory, Location: "/listings/a", ManifestSHA256: "m"}

	for _, test := range []struct {
		name      string
		id        extid.StorageID
		source    FiguresSource
		published error
		read      error
		code      apierr.Code
		reason    string
	}{
		{"filesystem", filesystem, FiguresSource{Handle: inUse}, nil, nil, apierr.CodeNotImplemented, ""},
		{"no inventory", bucket, FiguresSource{}, nil, nil, apierr.CodeInventoryRequired, "no_inventory"},
		{"prefix with no location", bucket, FiguresSource{Handle: InventoryHandleRecord{InventoryID: &inventory}, ScopePrefix: &prefix}, nil, nil, apierr.CodeInventoryNotUsable, "outside_prefix"},
		{"no location", bucket, FiguresSource{Handle: InventoryHandleRecord{InventoryID: &inventory}}, nil, nil, apierr.CodeInventoryNotUsable, "unreadable"},
		{"inventory changed", bucket, FiguresSource{Handle: inUse}, &FiguresChangedError{Change: FiguresInventoryChanged}, nil, apierr.CodeInventoryConflict, "inventory"},
		{"registrations changed", bucket, FiguresSource{Handle: inUse}, &FiguresChangedError{Change: FiguresRegistrationsChanged, Current: &inventory}, nil, apierr.CodeInventoryConflict, "registrations"},
		{"later version leased", bucket, FiguresSource{Handle: inUse}, nil, &FiguresChangedError{Change: FiguresInventoryChanged, Current: &inventory}, apierr.CodeInventoryConflict, "inventory"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &figuresRepository{source: test.source, published: test.published}
			listing := &figuresListing{failed: test.read}
			service := newTestService(repository, Machine{}, Readers{Figures: listing}, nil, nil)

			_, err := service.AnalyzeInventory(t.Context(), test.id, FiguresOptions{})
			var refusal *apierr.Error
			if !errors.As(err, &refusal) || refusal.Code() != test.code {
				t.Fatalf("AnalyzeInventory = %v, want %s", err, test.code)
			}
			if reason := refusal.Details()["reason"]; test.reason != "" && reason != test.reason {
				t.Errorf("reason = %v, want %s", reason, test.reason)
			}
			counted := test.published != nil || test.read != nil
			if listing.read != counted || !repository.sourced {
				t.Errorf("listing read %t, source read %t; want %t, true", listing.read, repository.sourced, counted)
			}
		})
	}
}

// AnalyzeInventory times its analysis with the clock as read, not cut to
// the microsecond: cutting would drop the monotonic reading that keeps an
// elapsed time right when the wall clock steps back.
func TestAnalyzeInventoryTimesWithTheRawClock(t *testing.T) {
	bucket := extid.StorageID{ID: extid.ID{Type: extid.Bucket, Payload: extid.Payload{1}}}
	inventory := extid.Payload{3}
	repository := &figuresRepository{source: FiguresSource{Handle: InventoryHandleRecord{InventoryID: &inventory, Location: "/listings/a", ManifestSHA256: "m"}}}

	// Every read after the first is 300ns later, so the elapsed time is
	// 300ns from the raw clock and a whole number of microseconds from a
	// cut one, whatever the first read's nanoseconds.
	start := time.Now()
	reads := 0
	clock := func() time.Time {
		reads++
		if reads == 1 {
			return start
		}
		return start.Add(300 * time.Nanosecond)
	}
	service := newTestService(repository, Machine{}, Readers{Figures: &figuresListing{}}, clock, nil)

	analysis, err := service.AnalyzeInventory(t.Context(), bucket, FiguresOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.Elapsed != 300*time.Nanosecond {
		t.Errorf("elapsed = %v, want 300ns", analysis.Elapsed)
	}
}
