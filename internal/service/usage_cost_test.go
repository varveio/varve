// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

func TestUsageAndGroupStorageCost(t *testing.T) {
	ctx := t.Context()
	record := newListerRecord(t)
	const gib = 1 << 30
	client := pricedUsageClient(t, record, []pricedUsageObject{
		{"atlas/2026/big.bin", 52000 * gib, "STANDARD"},
		{"atlas/drafts/d1.txt", 10 * gib, "STANDARD"},
		{"cold/2019.tar", 290000 * gib, "GLACIER_IR"},
		{"unknown/one", 3 * gib, ""},
	})

	t.Run("priced usage report", func(t *testing.T) {
		got, err := client.GetUsageWithResponse(ctx, "priced", nil)
		if err != nil || got.JSON200 == nil {
			t.Fatalf("usage: %v %v", got, err)
		}
		body := got.JSON200
		assertInventoryCost(t, body.EstimatedStorageCost, "2356.230000", 342010*gib, 1, 3*gib)
		if body.Pricing == nil || body.Pricing.Service != "aws-s3" || body.Pricing.Region != "us-east-1" || body.Pricing.RatesAsOf.Time.IsZero() {
			t.Fatalf("pricing: %s", got.Body)
		}
		seen := map[string]bool{}
		for _, child := range body.Children {
			seen[childPath(child)] = true
			switch childPath(child) {
			case "atlas/":
				assertInventoryCost(t, child.EstimatedStorageCost, "1196.230000", 52010*gib, 0, 0)
			case "cold/":
				assertInventoryCost(t, child.EstimatedStorageCost, "1160.000000", 290000*gib, 0, 0)
			case "unknown/":
				assertInventoryCost(t, child.EstimatedStorageCost, "", 0, 1, 3*gib)
			}
		}
		if len(body.Children) != 3 || !seen["atlas/"] || !seen["cold/"] || !seen["unknown/"] {
			t.Fatalf("children: %s", got.Body)
		}
	})

	t.Run("truncated priced prefix", func(t *testing.T) {
		path := "cold/"
		got, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Path: &path})
		if err != nil || got.JSON200 == nil {
			t.Fatalf("usage: %v %v", got, err)
		}
		if coverage := got.JSON200.Coverage; coverage != apiv1.CoverageTruncated {
			t.Errorf("usage report coverage = %q, want %q", coverage, apiv1.CoverageTruncated)
		}

		registered, err := client.RegisterPathWithResponse(ctx, "priced", apiv1.CreatePathRequest{Path: path, Refresh: new(false)})
		if err != nil || registered.StatusCode() != 201 {
			t.Fatalf("register %s: %v %v", path, registered, err)
		}

		connect := func(context.Context) (*apiv1.ClientWithResponses, func() error, error) {
			return client, func() error { return nil }, nil
		}
		var stdout, stderr bytes.Buffer
		root := cli.New(connect, nil, &stdout, &stderr, cli.BuildInfo{}, cli.Runners{})
		if code := cli.Run(ctx, root, []string{"show", "priced:" + path}); code != 0 {
			t.Fatalf("show exited %d: %s", code, &stderr)
		}
		want := "at least $1,159 a month, storage only. Inventory as of "
		for line := range strings.SplitSeq(stdout.String(), "\n") {
			if cost, ok := strings.CutPrefix(line, "Cost:"); ok {
				if !strings.HasPrefix(strings.TrimSpace(cost), want) {
					t.Errorf("show cost line = %q, want %q after the label", line, want)
				}
				return
			}
		}
		t.Errorf("show output has no cost line: %q", &stdout)
	})

	t.Run("no storage class", func(t *testing.T) {
		path := "unknown/"
		got, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Path: &path})
		if err != nil || got.JSON200 == nil {
			t.Fatalf("usage: %v %v", got, err)
		}
		assertInventoryCost(t, got.JSON200.EstimatedStorageCost, "", 0, 1, 3*gib)
	})

	t.Run("mixed group", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(record.work, "a.txt"), []byte("ninebytes"), 0600); err != nil {
			t.Fatal(err)
		}
		for name, request := range map[string]apiv1.CreatePathRequest{
			"priced": {Path: "atlas/", Tags: wire.Of(map[string]*string{"owner": new("dana")}), Refresh: new(false)},
			"work":   {Path: "a.txt", Tags: wire.Of(map[string]*string{"owner": new("dana")})},
		} {
			got, err := client.RegisterPathWithResponse(ctx, name, request)
			if err != nil || got.StatusCode() != 201 {
				t.Fatalf("register %s: %v %v", name, got, err)
			}
		}
		query := func() apiv1.PathGroup {
			t.Helper()
			got, err := client.QueryPathsWithResponse(ctx, apiv1.PathQuery{
				Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}), GroupBy: new([]string{"owner"}),
				Filter: &apiv1.PathFilter{EffectiveTags: new(apiv1.TagFilter{"owner": {"dana"}})},
			})
			if err != nil || got.JSON200 == nil {
				t.Fatalf("group: %v %v", got, err)
			}
			group := got.JSON200.Groups["owner"]
			if len(group.Values) != 1 || group.Values[0].CostUnknownCount != 1 || len(group.Storages) != 2 || group.Storages[0].Pricing == nil || group.Storages[1].Pricing != nil {
				t.Fatalf("group: %s", got.Body)
			}
			return group
		}
		mixed := query().Values[0]
		assertInventoryCost(t, mixed.EstimatedStorageCost, "1196.230000", 52010*gib, 1, 9)

		got, err := client.GetStorageWithResponse(ctx, "work")
		if err != nil || got.JSON200 == nil {
			t.Fatalf("work storage: %v %v", got, err)
		}
		id, err := extid.Parse(got.JSON200.ID)
		if err != nil {
			t.Fatal(err)
		}
		seedGroupInventory(t, record.backend, extid.StorageID{ID: id}, localDatasetAt(t, localNamesFixture, record.work))
		// a.txt was measured after that listing ended, so the listing's
		// figure would not be added for it (PathGroup); registered again
		// with no measurement of its own, it adds the listing's.
		force := true
		if got, err := client.UnregisterPathWithResponse(ctx, "work", &apiv1.UnregisterPathParams{Path: "a.txt", Force: &force}); err != nil || got.StatusCode() != 200 {
			t.Fatalf("unregister a.txt: %v %v", got, err)
		}
		request := apiv1.CreatePathRequest{Path: "a.txt", Tags: wire.Of(map[string]*string{"owner": new("dana")}), Refresh: new(false)}
		if got, err := client.RegisterPathWithResponse(ctx, "work", request); err != nil || got.StatusCode() != 201 {
			t.Fatalf("register a.txt: %v %v", got, err)
		}
		mixed = query().Values[0]
		cost := mixed.EstimatedStorageCost
		if mixed.SizeBytes == nil || mixed.UnsizedFiles != 1 || mixed.FileCount == nil || *mixed.FileCount != 3 || cost == nil || cost.UnpricedObjects != 1 ||
			cost.UnpricedBytes != nil || cost.MonthlyUsd == nil || *cost.MonthlyUsd != "1196.230000" {
			t.Fatalf("mixed group with an unknown length: %+v, cost %+v", mixed, cost)
		}
	})
}

