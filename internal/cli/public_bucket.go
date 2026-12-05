// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

const publicRegionHelp = "Use this AWS region for an unrecorded public S3 Bucket."

type publicReadTarget struct {
	uri        string
	region     *string
	recordedID *string
}

func publicReadCommand(name string) bool { return name == "du" || name == "summary" || name == "ls" }

func (s *session) resolveBucketRead(ctx context.Context, t typedTarget, anonymous bool, region string) (resolved, error) {
	at, err := s.resolve(ctx, t)
	if err != nil {
		return resolved{}, err
	}
	if at.public != nil && anonymous {
		if region != "" {
			if t.scheme != "s3" {
				return resolved{}, mistake("--s3-region needs an unrecorded S3 Bucket")
			}
			if err := checkAWSRegion(region); err != nil {
				return resolved{}, err
			}
			at.public.region = &region
		}
		s.target = &at
	} else if region != "" {
		return resolved{}, mistake("--s3-region needs an unrecorded S3 Bucket")
	}
	return at, nil
}

func (s *session) publicUsage(ctx context.Context, at resolved, p apiv1.GetUsageParams) (*apiv1.GetUsageResponse, error) {
	target := at.public
	response, err := s.client.GetPublicBucketUsageWithResponse(ctx, &apiv1.GetPublicBucketUsageParams{URI: target.uri, S3Region: target.region, Depth: p.Depth, Sort: p.Sort, View: p.View, MaxDurationSeconds: p.MaxDurationSeconds})
	if err != nil {
		return nil, err
	}
	body := response.JSON200
	if body == nil {
		return nil, unexpected(response.Status())
	}
	target.region, target.recordedID = body.S3Region, body.StorageID
	return &apiv1.GetUsageResponse{JSON200: &body.PathUsage, Body: response.Body, HTTPResponse: response.HTTPResponse}, nil
}

func (s *session) readLayouts(ctx context.Context, at resolved, p apiv1.GetFilePatternsParams) (*apiv1.GetFilePatternsResponse, error) {
	target := at.public
	if target == nil {
		return s.client.GetFilePatternsWithResponse(ctx, at.storage.ID, &p)
	}
	response, err := s.client.GetPublicBucketLayoutsWithResponse(ctx, &apiv1.GetPublicBucketLayoutsParams{URI: target.uri, S3Region: target.region, MaxDurationSeconds: p.MaxDurationSeconds})
	if err != nil {
		return nil, err
	}
	body := response.JSON200
	if body == nil {
		return nil, unexpected(response.Status())
	}
	target.region, target.recordedID = body.S3Region, body.StorageID
	return &apiv1.GetFilePatternsResponse{JSON200: &body.FilePatternSummary, Body: response.Body, HTTPResponse: response.HTTPResponse}, nil
}

func (s *session) readEntries(ctx context.Context, at resolved, p apiv1.ListEntriesParams) (*apiv1.ListEntriesResponse, error) {
	target := at.public
	if target == nil {
		return s.client.ListEntriesWithResponse(ctx, at.storage.ID, &p)
	}
	response, err := s.client.ListPublicBucketEntriesWithResponse(ctx, &apiv1.ListPublicBucketEntriesParams{URI: target.uri, S3Region: target.region, MaxDurationSeconds: p.MaxDurationSeconds, Sort: p.Sort, Direction: p.Direction, Limit: p.Limit, Cursor: p.Cursor})
	if err != nil {
		return nil, err
	}
	body := response.JSON200
	if body == nil {
		return nil, unexpected(response.Status())
	}
	if body.StorageID == nil {
		target.region = body.S3Region
	}
	target.recordedID = body.StorageID
	return &apiv1.ListEntriesResponse{JSON200: &body.EntryPage, Body: response.Body, HTTPResponse: response.HTTPResponse}, nil
}

func (s *session) publicBucketLocation(t typedTarget) (location, error) {
	root, path, err := storage.SplitBucketURI(t.word)
	if err != nil {
		return location{}, err
	}
	return location{storage: &apiv1.Storage{URI: root, Kind: apiv1.StorageKindBucket, Anonymous: true, LiveListing: true}, path: path}, nil
}
