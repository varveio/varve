// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"math"
	"net/http"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

const (
	defaultEntryLimit = 100
	maxEntryLimit     = 1000
)

// ListEntries answers one page of the entries of one level of a storage,
// read from the inventory in use or live as the request and the storage
// allow.
func (ops *operations) ListEntries(ctx context.Context, request apiv1.ListEntriesRequestObject) (apiv1.ListEntriesResponseObject, error) {
	if !ops.servesExplore() {
		return nil, errNotImplemented
	}
	entries, err := entriesRequest(request.Params)
	if err != nil {
		return nil, err
	}
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}
	if request.Params.Anonymous != nil && id.Type == extid.Filesystem {
		return nil, invalidParameter("anonymous", "only a Bucket is read with or without credentials")
	}
	path := ""
	if request.Params.Path != nil {
		path = *request.Params.Path
	}
	// A live read takes its path as given: only an inventory says that a
	// key is absent.
	exact := *entries.Source == storage.EntrySourceLive || request.Params.Exact != nil && *request.Params.Exact

	var page explore.EntryPage
	err = ops.readResolved(ctx, id, path, exact, entries.IncludeAutomatic, func(resolved string) (*extid.Payload, error) {
		path = resolved
		var err error
		page, err = ops.backend.Explore.ListEntries(ctx, id, path, entries)
		return page.InventoryID, err
	})
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}
	body, err := entryPageFromDomain(page, id.Type == extid.Bucket)
	if err != nil {
		return nil, err
	}
	body.Path = path
	body.HiddenAutomaticCount = page.OmittedAutomatic()

	if body.Listing.Source == apiv1.SourceLive {
		return liveEntriesResponse{body, ops.liveInventorySuggestion(ctx, id, true)}, nil
	}
	return apiv1.ListEntries200JSONResponse(body), nil
}

type liveEntriesResponse struct {
	apiv1.EntryPage
	suggestedInventory string
}

// VisitListEntriesResponse writes a live page and its optional inventory step.
func (response liveEntriesResponse) VisitListEntriesResponse(w http.ResponseWriter) error {
	setLiveInventorySuggestion(w, response.suggestedInventory)
	return apiv1.ListEntries200JSONResponse(response.EntryPage).VisitListEntriesResponse(w)
}

// entriesRequest checks the parameters the generated decoder reads as
// plain values against the rules of their schemas.
func entriesRequest(params apiv1.ListEntriesParams) (explore.EntriesRequest, error) {
	request := explore.EntriesRequest{Sort: explore.EntrySortName, Limit: defaultEntryLimit, Cursor: params.Cursor, IncludeAutomatic: params.IncludeAutomatic != nil && *params.IncludeAutomatic}
	source := storage.EntrySourceInventory
	if params.Source != nil {
		if !params.Source.Valid() {
			return explore.EntriesRequest{}, invalidParameter("source", "source must be live or inventory")
		}
		source = storage.EntrySource(*params.Source)
	}
	request.Source = &source

	if params.Anonymous != nil {
		if source != storage.EntrySourceLive {
			return explore.EntriesRequest{}, invalidParameter("anonymous", "anonymous needs source live")
		}
		request.Anonymous = *params.Anonymous
	}
	if params.Sort != nil {
		if !params.Sort.Valid() {
			return explore.EntriesRequest{}, sortRefusal(*params.Sort, "sort is not a field entries are ordered by")
		}
		request.Sort = explore.EntrySort(*params.Sort)
	}
	if params.Direction != nil {
		if !params.Direction.Valid() {
			return explore.EntriesRequest{}, invalidParameter("direction", "direction must be asc or desc")
		}
		request.Descending = *params.Direction == apiv1.DirectionDesc
	}
	if params.Limit != nil {
		if *params.Limit < 1 || *params.Limit > maxEntryLimit {
			return explore.EntriesRequest{}, invalidParameter("limit", "limit must be from 1 to 1000")
		}
		request.Limit = *params.Limit
	}
	if seconds := params.MaxDurationSeconds; seconds != nil {
		if *seconds < 1 {
			return explore.EntriesRequest{}, invalidParameter("max_duration_seconds", "max_duration_seconds must be at least 1")
		}
		request.MaxDuration = time.Duration(min(int64(*seconds), math.MaxInt64/int64(time.Second))) * time.Second
	}

	return request, nil
}

func invalidParameter(field, message string) error {
	return apierr.New(apierr.CodeInvalidRequest, message, map[string]any{"field": field})
}
