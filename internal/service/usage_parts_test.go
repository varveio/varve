// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// TestUsagePartsKeepTheBaseFigures reads each path of a Bucket and of a
// Filesystem twice, once for the base figures alone and once with every
// panel, and requires the same base members from both. Each storage has a
// registration above an asked path, which the panels read and the base
// figures leave out, and a chain of single children, which the panels
// follow down and the base figures do not. On the Filesystem, whose
// registrations are tagged, each part asked for alone is also the same
// part asked for beside panel_path, which follows the chain down.
func TestUsagePartsKeepTheBaseFigures(t *testing.T) {
	ctx := context.Background()

	bucket, id := usageClient(t)
	if err := bucket.importInUse(ctx, id.String(), copySwathTestDataset(t, swathFixture(t, s3Fixture))); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"deep/", "a/c/"} {
		if _, err := bucket.register(ctx, id.String(), apiv1.CreatePathRequest{Path: path, Description: wire.Of("kept"), Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"", "a/", "deep/", "deep/one/", "deep/one/two/", "bulk/", "missing/"} {
		checkBaseFigures(t, bucket, id.String(), path)
	}

	disk, root := bucket.inventoryFilesystem(t)
	writeMachineFiles(t, root, map[string]int{"top/one/two/a.bin": 4000, "top/one/two/b.txt": 5, "side/c.txt": 7, "d.txt": 1})
	dataset := filepath.Join(t.TempDir(), "listing")
	if _, err := command.List(ctx, command.ListOptions{Source: root, Output: dataset, Metadata: filesystemListingTier(), OneFileSystem: true}); err != nil {
		t.Fatal(err)
	}
	if err := bucket.importInUse(ctx, disk.ID, dataset); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"top", "top/one/two"} {
		tags := wire.Of(map[string]*string{"team": new("red")})
		if _, err := bucket.register(ctx, disk.ID, apiv1.CreatePathRequest{Path: path, Description: wire.Of("kept"), Tags: tags, Refresh: new(false)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"", "top", "top/one", "top/one/two", "side"} {
		checkBaseFigures(t, bucket, disk.ID, path)
		for _, part := range everyPart[1:] {
			checkPartBesidePanelPath(t, bucket, disk.ID, path, part)
		}
	}
}

// everyPart asks a usage report for every part.
var everyPart = []apiv1.UsagePart{
	apiv1.UsagePartPanelPath, apiv1.UsagePartUnfiltered, apiv1.UsagePartTimeline, apiv1.UsagePartAges,
	apiv1.UsagePartSizeBands, apiv1.UsagePartTypes, apiv1.UsagePartLargestFiles,
	apiv1.UsagePartLargestOnePercentSizeBytes, apiv1.UsagePartMedianBytes, apiv1.UsagePartDescribed,
	apiv1.UsagePartInspection, apiv1.UsagePartTags, apiv1.UsagePartHints, apiv1.UsagePartKinds, apiv1.UsagePartSpace,
}

// checkBaseFigures fails when the usage report of path, asked for alone, and
// the one asked for with every panel differ in a member they both have.
func checkBaseFigures(t *testing.T, record *v1Record, storage, path string) {
	t.Helper()
	ctx := context.Background()

	alone, err := record.client.GetUsageWithResponse(ctx, storage, &apiv1.GetUsageParams{Path: &path})
	if err != nil {
		t.Fatal(err)
	}
	if alone.StatusCode() != http.StatusOK {
		t.Fatalf("usage report of %q = %s", path, alone.Body)
	}
	parts, err := record.client.GetUsageWithResponse(ctx, storage, &apiv1.GetUsageParams{Path: &path, Include: &everyPart})
	if err != nil {
		t.Fatal(err)
	}
	if parts.StatusCode() != http.StatusOK {
		t.Fatalf("usage report of %q with every part = %s", path, parts.Body)
	}

	var base, withParts map[string]any
	if err := json.Unmarshal(alone.Body, &base); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(parts.Body, &withParts); err != nil {
		t.Fatal(err)
	}
	if _, ok := withParts["panel_path"]; !ok {
		t.Fatalf("usage report of %q with every part has no panel_path: %s", path, parts.Body)
	}
	for member, value := range base {
		if !reflect.DeepEqual(withParts[member], value) {
			t.Errorf("%s %q: %s alone = %v, with every part = %v", storage, path, member, value, withParts[member])
		}
	}
}

// checkPartBesidePanelPath fails when part of the usage report of path, asked
// for alone, differs from the same part asked for beside panel_path.
func checkPartBesidePanelPath(t *testing.T, record *v1Record, storage, path string, part apiv1.UsagePart) {
	t.Helper()

	var answers [2]map[string]any
	for index, include := range [][]apiv1.UsagePart{{part}, {part, apiv1.UsagePartPanelPath}} {
		response, err := record.client.GetUsageWithResponse(context.Background(), storage, &apiv1.GetUsageParams{Path: &path, Include: &include})
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode() != http.StatusOK {
			t.Fatalf("usage report of %q with %v = %s", path, include, response.Body)
		}
		if err := json.Unmarshal(response.Body, &answers[index]); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(answers[0][string(part)], answers[1][string(part)]) {
		t.Errorf("%s %q: %s alone = %v, beside panel_path = %v", storage, path, part, answers[0][string(part)], answers[1][string(part)])
	}
}
