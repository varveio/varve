// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore_test

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	storesqlite "github.com/varveio/varve/internal/sqlite"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/teststorage"
	"github.com/varveio/varve/internal/usage"
)

// overflowingUsage is a Bucket usage report whose GLACIER objects are too many
// for their per-object overhead to fit in int64.
type overflowingUsage struct {
	explore.StorageUsageSource
}

func (overflowingUsage) BucketUsage(context.Context, storage.BucketRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	glacier := usage.ClassGroup{Group: usage.Group{Label: "GLACIER", Measure: usage.Measure{Objects: math.MaxInt64 / 1024, Bytes: 1}}, Billable: 1}
	result := usage.Result{Classes: []usage.ClassGroup{glacier}, DirectClasses: []usage.ClassGroup{glacier}}
	result.Total, result.Scoped, result.Direct = glacier.Measure, glacier.Measure, glacier.Measure

	return result, usage.Run{}, nil
}

// UsageLimits are the defaults, and BucketFiles places no object: a usage
// report reads the whole listing.
func (overflowingUsage) UsageLimits() explore.UsageLimits {
	return explore.UsageLimits{Rows: explore.UsageReadLimit, Folders: explore.UsageFolderLimit}
}

func (overflowingUsage) BucketFiles(context.Context, storage.BucketRecord, extid.StorageID, storage.InventoryHandleRecord, string) (*int64, error) {
	return nil, nil
}

func (overflowingUsage) FilesystemUsage(context.Context, storage.FilesystemRecord, explore.StorageUsageRequest) (usage.Result, usage.Run, error) {
	return usage.Result{}, usage.Run{}, errors.New("not a Filesystem")
}

// handleInUse is a record in which every storage has an inventory in use,
// a handle with no inventory record behind it.
type handleInUse struct {
	*storesqlite.Store
}

func (handleInUse) GetInventoryHandle(context.Context, extid.StorageID) (storage.InventoryHandleRecord, bool, error) {
	return storage.InventoryHandleRecord{}, true, nil
}

// TestUsageFailsWhenItsEstimateOverflows: under a price line every
// usage report row carries an estimate, so one that cannot be computed fails the
// usage report rather than wrapping or going missing.
func TestUsageFailsWhenItsEstimateOverflows(t *testing.T) {
	store := openTestStore(context.Background(), t, filepath.Join(t.TempDir(), "varve.db"))
	writer := teststorage.New(store, storage.Machine{Files: localfs.Inspector{}}, storage.Readers{}, nil, nil)
	id := addTestBucket(t, writer, storage.NewBucket{Provider: storage.BucketProviderS3, Name: "archive", Options: map[string]string{"region": "us-east-1"}})
	service := teststorage.NewExplore(handleInUse{store}, explore.Readers{Usages: overflowingUsage{}}, nil)

	_, err := service.Summarize(context.Background(), id, "", explore.UsageQuery{Depth: 1})
	var portable *apierr.Error
	if !errors.As(err, &portable) || portable.Code() != apierr.CodeUnavailable || !strings.Contains(err.Error(), "overflowed") {
		t.Fatalf("usage report = %v, want UNAVAILABLE naming the overflow", err)
	}
}

// TestAnAssumedPriceLineIsAnotherOne: asserting an Azure container's flat
// namespace changes whether its prices are assumed and nothing else of its
// price line, and no kept answer or cursor of the one serves the other. The
// identity is unexported, and only a second read of a large level would show it.
func TestAnAssumedPriceLineIsAnotherOne(t *testing.T) {
	line := func(options map[string]string) string {
		cost, err := bucketContentsCost(storage.BucketRecord{
			Provider: storage.BucketProviderAzure, Options: options,
			Pricing: storage.BucketPricing{Region: new("eastus"), AccountKind: new("StorageV2"), Redundancy: new("LRS")},
		})
		if err != nil {
			t.Fatal(err)
		}
		return cost.identity()
	}
	if assumed, asserted := line(nil), line(map[string]string{"assume_flat": "true"}); assumed == "" || assumed == asserted {
		t.Errorf("the price line is %q assumed and %q asserted, want two", assumed, asserted)
	}
}