// TestCostAtAnS3CompatibleEndpointIsAssumed prices a Bucket at an endpoint
// of its own through the production backend: at Amazon S3's list for
// us-east-1, whatever region it is signed for, in a usage report and in
// grouped totals, and each says that the list was assumed.
func TestCostAtAnS3CompatibleEndpointIsAssumed(t *testing.T) {
	ctx := t.Context()
	const gib = 1 << 30
	client := pricedBucketClient(t, newListerRecord(t), `{"slug":"compatible","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"sa-east-1","endpoint_url":"https://minio.example"}}`, []pricedUsageObject{
		{"atlas/big.bin", 52000 * gib, "STANDARD"},
		{"cold/old.tar", 3 * gib, "ARCHIVE"},
	})
	assumed := apiv1.PriceBasisAssumed

	got, err := client.GetUsageWithResponse(ctx, "compatible", nil)
	if err != nil || got.JSON200 == nil {
		t.Fatalf("usage: %v %v", got, err)
	}
	body := got.JSON200
	pricing := body.Pricing
	if pricing == nil || pricing.Service != "aws-s3" || pricing.Region != "us-east-1" || pricing.PriceBasis != apiv1.PriceBasisAssumed {
		t.Fatalf("pricing: %s", got.Body)
	}
	assertInventoryCost(t, body.EstimatedStorageCost, "1196.000000", 52000*gib, 1, 3*gib)
	if basis := body.EstimatedStorageCost.PriceBasis; basis == nil || *basis != assumed {
		t.Fatalf("total cost: %s", got.Body)
	}
	for _, child := range body.Children {
		basis := child.EstimatedStorageCost.PriceBasis
		switch childPath(child) {
		case "atlas/":
			if basis == nil || *basis != assumed {
				t.Fatalf("atlas/ cost: %s", got.Body)
			}
		case "cold/":
			if basis != nil {
				t.Fatalf("cold/, which has no amount, has a price basis: %s", got.Body)
			}
		}
	}

	registered, err := client.RegisterPathWithResponse(ctx, "compatible", apiv1.CreatePathRequest{
		Path: "atlas/", Tags: wire.Of(map[string]*string{"owner": new("kai")}), Refresh: new(false),
	})
	if err != nil || registered.StatusCode() != 201 {
		t.Fatalf("register: %v %v", registered, err)
	}
	grouped, err := client.QueryPathsWithResponse(ctx, apiv1.PathQuery{
		Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}), GroupBy: new([]string{"owner"}),
		Filter: &apiv1.PathFilter{EffectiveTags: new(apiv1.TagFilter{"owner": {"kai"}})},
	})
	if err != nil || grouped.JSON200 == nil {
		t.Fatalf("group: %v %v", grouped, err)
	}
	group := grouped.JSON200.Groups["owner"]
	if len(group.Values) != 1 || len(group.Storages) != 1 || group.Storages[0].Pricing == nil ||
		group.Storages[0].Pricing.PriceBasis != apiv1.PriceBasisAssumed {
		t.Fatalf("group: %s", grouped.Body)
	}
	cost := group.Values[0].EstimatedStorageCost
	assertInventoryCost(t, cost, "1196.000000", 52000*gib, 0, 0)
	if cost.PriceBasis == nil || *cost.PriceBasis != assumed {
		t.Fatalf("group value cost: %s", grouped.Body)
	}
}

