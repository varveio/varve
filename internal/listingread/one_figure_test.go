// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/swathtest"
)

// figureProbe is a fixture's record with its inventory in use.
type figureProbe struct {
	*v1Record
	storage       string
	root, machine string
	receipt       *apiv1.InventoryResult
}

func (p *figureProbe) usageAt(t *testing.T, path string) apiv1.PathUsage {
	t.Helper()
	got, err := p.Usage(t.Context(), p.storage, apiv1.GetUsageParams{Path: &path, View: new(apiv1.UsageViewLargest)})
	if err != nil {
		t.Fatalf("getUsage at %q: %v", path, err)
	}
	return got
}

// summaryAt is the usage at path with no view, which a Bucket inventory
// with usage.SummaryTargetRows objects for each target counts with
// Summarize instead of reading each object; a fixture's few are read.
func (p *figureProbe) summaryAt(t *testing.T, path string) apiv1.PathUsage {
	t.Helper()
	got, err := p.Usage(t.Context(), p.storage, apiv1.GetUsageParams{Path: &path})
	if err != nil {
		t.Fatalf("getUsage summary at %q: %v", path, err)
	}
	return got
}

// machineUsage is the machine's usage at path, or of the whole machine.
func (p *figureProbe) machineUsage(t *testing.T, path *string) *swathtest.Figures {
	response, err := p.Client.GetMachineUsageWithResponse(t.Context(), p.machine, &apiv1.GetMachineUsageParams{Path: path})
	if err != nil || response.JSON200 == nil {
		t.Fatalf("getMachineUsage at %v = %v, %s", swathtest.Deref(path), err, response.Body)
	}
	return swathtest.OfMeasure(response.JSON200.Subtree)
}

// figureReaders are the readers of a path's figures, each named by its
// operation and the part of the answer read; getUsage, first, is the one
// the others are compared with. refreshPath is last: it republishes.
type figureReader struct {
	name string
	read func(t *testing.T, p *figureProbe, path string) *swathtest.Figures
}

var figureReaders = []figureReader{
	{"getUsage", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		return swathtest.OfMeasure(p.usageAt(t, path).Subtree)
	}},
	{"getUsage summary", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		return swathtest.OfMeasure(p.summaryAt(t, path).Subtree)
	}},
	{"getUsage summary registered", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		items := p.summaryAt(t, path).Registered
		if at := slices.IndexFunc(items, func(item apiv1.UsageRegisteredPath) bool { return item.Path == path }); at >= 0 {
			return swathtest.OfMeasure(items[at].Subtree)
		}
		return nil
	}},
	{"getUsage registered", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		items := p.usageAt(t, path).Registered
		if at := slices.IndexFunc(items, func(item apiv1.UsageRegisteredPath) bool { return item.Path == path }); at >= 0 {
			return swathtest.OfMeasure(items[at].Subtree)
		}
		return nil
	}},
	{"getUsage largest", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		if largest := p.usageAt(t, path).Largest; largest != nil && len(*largest) > 0 && (*largest)[0].Path == path {
			return swathtest.OfMeasure((*largest)[0].Subtree)
		}
		return nil
	}},
	{"getUsage child of parent", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		children := p.usageAt(t, swathtest.ParentOf(path)).Children
		if at := slices.IndexFunc(children, func(child apiv1.UsageChild) bool { return child.Path != nil && *child.Path == path }); at >= 0 {
			return swathtest.OfMeasure(children[at].Subtree)
		}
		return nil
	}},
	{"listEntries of parent", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		page, err := p.Entries(t.Context(), p.storage, apiv1.ListEntriesParams{Path: new(swathtest.ParentOf(path)), Limit: new(1000)})
		if err != nil {
			t.Fatal(err)
		}
		if at := slices.IndexFunc(page.Items, func(item apiv1.Entry) bool { return item.Path != nil && *item.Path == path }); at >= 0 {
			return swathtest.OfFacts(page.Items[at].Subtree)
		}
		return nil
	}},
	{"getPath", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		registered, err := p.Path(t.Context(), p.storage, path)
		if err != nil || registered.Observation == nil {
			t.Fatalf("getPath %q = %+v, %v, want an observation", path, registered, err)
		}
		return swathtest.OfFacts(registered.Observation.Subtree)
	}},
	{"getPathPatterns", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		response, err := p.Client.GetPathPatternsWithResponse(t.Context(), p.storage, &apiv1.GetPathPatternsParams{Path: &path})
		if err != nil || response.JSON200 == nil {
			t.Fatalf("getPathPatterns at %q = %v, %v", path, err, string(response.Body))
		}
		return swathtest.OfMeasure(response.JSON200.Subtree)
	}},
	{"queryPaths group", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		result, err := p.Query(t.Context(), apiv1.PathQuery{Filter: &apiv1.PathFilter{StorageIds: new([]string{p.storage})},
			GroupBy: new([]apiv1.Key{"probe"}), Include: new([]apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups})})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range result.Groups["probe"].Values {
			if row.Value != nil && *row.Value == "p:"+path {
				return &swathtest.Figures{Files: row.FileCount, Size: row.SizeBytes, Allocated: row.AllocatedBytes, Unsized: row.UnsizedFiles, Unmeasured: row.UnmeasuredEntries}
			}
		}
		return nil
	}},
	{"getInventory result", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		r := p.receipt
		return &swathtest.Figures{Files: &r.FileCount, Size: r.SizeBytes, Allocated: r.AllocatedBytes, Unsized: *r.UnsizedFiles, Unmeasured: r.UnmeasuredEntries}
	}},
	{"getMachineUsage", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		return p.machineUsage(t, new(filepath.Join(p.root, filepath.FromSlash(path))))
	}},
	{"getMachineUsage of the machine", func(t *testing.T, p *figureProbe, _ string) *swathtest.Figures { return p.machineUsage(t, nil) }},
	{"refreshPath", func(t *testing.T, p *figureProbe, path string) *swathtest.Figures {
		result, err := p.Refresh(t.Context(), p.storage, path, apiv1.RefreshRequest{Source: new(apiv1.SourceInventory), RequireFull: new(false)})
		if err != nil || result.Registration == nil || result.Registration.Observation == nil {
			t.Fatalf("refreshPath %q = %+v, %v, want the registered path's observation", path, result, err)
		}
		return swathtest.OfFacts(result.Registration.Observation.Subtree)
	}},
}

