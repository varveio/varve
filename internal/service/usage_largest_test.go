// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/apiclient"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// largestItem is an item of usage report.largest as a test states it; cost is
// its monthly_usd, "" for none, and disk its allocated_bytes, 0 for null.
type largestItem struct {
	path    string
	kind    apiv1.EntryKind
	files   int64
	size    int64
	entries int64
	cost    string
	mark    bool
	disk    int64
}

func largestItems(t *testing.T, body []byte) []largestItem {
	t.Helper()
	var answer struct {
		Largest *[]apiv1.UsageLargestEntry `json:"largest"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Largest == nil {
		t.Fatalf("answer has no largest: %s", body)
	}

	items := []largestItem{}
	for _, entry := range *answer.Largest {
		if entry.Subtree.FileCount == nil {
			t.Fatalf("largest entry %q has a null file count", entry.Path)
		}
		item := largestItem{path: entry.Path, kind: entry.Kind, files: *entry.Subtree.FileCount, entries: entry.EntryCount, mark: entry.Registered}
		if entry.Subtree.SizeBytes != nil {
			item.size = *entry.Subtree.SizeBytes
		}
		if entry.Subtree.AllocatedBytes != nil {
			item.disk = *entry.Subtree.AllocatedBytes
		}
		if cost := entry.EstimatedStorageCost; cost != nil && cost.MonthlyUsd != nil {
			item.cost = *cost.MonthlyUsd
		}
		items = append(items, item)
	}

	return items
}

func sameItems(got, want []largestItem) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}

	return true
}

// TestUsageLargestOfABucket asks the production backend for the largest
// entries of a priced Bucket, whose 1400 GiB put the floor at exactly 7 GiB:
// edge/exact.bin, of 7 GiB, is an item and edge/under.bin, a byte less, is
// not; neither is a/many/, of 3 GiB, though a/ counts it as an entry. The
// items are the root, then largest first and by path, each object with its
// own cost at $0.023 a GiB, and the root, which adding the Bucket
// registered, and a/b/ are marked. Without view the answer has
// no largest, and depth still governs children alone.
func TestUsageLargestOfABucket(t *testing.T) {
	ctx := t.Context()
	const gib = 1 << 30
	client := pricedUsageClient(t, newListerRecord(t), []pricedUsageObject{
		{"a/b/c/deep.bin", 300 * gib, "STANDARD"},
		{"a/big.bin", 1000 * gib, "STANDARD"},
		{"a/many/f1", gib, "STANDARD"},
		{"a/many/f2", gib, "STANDARD"},
		{"a/many/f3", gib, "STANDARD"},
		{"edge/exact.bin", 7 * gib, "STANDARD"},
		{"edge/under.bin", 7*gib - 1, "STANDARD"},
		{"pad/p.bin", 83*gib + 1, "STANDARD"},
	})
	registered, err := client.RegisterPathWithResponse(ctx, "priced", apiv1.CreatePathRequest{Path: "a/b/", Refresh: new(false)})
	if err != nil || registered.StatusCode() != 201 {
		t.Fatalf("register a/b/: %v %v", registered, err)
	}

	depth, view := 1, apiv1.UsageViewLargest
	response, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Depth: &depth, View: &view})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("usage: %v %v", response, err)
	}
	prefix, object := apiv1.EntryKindPrefix, apiv1.EntryKindObject
	want := []largestItem{
		{"", prefix, 8, 1400 * gib, 3, "32.200000", true, 0},
		{"a/", prefix, 5, 1303 * gib, 3, "29.969000", false, 0},
		{"a/big.bin", object, 1, 1000 * gib, 0, "23.000000", false, 0},
		{"a/b/", prefix, 1, 300 * gib, 1, "6.900000", true, 0},
		{"a/b/c/", prefix, 1, 300 * gib, 1, "6.900000", false, 0},
		{"a/b/c/deep.bin", object, 1, 300 * gib, 0, "6.900000", false, 0},
		{"pad/", prefix, 1, 83*gib + 1, 1, "1.909000", false, 0},
		{"pad/p.bin", object, 1, 83*gib + 1, 0, "1.909000", false, 0},
		{"edge/", prefix, 2, 14*gib - 1, 2, "0.322000", false, 0},
		{"edge/exact.bin", object, 1, 7 * gib, 0, "0.161000", false, 0},
	}
	if got := largestItems(t, response.Body); !sameItems(got, want) {
		t.Fatalf("largest =\n%+v\nwant\n%+v", got, want)
	}

	plain, err := client.GetUsageWithResponse(ctx, "priced", &apiv1.GetUsageParams{Depth: &depth})
	if err != nil || plain.JSON200 == nil {
		t.Fatalf("usage: %v %v", plain, err)
	}
	if strings.Contains(string(plain.Body), `"largest"`) {
		t.Fatalf("an answer without view has largest: %s", plain.Body)
	}
	withList := *response.JSON200
	withList.Largest = nil
	again, err := json.Marshal(withList)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != strings.TrimSpace(string(plain.Body)) {
		t.Fatalf("with view, but for largest:\n%s\nwithout view:\n%s", again, plain.Body)
	}
}

// TestUsageLargestOfAFilesystem asks the production backend for the
// largest entries of a Filesystem's inventory, whose root holds a folder
// and a file whose names are not UTF-8, a symlink, a FIFO and an empty
// folder besides files: none of them is an item, every one is an entry of
// the root, and the root's 129 bytes count the 5 of the two names that are
// not UTF-8. The items are by space on disk, a block each file, and then
// by path, whatever their lengths. The root's space on disk is the part
// known, as some of its entries' blocks are unknown (*A sum of what is
// known*). They have no cost, and the root, which
// adding the Filesystem registered, and dir/nested are marked. A view the
// operation does not list is refused.
func TestUsageLargestOfAFilesystem(t *testing.T) {
	ctx := t.Context()
	selected := openV1Record(t)
	id, root := selected.InventoryFilesystemID(t)
	if _, err := selected.Register(ctx, id.String(), apiv1.CreatePathRequest{Path: "dir/nested", Refresh: new(false)}); err != nil {
		t.Fatal(err)
	}
	backend, closeBackend, err := OpenBackendWith(ctx, selected.home, "test", testOptions())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeBackend() })
	client, err := apiclient.Local(NewAPIHandler(backend))
	if err != nil {
		t.Fatal(err)
	}
	seedGroupInventory(t, selected.backend, id, swathtest.LocalAt(t, swathtest.LocalEntries, root))

	depth, view := 0, apiv1.UsageViewLargest
	response, err := client.GetUsageWithResponse(ctx, id.String(), &apiv1.GetUsageParams{Depth: &depth, View: &view})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("usage: %v %v", response, err)
	}
	directory, file := apiv1.EntryKindDirectory, apiv1.EntryKindFile
	want := []largestItem{
		{"", directory, 6, 129, 8, "", true, 28672},
		{"dir", directory, 2, 110, 2, "", false, 8192},
		{"a.txt", file, 1, 5, 0, "", false, 4096},
		{"dir/b.txt", file, 1, 10, 0, "", false, 4096},
		{"dir/nested", directory, 1, 100, 1, "", true, 4096},
		{"dir/nested/c.bin", file, 1, 100, 0, "", false, 4096},
		{"z.txt", file, 1, 9, 0, "", false, 4096},
	}
	if got := largestItems(t, response.Body); !sameItems(got, want) {
		t.Fatalf("largest =\n%+v\nwant\n%+v", got, want)
	}

	bad := apiv1.UsageView("smallest")
	_, err = client.GetUsageWithResponse(ctx, id.String(), &apiv1.GetUsageParams{View: &bad})
	if !swathtest.HasCode(err, apierr.CodeInvalidRequest) {
		t.Fatalf("view=smallest = %v, want INVALID_REQUEST", err)
	}
}