// TestGroupCostCountsObjectsAtMinimum groups a path that holds one object
// under its class's least billed size and two that are not: the group's
// cost counts that one object, as the usage report of the same path does, and
// a cost with no such object answers 0, never an absent member.
func TestGroupCostCountsObjectsAtMinimum(t *testing.T) {
	ctx := t.Context()
	record := newListerRecord(t)
	client := pricedUsageClient(t, record, []pricedUsageObject{
		{"atlas/large.bin", 200000, "STANDARD_IA"},
		{"atlas/plain.bin", 5, "STANDARD"},
		{"atlas/small.bin", 5, "STANDARD_IA"},
		{"plain/one.bin", 7, "STANDARD"},
	})
	for path, owner := range map[string]string{"atlas/": "dana", "plain/": "kai"} {
		request := apiv1.CreatePathRequest{Path: path, Tags: wire.Of(map[string]*string{"owner": new(owner)}), Refresh: new(false)}
		if got, err := client.RegisterPathWithResponse(ctx, "priced", request); err != nil || got.StatusCode() != 201 {
			t.Fatalf("register %s: %v %v", path, got, err)
		}
	}

	grouped, err := client.QueryPathsWithResponse(ctx, apiv1.PathQuery{
		Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}), GroupBy: new([]string{"owner"}),
	})
	if err != nil || grouped.JSON200 == nil {
		t.Fatalf("group: %v %v", grouped, err)
	}
	counts := map[string]int64{}
	for _, value := range grouped.JSON200.Groups["owner"].Values {
		if value.Value == nil {
			continue
		}
		cost := value.EstimatedStorageCost
		if cost == nil || cost.ObjectsAtMinimum == nil {
			t.Fatalf("group value %q has no objects_at_minimum: %s", *value.Value, grouped.Body)
		}
		counts[*value.Value] = *cost.ObjectsAtMinimum
	}
	if len(counts) != 2 || counts["dana"] != 1 || counts["kai"] != 0 {
		t.Fatalf("objects at minimum by owner = %v, want dana 1 and kai 0: %s", counts, grouped.Body)
	}

	path := "atlas/"
	usage, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Path: &path})
	if err != nil || usage.JSON200 == nil {
		t.Fatalf("usage: %v %v", usage, err)
	}
	cost := usage.JSON200.EstimatedStorageCost
	if cost == nil || cost.ObjectsAtMinimum == nil || *cost.ObjectsAtMinimum != counts["dana"] {
		t.Fatalf("usage report cost = %+v, want the group's count of %d", cost, counts["dana"])
	}
}

