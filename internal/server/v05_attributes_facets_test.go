// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

func TestStorageAttributesWire(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	fsID := extid.Payload{1}
	machineID := extid.Payload{2}
	slug := "work"

	// Empty attributes always serialize as non-nil {}.
	emptyRes := storage.Resource{
		Filesystem: &storage.FilesystemRecord{
			ID:                 fsID,
			Slug:               &slug,
			CurrentLocator:     "file:///mnt/work",
			DeclaredLocator:    "file:///mnt/work",
			Machine:            storage.MachineRef{ID: machineID},
			LiveListing:        true,
			InventoryRetention: storage.RetentionTwo,
			CreatedAt:          now,
			UpdatedAt:          now,
		},
	}
	wireEmpty, err := (Backend{}).storageFromResource(emptyRes)
	if err != nil {
		t.Fatalf("storageFromResource(empty) = %v", err)
	}
	if wireEmpty.Attributes == nil || len(wireEmpty.Attributes) != 0 {
		t.Fatalf("empty Attributes = %#v, want non-nil empty map", wireEmpty.Attributes)
	}

	// Container attributes map cleanly into apiv1.Storage.Attributes.
	withAttrs := emptyRes
	withAttrs.Attributes = map[string]storage.AttributeValue{
		"publisher": "nf-core",
		"formats":   []string{"bam", "fastq"},
	}
	wireAttrs, err := (Backend{}).storageFromResource(withAttrs)
	if err != nil {
		t.Fatalf("storageFromResource(attrs) = %v", err)
	}
	if !reflect.DeepEqual(map[string]any(wireAttrs.Attributes), map[string]any{
		"publisher": "nf-core",
		"formats":   []string{"bam", "fastq"},
	}) {
		t.Errorf("Attributes = %#v", wireAttrs.Attributes)
	}

	// CreateStorageRequest forwards container attributes for Filesystem and Bucket.
	reqAttrs := apiv1.Attributes{"tier": "nvme", "labels": []string{"fast", "local"}}
	fsReq, err := newFilesystem(apiv1.CreateStorageRequest{
		Filesystem: &apiv1.NewFilesystem{Path: "/mnt/work"},
		Attributes: &reqAttrs,
	})
	if err != nil {
		t.Fatalf("newFilesystem = %v", err)
	}
	if !reflect.DeepEqual(fsReq.Attributes, map[string]storage.AttributeValue{"tier": "nvme", "labels": []string{"fast", "local"}}) {
		t.Errorf("newFilesystem.Attributes = %#v", fsReq.Attributes)
	}

	uri := "s3://example-bucket"
	opts := apiv1.OptionValues{"region": "us-east-1"}
	bkReq, err := newBucket(apiv1.CreateStorageRequest{
		URI:        &uri,
		Options:    &opts,
		Attributes: &reqAttrs,
	})
	if err != nil {
		t.Fatalf("newBucket = %v", err)
	}
	if !reflect.DeepEqual(bkReq.Attributes, map[string]storage.AttributeValue{"tier": "nvme", "labels": []string{"fast", "local"}}) {
		t.Errorf("newBucket.Attributes = %#v", bkReq.Attributes)
	}

	// StoragePatch forwards Attributes, RemoveAttributes, AddAttributes, RemoveAttributeValues.
	addMap := map[string][]string{"formats": {"vcf"}}
	remMap := map[string][]string{"labels": {"local"}}
	update, err := storageUpdateFromWire(apiv1.StoragePatch{
		Attributes:            wire.Of(map[string]any{"publisher": "example-org", "old": nil}),
		AddAttributes:         &addMap,
		RemoveAttributeValues: &remMap,
	})
	if err != nil {
		t.Fatalf("storageUpdateFromWire = %v", err)
	}
	if update.RemoveAttributes {
		t.Error("RemoveAttributes = true, want false")
	}
	if !reflect.DeepEqual(update.Attributes, map[string]storage.AttributeValue{"publisher": "example-org", "old": nil}) {
		t.Errorf("update.Attributes = %#v", update.Attributes)
	}
	if !reflect.DeepEqual(update.AddAttributes, addMap) {
		t.Errorf("update.AddAttributes = %#v", update.AddAttributes)
	}
	if !reflect.DeepEqual(update.RemoveAttributeValues, remMap) {
		t.Errorf("update.RemoveAttributeValues = %#v", update.RemoveAttributeValues)
	}

	clearUpdate, err := storageUpdateFromWire(apiv1.StoragePatch{
		Attributes: wire.Null[map[string]any](),
	})
	if err != nil {
		t.Fatalf("storageUpdateFromWire(clear) = %v", err)
	}
	if !clearUpdate.RemoveAttributes {
		t.Error("clearUpdate.RemoveAttributes = false, want true")
	}
}

