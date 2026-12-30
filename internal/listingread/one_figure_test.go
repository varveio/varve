// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package listingread_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/varveio/varve/internal/swathtest"
)

// figureOperations are the operations whose answer carries a path's
// figures that no reader in swathtest.FigureReaders reads, each with the
// reason. The set is derived from the contract (a schema with a file_count),
// so a new operation fails TestEveryFigureOperationIsClassified until it is
// read or listed here: no one has to remember it, and a list needs no
// annotation.
var figureOperations = map[string][]string{
	"a Path's stored observation, as getPath gives it": {"listPaths", "registerPath", "updatePath",
		"relinkPath", "unregisterPath", "applyPathBatch", "addStorage"},
	"an Inventory's result, as getInventory gives it": {"createInventory", "commitInventory",
		"listInventories", "cancelInventory", "deleteInventory", "resumeInventory", "refreshMachine"},
	"queryPaths with its query in the URL, answered alike":                     {"queryPathsGet"},
	"a read made on the machine of a disk, published as refreshPath publishes": {"completePathRefresh"},
	"what one analysis counted, which no other operation answers":              {"analyzeInventory"},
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
	for _, reader := range swathtest.FigureReaders("getInventory result") {
		classified[strings.Fields(reader.Name)[0]] = true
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
