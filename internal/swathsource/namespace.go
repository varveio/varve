// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package swathsource

import (
	"github.com/varveio/swath/reader"
	"github.com/varveio/swath/reader/listing"
)

// HierarchicalNamespace is whether namespace, what an Azure storage account
// told a listing or a walk, is hierarchical, and nil when it says neither.
func HierarchicalNamespace(namespace listing.Namespace) *bool {
	switch namespace {
	case listing.NamespaceFlat, listing.NamespaceHierarchical:
		return new(namespace == listing.NamespaceHierarchical)
	}
	return nil
}

// ListedHierarchicalNamespace is HierarchicalNamespace of the account whose
// container the dataset of metadata lists.
func ListedHierarchicalNamespace(metadata reader.Metadata) *bool {
	if metadata.Source == nil || metadata.Source.Namespace == nil {
		return nil
	}
	return HierarchicalNamespace(listing.Namespace(*metadata.Source.Namespace))
}