func TestUpdatePathPatchSetOps(t *testing.T) {
	addMap := map[string][]string{"format": {"bam", "fastq"}}
	remMap := map[string][]string{"stage": {"old"}}
	patch := updatePathPatch(apiv1.PathPatch{
		Attributes:            wire.Of(map[string]any{"seed": 7}),
		AddAttributes:         &addMap,
		RemoveAttributeValues: &remMap,
	})
	if !reflect.DeepEqual(patch.Attributes, map[string]storage.AttributeValue{"seed": 7}) {
		t.Errorf("Attributes = %#v", patch.Attributes)
	}
	if !reflect.DeepEqual(patch.AddAttributes, addMap) {
		t.Errorf("AddAttributes = %#v", patch.AddAttributes)
	}
	if !reflect.DeepEqual(patch.RemoveAttributeValues, remMap) {
		t.Errorf("RemoveAttributeValues = %#v", patch.RemoveAttributeValues)
	}
}

func TestQueryRequestFacetsAndFingerprint(t *testing.T) {
	allowed := queryParameters["GET /api/v1/paths"]
	for _, param := range []string{"facets", "facet_limit"} {
		if !slices.Contains(allowed, param) {
			t.Errorf("GET /api/v1/paths queryParameters missing %q", param)
		}
	}

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	includeFacets := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeFacets}
	facets := []string{"format", "code"}
	limit10 := 10
	limit20 := 20

	q1, err := pathQueryFromWire(apiv1.PathQuery{
		Include:    &includeFacets,
		Facets:     &facets,
		FacetLimit: &limit10,
	}, now, anchorSealer{})
	if err != nil {
		t.Fatalf("pathQueryFromWire(valid) = %v", err)
	}
	if !q1.request.IncludeFacets || !reflect.DeepEqual(q1.request.Facets, facets) || q1.request.FacetLimit != 10 {
		t.Errorf("got IncludeFacets=%t Facets=%v FacetLimit=%d", q1.request.IncludeFacets, q1.request.Facets, q1.request.FacetLimit)
	}

	q2, err := pathQueryFromWire(apiv1.PathQuery{
		Include:    &includeFacets,
		Facets:     &facets,
		FacetLimit: &limit20,
	}, now, anchorSealer{})
	if err != nil {
		t.Fatalf("pathQueryFromWire(limit20) = %v", err)
	}
	if q1.fingerprint == q2.fingerprint {
		t.Errorf("fingerprints equal despite different facet_limit (%s)", q1.fingerprint)
	}

	// Refusals: facets without include:[facets], facet_limit without include:[facets],
	// include:[facets] without facets, facet_limit out of bounds.
	for _, tc := range []struct {
		name string
		body apiv1.PathQuery
	}{
		{"facets without include", apiv1.PathQuery{Facets: &facets}},
		{"facet_limit without include", apiv1.PathQuery{FacetLimit: &limit10}},
		{"include facets without keys", apiv1.PathQuery{Include: &includeFacets}},
		{"facet_limit zero", apiv1.PathQuery{Include: &includeFacets, Facets: &facets, FacetLimit: new(0)}},
		{"facet_limit over 500", apiv1.PathQuery{Include: &includeFacets, Facets: &facets, FacetLimit: new(501)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pathQueryFromWire(tc.body, now, anchorSealer{}); err == nil {
				t.Errorf("%s: expected error, got nil", tc.name)
			}
		})
	}
}

