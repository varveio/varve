// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// TestUsageAnswerIsWrittenAsTheEncoderWroteIt writes usage reports a
// piece at a time (writeUsageResponse) and compares each with what
// encoding/json's Encoder wrote of the whole answer before, byte for byte:
// nil and empty slices, a null and an absent member, strings an HTML page
// would escape, numbers above 2^53, and a value with fractional numbers,
// which no usage report holds but the writer takes as any value.
func TestUsageAnswerIsWrittenAsTheEncoderWroteIt(t *testing.T) {
	large := int64(1<<53 + 1)
	most := int64(9_223_372_036_854_775_807)
	zero := int64(0)
	nullCount := (*int64)(nil)
	escaped := "<script>&amp;</script>    \"quoted\" \\ \x01 é"
	usd := "0.0000001"
	basis := apiv1.PriceBasisProvider
	kind := apiv1.EntryKindObjectAndPrefix
	observed := wire.Time{Time: time.Date(2026, 11, 24, 3, 10, 0, 192735911, time.FixedZone("east", 3*60*60))}
	raw := []byte{0xff, 0x00, '<'}
	storageClass := "STANDARD"
	hints := map[string]string{"b<": "&", "a": " "}
	cost := &apiv1.EstimatedStorageCost{BillableBytes: most, MonthlyUsd: &usd, PriceBasis: &basis, UnpricedBytes: &large, UnpricedObjects: 3}

	full := apiv1.PathUsage{
		Path:                 escaped,
		Kind:                 &kind,
		ObservedAt:           observed,
		RowObservedAt:        &observed,
		Coverage:             apiv1.CoverageTruncated,
		EstimatedStorageCost: cost,
		Subtree:              apiv1.Measure{FileCount: &large, SizeBytes: &most, AllocatedBytes: nil, UnsizedFiles: large},
		Unregistered:         apiv1.Measure{FileCount: &zero},
		Registered:           []apiv1.UsageRegisteredPath{{Path: escaped, Description: &escaped, Own: apiv1.Measure{FileCount: &zero}}},
		Classes:              []apiv1.UsageClass{{StorageClass: &storageClass, EstimatedStorageCost: *cost}, {StorageClass: nil}},
		Children: []apiv1.UsageChild{
			{DisplayName: escaped, Path: &escaped, Kind: kind, EstimatedStorageCost: cost, ObservedAt: &observed},
			{DisplayName: "�", RawKey: &raw, Children: []apiv1.UsageChild{}},
		},
		ChildrenLeftOut:  &apiv1.UsageChildrenLeftOut{FolderCount: large},
		Entry:            &apiv1.EntryFacts{LastModifiedAt: &observed, SizeBytes: &most},
		Hints:            &hints,
		LargestFiles:     &[]apiv1.UsageFile{},
		UnavailableParts: &[]apiv1.UsagePart{apiv1.UsagePartHints},
		Pricing:          &apiv1.StoragePricing{Currency: apiv1.StoragePricingCurrencyUSD, Dimensions: map[string]string{}, PriceBasis: basis, RatesAsOf: openapi_types.Date{Time: time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)}, Region: "<us>", Service: "s3"},
		TotalsOnly:       true,
		UnreadEntries:    large,
	}
	full.Direct.FileCount = nullCount
	full.Direct.SizeBytes = &large

	values := map[string]any{
		"a usage report of nil slices and null members": usageResponse{},
		"an empty answer of empty slices":               usageResponse{PathUsage: apiv1.PathUsage{Children: []apiv1.UsageChild{}, Classes: []apiv1.UsageClass{}, Registered: []apiv1.UsageRegisteredPath{}}},
		"a full usage report":                           usageResponse{PathUsage: full, MedianBytes: &nullCount, LargestOnePercentSizeBytes: new(&large)},
		"a machine's usage report":                      machineUsageResponse{MachineUsage: apiv1.MachineUsage{Children: full.Children, Hints: &hints, Inputs: []apiv1.MachineUsageInput{}}, MedianBytes: new(&most)},
		"fractional and large numbers": map[string]any{
			"floats":   []float64{0.1, 0.1 + 0.2, 1e21, 1e20, 1e-7, 123456789.125, -0.0, 5e-324, 1.7976931348623157e308},
			"integers": []int64{large, most, -most - 1},
			"nil":      []string(nil),
			"empty":    []string{},
			"null":     nil,
			escaped:    escaped,
		},
	}
	for name, value := range values {
		var before bytes.Buffer
		if err := json.NewEncoder(&before).Encode(value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		written := httptest.NewRecorder()
		if err := writeUsageResponse(written, value); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := written.Body.Bytes(); !bytes.Equal(got, before.Bytes()) {
			t.Errorf("%s is written\n%s\nnot as the encoder wrote it\n%s", name, got, before.Bytes())
		}
	}
}
