// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

func TestValidateFacetRequestAndQuery(t *testing.T) {
	keys32 := make([]string, storage.MaxFacetKeys)
	for i := range keys32 {
		keys32[i] = fmt.Sprintf("k%02d", i)
	}
	keys33 := append(append([]string(nil), keys32...), "k32")
	emptyKeys := []string{}
	oneKey := []string{"format"}
	dupKeys := []string{"format", "format"}
	badKey := []string{"Format"}
	zero := 0
	one := 1
	limit500 := 500
	limit501 := 501

	tests := []struct {
		name      string
		include   bool
		facets    *[]string
		limit     *int
		wantLimit int
		wantCode  apierr.Code
		wantField string
	}{
		{"disabled and omitted", false, nil, nil, 0, "", ""},
		{"disabled with facets", false, &oneKey, nil, 0, apierr.CodeInvalidRequest, "facets"},
		{"disabled with empty facets", false, &emptyKeys, nil, 0, apierr.CodeInvalidRequest, "facets"},
		{"disabled with facet_limit", false, nil, &one, 0, apierr.CodeInvalidRequest, "facet_limit"},
		{"enabled missing facets", true, nil, nil, 0, apierr.CodeInvalidRequest, "facets"},
		{"enabled empty facets", true, &emptyKeys, nil, 0, apierr.CodeInvalidRequest, "facets"},
		{"enabled default limit", true, &oneKey, nil, storage.DefaultFacetLimit, "", ""},
		{"enabled 32 keys", true, &keys32, &limit500, 500, "", ""},
		{"enabled 33 keys", true, &keys33, nil, 0, apierr.CodeInvalidRequest, "facets"},
		{"duplicate key", true, &dupKeys, nil, 0, apierr.CodeInvalidRequest, "facets"},
		{"invalid key grammar", true, &badKey, nil, 0, apierr.CodeInvalidKey, ""},
		{"limit 0 refused", true, &oneKey, &zero, 0, apierr.CodeInvalidRequest, "facet_limit"},
		{"limit 501 refused", true, &oneKey, &limit501, 0, apierr.CodeInvalidRequest, "facet_limit"},
		{"limit 1 ok", true, &oneKey, &one, 1, "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := storage.ValidateFacetRequest(tc.include, tc.facets, tc.limit)
			if tc.wantCode == "" {
				if err != nil || got != tc.wantLimit {
					t.Fatalf("ValidateFacetRequest = (%d, %v), want (%d, nil)", got, err, tc.wantLimit)
				}
				return
			}
			var failure *apierr.Error
			if !errors.As(err, &failure) || failure.Code() != tc.wantCode {
				t.Fatalf("got %v, want code %s", err, tc.wantCode)
			}
			if tc.wantField != "" {
				if field, _ := failure.Details()["field"].(string); field != tc.wantField {
					t.Errorf("field = %q, want %q", field, tc.wantField)
				}
			}
		})
	}

	// PathQuery.ValidateFacets checks.
	if lim, err := (storage.PathQuery{IncludeFacets: true, Facets: []string{"format"}}).ValidateFacets(); err != nil || lim != storage.DefaultFacetLimit {
		t.Fatalf("ValidateFacets default = (%d, %v), want (%d, nil)", lim, err, storage.DefaultFacetLimit)
	}
	if _, err := (storage.PathQuery{IncludeFacets: false, FacetLimit: 10}).ValidateFacets(); err == nil {
		t.Error("ValidateFacets should refuse FacetLimit when IncludeFacets is false")
	}
}

func TestSortFacetBuckets(t *testing.T) {
	buckets := []storage.PathFacetBucket{
		{Value: true, PathCount: 5},
		{Value: false, PathCount: 5},
		{Value: "true", PathCount: 5},
		{Value: "137", PathCount: 5},
		{Value: "a", PathCount: 5},
		{Value: "B", PathCount: 5},
		{Value: json.Number("137"), PathCount: 5},
		{Value: json.Number("2"), PathCount: 5},
		{Value: json.Number("10"), PathCount: 5},
		{Value: math.Copysign(0, -1), PathCount: 5},
		{Value: "winner", PathCount: 20},
		{Value: json.Number("1"), PathCount: 1},
	}

	storage.SortFacetBuckets(buckets)

	want := []storage.PathFacetBucket{
		{Value: "winner", PathCount: 20},
		// Tied at PathCount=5: numbers ascending, then strings bytewise, then bools (false < true).
		{Value: math.Copysign(0, -1), PathCount: 5},
		{Value: json.Number("2"), PathCount: 5},
		{Value: json.Number("10"), PathCount: 5},
		{Value: json.Number("137"), PathCount: 5},
		{Value: "137", PathCount: 5},
		{Value: "B", PathCount: 5},
		{Value: "a", PathCount: 5},
		{Value: "true", PathCount: 5},
		{Value: false, PathCount: 5},
		{Value: true, PathCount: 5},
		{Value: json.Number("1"), PathCount: 1},
	}

	if !reflect.DeepEqual(buckets, want) {
		t.Fatalf("SortFacetBuckets =\n%#v\nwant\n%#v", buckets, want)
	}
}

func TestFacetAccumulator(t *testing.T) {
	acc := storage.NewFacetAccumulator([]string{"k", "empty"})
	acc.Add("k", storage.AttributeKindString, "alpha", 2)
	acc.Add("k", storage.AttributeKindMember, "alpha", 3)
	acc.Add("k", storage.AttributeKindNumber, "10", 5)
	acc.Add("k", storage.AttributeKindBool, "true", 1)
	acc.Add("ignored", storage.AttributeKindString, "x", 99)

	got, err := acc.Build(2)
	if err != nil {
		t.Fatalf("Build(2): %v", err)
	}
	want := []storage.PathAttributeFacet{
		{
			Key: "k",
			Buckets: []storage.PathFacetBucket{
				{Value: json.Number("10"), PathCount: 5},
				{Value: "alpha", PathCount: 5},
			},
			Truncated: true,
		},
		{
			Key:       "empty",
			Buckets:   []storage.PathFacetBucket{},
			Truncated: false,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Build(2) =\n%#v\nwant\n%#v", got, want)
	}

	if _, err := storage.DecodeFacetBucketValue(storage.AttributeKindNumber, "not-a-number"); err == nil {
		t.Fatal("DecodeFacetBucketValue accepted invalid number")
	}
	if _, err := storage.DecodeFacetBucketValue(storage.AttributeKindBool, "maybe"); err == nil {
		t.Fatal("DecodeFacetBucketValue accepted invalid boolean")
	}
}