func TestQueryAnswerFacetsAndArrayCount(t *testing.T) {
	q := pathQuery{
		request: storage.PathQuery{
			SkipItems:         true,
			ListAttributeKeys: true,
			IncludeFacets:     true,
			Facets:            []string{"format", "code"},
			FacetLimit:        2,
		},
	}

	res := storage.PathQueryResult{
		Total: 3,
		AttributeKeys: []storage.AttributeKeyCount{
			{Key: "format", PathCount: 3, StringCount: 1, ArrayCount: 2},
		},
		Facets: []storage.PathAttributeFacet{
			{
				Key: "format",
				Buckets: []storage.PathFacetBucket{
					{Value: "bam", PathCount: 2},
					{Value: "fastq", PathCount: 2},
				},
				Truncated: true,
			},
			{
				Key: "code",
				Buckets: []storage.PathFacetBucket{
					{Value: json.Number("137"), PathCount: 2},
					{Value: "137", PathCount: 1},
				},
				Truncated: false,
			},
		},
	}

	ans, err := q.answer(res, explore.GroupPrices{})
	if err != nil {
		t.Fatalf("answer = %v", err)
	}
	if ans.AttributeKeys == nil || len(*ans.AttributeKeys) != 1 || (*ans.AttributeKeys)[0].ArrayCount != 2 {
		t.Fatalf("AttributeKeys = %#v, want ArrayCount=2", ans.AttributeKeys)
	}
	if ans.Facets == nil || len(*ans.Facets) != 2 {
		t.Fatalf("Facets = %#v, want 2 facets", ans.Facets)
	}
	if (*ans.Facets)[0].Key != "format" || !(*ans.Facets)[0].Truncated || len((*ans.Facets)[0].Buckets) != 2 {
		t.Errorf("Facets[0] = %#v", (*ans.Facets)[0])
	}
	if (*ans.Facets)[1].Key != "code" || (*ans.Facets)[1].Truncated || len((*ans.Facets)[1].Buckets) != 2 {
		t.Errorf("Facets[1] = %#v", (*ans.Facets)[1])
	}

	// Empty store result still populates empty facets in request order.
	emptyAns, err := q.answer(storage.PathQueryResult{}, explore.GroupPrices{})
	if err != nil {
		t.Fatalf("answer(empty) = %v", err)
	}
	if emptyAns.Facets == nil || len(*emptyAns.Facets) != 2 {
		t.Fatalf("emptyAns.Facets = %#v, want 2 empty facets", emptyAns.Facets)
	}
	for i, key := range []string{"format", "code"} {
		facet := (*emptyAns.Facets)[i]
		if facet.Key != key || facet.Buckets == nil || len(facet.Buckets) != 0 || facet.Truncated {
			t.Errorf("emptyAns.Facets[%d] = %#v", i, facet)
		}
	}
}

func TestPathMatchStringSets(t *testing.T) {
	record := storage.PathRecord{
		Path: "runs/42",
		Attributes: map[string]storage.AttributeValue{
			"formats": []string{"BAM", "fastq"},
			"note":    "baseline",
			"count":   json.Number("42"),
		},
	}
	match := pathMatch(record, apiv1.Tags{}, []string{"bam"})
	if !reflect.DeepEqual(match.Fields, []apiv1.PathMatchFields{apiv1.PathMatchFieldsAttributes}) {
		t.Errorf("Fields = %v, want [attributes]", match.Fields)
	}
	if !reflect.DeepEqual(match.Keys, []string{"formats"}) {
		t.Errorf("Keys = %v, want [formats]", match.Keys)
	}
}
