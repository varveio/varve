// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package explore

import (
	"context"
	"errors"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// usageTarget returns the selected kind and entry for a machine usage report.
func (s *Service) usageTarget(ctx context.Context, id extid.StorageID, path string, handle storage.InventoryHandleRecord, subtree storage.SummaryMeasure) (*EntryKind, *EntryExact, error) {
	kind, entry, _, err := s.usageTargetIssue(ctx, id, path, handle, subtree)
	return kind, entry, err
}

// usageTargetIssue returns the selected entry's kind, file facts and issue.
// The root and prefixes with counted files need no lookup.
func (s *Service) usageTargetIssue(ctx context.Context, id extid.StorageID, path string, handle storage.InventoryHandleRecord, subtree storage.SummaryMeasure) (*EntryKind, *EntryExact, *storage.EntryIssue, error) {
	folder := EntryKindDirectory
	if id.Type == extid.Bucket {
		folder = EntryKindPrefix
	}
	if path == "" || subtree.Files > 0 {
		return &folder, nil, nil, nil
	}
	if id.Type == extid.Bucket {
		return nil, nil, nil, nil
	}

	parent := ""
	if slash := strings.LastIndexByte(path, '/'); slash >= 0 {
		parent = path[:slash]
	}
	read, err := s.inventoryLevel(ctx, id, parent, handle)
	if levelNotListable(err) {
		return nil, nil, nil, nil
	}

	if err != nil {
		return nil, nil, nil, err
	}
	if read.truncated {
		return nil, nil, nil, nil
	}

	for _, entry := range read.entries {
		if string(entry.Key) == path {
			return &entry.Kind, entry.Exact, entry.Issue, nil
		}
	}
	return nil, nil, nil, nil
}

// levelNotListable is a lister's refusal of a level that is not there, is
// not a folder, or lies past a symbolic link or another device
// (entryPathError): what is under it is not in the listing either.
func levelNotListable(err error) bool {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.Code() {
	case apierr.CodeInvalidPath, apierr.CodeNotAContainer, apierr.CodeNoMeaningfulResult:
		return true
	}

	return false
}
