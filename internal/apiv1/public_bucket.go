// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package apiv1

// URIUsage carries the same usage figures as a recorded read. Its outer
// storage_id takes precedence over the embedded report's required ID.
type URIUsage struct {
	PathUsage
	URI       string       `json:"uri"`
	StorageID *string      `json:"storage_id,omitempty"`
	Options   OptionValues `json:"options,omitempty"`
}

// URIPathPatterns carries a live path summary identified by its provider URI.
type URIPathPatterns struct {
	PathPatterns
	URI       string       `json:"uri"`
	StorageID *string      `json:"storage_id,omitempty"`
	Options   OptionValues `json:"options,omitempty"`
}

// URIEntries carries one live page identified by its provider URI.
type URIEntries struct {
	EntryPage
	URI       string       `json:"uri"`
	StorageID *string      `json:"storage_id,omitempty"`
	Options   OptionValues `json:"options,omitempty"`
}
