// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
)

func (ops *operations) publicBucket(ctx context.Context, uri string, options *[]string, seconds *int) (explore.PublicBucketRead, time.Duration, error) {
	if !ops.servesExplore() {
		return explore.PublicBucketRead{}, 0, errNotImplemented
	}
	_, budget, err := liveReadParams(new(apiv1.SourceLive), seconds)
	if err != nil {
		return explore.PublicBucketRead{}, 0, err
	}
	given := map[string]string{}
	if options != nil {
		for _, option := range *options {
			name, value, found := strings.Cut(option, "=")
			if _, repeated := given[name]; !found || name == "" || repeated {
				return explore.PublicBucketRead{}, 0, invalidParameter("option", "option is given as NAME=VALUE, once for each name")
			}
			given[name] = value
		}
	}
	read, err := ops.backend.Explore.ResolvePublicBucket(ctx, uri, given)
	return read, budget, domainErrorWithContext(ctx, err, uri)
}

func publicStorageID(r explore.PublicBucketRead) *string {
	if id := r.StorageID(); id != nil {
		return new(id.String())
	}
	return nil
}

// publicOptions are the options an unrecorded Bucket was read with, nil for
// a recorded one.
func publicOptions(r explore.PublicBucketRead) apiv1.OptionValues {
	protocol, options := r.Options()
	if len(options) == 0 {
		return nil
	}
	return optionsToWire(protocol, options)
}

// GetPublicBucketUsage totals a public prefix without registering the Bucket.
func (ops *operations) GetPublicBucketUsage(ctx context.Context, request apiv1.GetPublicBucketUsageRequestObject) (apiv1.GetPublicBucketUsageResponseObject, error) {
	p := request.Params
	asked, err := usageAskedOf(apiv1.GetUsageParams{Depth: p.Depth, Sort: p.Sort, View: p.View})
	if err != nil {
		return nil, err
	}
	read, budget, err := ops.publicBucket(ctx, p.URI, p.Option, p.MaxDurationSeconds)
	if err != nil {
		return nil, err
	}
	summary, err := read.Usage(ctx, asked.query, budget)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, p.URI)
	}
	id := publicStorageID(read)
	body, err := usageReport(summary)
	if err != nil {
		return nil, err
	}
	sortUsage(&body, asked.sort, false)
	return apiv1.GetPublicBucketUsage200JSONResponse{PathUsage: body, URI: p.URI, StorageID: id, Options: publicOptions(read)}, nil
}

// GetPublicBucketPathPatterns summarizes patterns using the same unsigned prefix walk.
func (ops *operations) GetPublicBucketPathPatterns(ctx context.Context, request apiv1.GetPublicBucketPathPatternsRequestObject) (apiv1.GetPublicBucketPathPatternsResponseObject, error) {
	p := request.Params
	read, budget, err := ops.publicBucket(ctx, p.URI, p.Option, p.MaxDurationSeconds)
	if err != nil {
		return nil, err
	}
	summary, facts, err := read.Patterns(ctx, budget)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, p.URI)
	}
	report := livePatternReport(summary, facts, read.Path)
	return apiv1.GetPublicBucketPathPatterns200JSONResponse{PathPatterns: report, URI: p.URI, StorageID: publicStorageID(read), Options: publicOptions(read)}, nil
}

// ListPublicBucketEntries lists one level of a public prefix without recording it.
func (ops *operations) ListPublicBucketEntries(ctx context.Context, request apiv1.ListPublicBucketEntriesRequestObject) (apiv1.ListPublicBucketEntriesResponseObject, error) {
	p := request.Params
	entries, err := entriesRequest(apiv1.ListEntriesParams{Source: new(apiv1.SourceLive), MaxDurationSeconds: p.MaxDurationSeconds, Sort: p.Sort, Direction: p.Direction, Limit: p.Limit, Cursor: p.Cursor})
	if err != nil {
		return nil, err
	}
	read, _, err := ops.publicBucket(ctx, p.URI, p.Option, p.MaxDurationSeconds)
	if err != nil {
		return nil, err
	}
	page, err := read.Entries(ctx, entries)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, p.URI)
	}
	body, err := entryPageFromDomain(page, true)
	if err != nil {
		return nil, err
	}
	body.Path = read.Path
	return apiv1.ListPublicBucketEntries200JSONResponse{EntryPage: body, URI: p.URI, StorageID: publicStorageID(read), Options: publicOptions(read)}, nil
}