// figureOperations are the operations whose answer carries a path's
// figures that no reader above reads, each with the reason. The set is
// derived from the contract (a schema with a file_count), so a new
// operation fails TestEveryFigureOperationIsClassified until it is read or
// listed here: no one has to remember it, and a list needs no annotation.
var figureOperations = map[string][]string{
	"a Path's stored observation, as getPath gives it": {"listPaths", "registerPath", "updatePath",
		"relinkPath", "unregisterPath", "applyPathBatch", "addStorage"},
	"an Inventory's result, as getInventory gives it": {"createInventory", "commitInventory",
		"listInventories", "cancelInventory", "deleteInventory", "resumeInventory", "refreshMachine"},
	"queryPaths with its query in the URL, answered alike":                     {"queryPathsGet"},
	"a read made on the machine of a disk, published as refreshPath publishes": {"completePathRefresh"},
	"a live read of an unrecorded Bucket, with no inventory": {"getPublicBucketUsage", "getPublicBucketPathPatterns",
		"listPublicBucketEntries"},
}

func TestEveryFigureOperationIsClassified(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromFile("../../api/v1/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	derived := map[string]bool{}
	for _, item := range doc.Paths.Map() {
		for _, operation := range item.Operations() {
			for code, response := range operation.Responses.Map() {
				if !strings.HasPrefix(code, "2") || response.Value == nil {
					continue
				}
				for _, media := range response.Value.Content {
					if carriesFigures(media.Schema, map[*openapi3.Schema]bool{}) {
						derived[operation.OperationID] = true
					}
				}
			}
		}
	}
	classified := map[string]bool{}
	for _, reader := range figureReaders {
		classified[strings.Fields(reader.name)[0]] = true
	}
	for _, ids := range figureOperations {
		for _, id := range ids {
			classified[id] = true
		}
	}
	for id := range classified {
		if !derived[id] {
			t.Errorf("%s is read or listed as a reader of figures, but its answer carries none", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(derived)) {
		if !classified[id] {
			t.Errorf("%s answers a path's figures: read it in figureReaders or list it in figureOperations with the reason", id)
		}
	}
}

// carriesFigures says whether schema or one it holds has a file_count.
func carriesFigures(schema *openapi3.SchemaRef, seen map[*openapi3.Schema]bool) bool {
	if schema == nil || schema.Value == nil || seen[schema.Value] {
		return false
	}
	value := schema.Value
	seen[value] = true
	if _, ok := value.Properties["file_count"]; ok {
		return true
	}
	held := slices.Concat(value.AllOf, value.OneOf, value.AnyOf, []*openapi3.SchemaRef{value.Items, value.AdditionalProperties.Schema})
	for _, property := range value.Properties {
		held = append(held, property)
	}
	return slices.ContainsFunc(held, func(s *openapi3.SchemaRef) bool { return carriesFigures(s, seen) })
}