func assertInventoryCost(t *testing.T, cost *apiv1.EstimatedStorageCost, amount string, billable, objects, unpriced int64) {
	t.Helper()
	if cost == nil || cost.BillableBytes != billable || cost.UnpricedObjects != objects ||
		cost.UnpricedBytes == nil || *cost.UnpricedBytes != unpriced ||
		(amount == "" && cost.MonthlyUsd != nil) ||
		(amount != "" && (cost.MonthlyUsd == nil || *cost.MonthlyUsd != amount)) {
		t.Fatalf("cost = %+v, want amount %q, billable %d, unpriced %d objects and %d bytes", cost, amount, billable, objects, unpriced)
	}
}

type pricedUsageObject struct {
	key   string
	size  int64
	class string
}

// pricedUsageClient is pricedBucketClient for the S3 Bucket priced at
// us-east-1.
func pricedUsageClient(t *testing.T, record *listerRecord, objects []pricedUsageObject) *apiv1.ClientWithResponses {
	t.Helper()
	return pricedBucketClient(t, record, `{"slug":"priced","kind":"bucket","protocol":"s3","settings":{"bucket":"example-kept","region":"us-east-1"}}`, objects)
}

// pricedBucketClient adds the S3 Bucket that request, a body of
// addStorage, describes, with an inventory in use that lists objects.
func pricedBucketClient(t *testing.T, record *listerRecord, request string, objects []pricedUsageObject) *apiv1.ClientWithResponses {
	t.Helper()
	ctx := t.Context()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		fmt.Fprint(w, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>example-kept</Name><IsTruncated>false</IsTruncated>`)
		for _, object := range objects {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-11-24T03:10:00Z</LastModified><ETag>"e"</ETag><StorageClass>%s</StorageClass></Contents>`, object.key, object.size, object.class)
		}
		fmt.Fprint(w, "</ListBucketResult>")
	}))
	defer provider.Close()
	location := filepath.Join(t.TempDir(), "listing")
	if _, err := swath.List(ctx, swath.ListOptions{Source: "s3://example-kept", EndpointURL: provider.URL, S3Region: "us-east-1", Anonymous: true, Output: location, Stderr: os.Stderr}); err != nil {
		t.Fatalf("fixture listing: %v", err)
	}
	status, answer := record.serve("POST", "/api/v1/storage", request)
	if status != 201 {
		t.Fatalf("add bucket: %d %v", status, answer)
	}
	typed, err := extid.Parse(answer["storage"].(map[string]any)["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	bucket := extid.StorageID{ID: typed}
	store := record.backend.Store
	binding, err := store.InventoryAttachmentBinding(ctx, bucket)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := checkInventory(ctx, binding, location)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture was listed locally. Seed the listing record directly, since
	// public import deliberately refuses S3 manifests without endpoint identity.
	inventory := extid.Payload{1, 2, 3}
	now := time.Now().UTC()
	_, _, err = store.InsertExternalInventory(ctx, storage.ExternalInventory{
		ID: inventory, StorageID: bucket, Location: location, ImportedAt: now,
		Result: storage.InventoryResult{Coverage: storage.InventoryCoverageTruncated, ListingStartedAt: &now, ListingFinishedAt: now, ManifestSHA256: handle.ManifestSHA256},
	})
	if err != nil {
		t.Fatal(err)
	}
	handle.InventoryID = &inventory
	handle.AttachedAt = now
	if _, err := store.AttachInventoryHandle(ctx, bucket, handle, nil); err != nil {
		t.Fatal(err)
	}
	client, err := apiclient.Local(NewAPIHandler(record.backend))
	if err != nil {
		t.Fatal(err)
	}

	return client
}

func TestGetUsageSort(t *testing.T) {
	const gib = 1 << 30
	client := pricedUsageClient(t, newListerRecord(t), []pricedUsageObject{
		{"a/big", 50 * gib, "STANDARD"},
		{"m/one", 3 * gib, ""},
		{"m/three", 3 * gib, "OUTPOSTS"},
		{"m/two", 0, ""},
		{"z/a/cold", 100 * gib, "GLACIER_IR"},
		{"z/b/deeper/cold", 100 * gib, "GLACIER_IR"},
	})

	for _, test := range []struct {
		order    apiv1.UsageSort
		children []string
		classes  []string
	}{
		{apiv1.UsageSortSizeBytes, []string{"z/", "a/", "m/"}, []string{"GLACIER_IR", "STANDARD", "OUTPOSTS", ""}},
		{apiv1.UsageSortFileCount, []string{"m/", "z/", "a/"}, []string{"GLACIER_IR", "", "OUTPOSTS", "STANDARD"}},
		{apiv1.UsageSortMonthlyUsd, []string{"a/", "z/", "m/"}, []string{"STANDARD", "GLACIER_IR", "OUTPOSTS", ""}},
		{apiv1.UsageSortName, []string{"a/", "m/", "z/"}, []string{"GLACIER_IR", "OUTPOSTS", "STANDARD", ""}},
	} {
		t.Run(string(test.order), func(t *testing.T) {
			body := fetchUsage(t, client, apiv1.GetUsageParams{Sort: &test.order})
			var paths, classes []string
			for _, child := range body.Children {
				paths = append(paths, childPath(child))
			}
			for _, class := range body.Classes {
				name := ""
				if class.StorageClass != nil {
					name = *class.StorageClass
				}
				classes = append(classes, name)
			}
			if !slices.Equal(paths, test.children) {
				t.Errorf("child order = %q, want %q", paths, test.children)
			}
			if !slices.Equal(classes, test.classes) {
				t.Errorf("class order = %q, want %q", classes, test.classes)
			}
		})
	}

	t.Run("depth_2", func(t *testing.T) {
		body := fetchUsage(t, client, apiv1.GetUsageParams{Depth: new(2)})
		if len(body.Children) != 3 || childPath(body.Children[0]) != "z/" {
			t.Fatalf("root children = %+v, want z/, a/, m/", body.Children)
		}

		children := body.Children[0].Children
		if len(children) != 2 || childPath(children[0]) != "z/a/" || childPath(children[1]) != "z/b/" {
			t.Fatalf("z/ children = %+v, want z/a/, z/b/", children)
		}
		if children[1].Subtree.FileCount == nil || *children[1].Subtree.FileCount != 1 || children[1].Subtree.SizeBytes == nil ||
			*children[1].Subtree.SizeBytes != 100*gib || children[1].Children == nil || len(children[1].Children) != 0 {
			t.Fatalf("z/b/ = %+v, want one 100 GiB file and an empty children array", children[1])
		}
		assertInventoryCost(t, children[1].EstimatedStorageCost, "0.400000", 100*gib, 0, 0)
	})

	t.Run("depth_3", func(t *testing.T) {
		body := fetchUsage(t, client, apiv1.GetUsageParams{Depth: new(3)})
		if len(body.Children) == 0 || childPath(body.Children[0]) != "z/" {
			t.Fatalf("root children = %+v, want z/ first", body.Children)
		}
		children := body.Children[0].Children
		if len(children) != 2 || childPath(children[1]) != "z/b/" {
			t.Fatalf("z/ children = %+v, want z/b/ second", children)
		}
		deeper := children[1].Children
		if len(deeper) != 1 || childPath(deeper[0]) != "z/b/deeper/" {
			t.Fatalf("z/b/ children = %+v, want z/b/deeper/", deeper)
		}
		assertInventoryCost(t, deeper[0].EstimatedStorageCost, "0.400000", 100*gib, 0, 0)
	})
}

func fetchUsage(t *testing.T, client *apiv1.ClientWithResponses, params apiv1.GetUsageParams) *apiv1.PathUsage {
	t.Helper()
	got, err := client.GetUsageWithResponse(t.Context(), "priced", &params)
	if err != nil {
		t.Fatal(err)
	}
	if got.JSON200 == nil {
		t.Fatalf("usage: %s", got.Body)
	}

	return got.JSON200
}

// childPath is the exact path of a usage report's child, and "" for a child
// that has none, which no fixture of these tests holds.
func childPath(child apiv1.UsageChild) string {
	if child.Path == nil {
		return ""
	}

	return *child.Path
}
