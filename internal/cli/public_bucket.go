// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/varveio/swath/source"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

const publicRegionHelp = "Use this AWS region for an unrecorded public S3 Bucket"

type publicReadTarget struct {
	uri        string
	region     *string
	recordedID *string
}

// options are the options to read the Bucket with, nil for none.
func (target *publicReadTarget) options() *[]string {
	if target.region == nil {
		return nil
	}
	return &[]string{storage.OptionRegion + "=" + *target.region}
}

// answered keeps the region an unrecorded Bucket was found in, and the ID of
// a recorded one.
func (target *publicReadTarget) answered(options apiv1.OptionValues, recorded *string) {
	target.region, target.recordedID = nil, recorded
	if region, found := options[storage.OptionRegion].(string); found {
		target.region = &region
	}
}

func publicReadCommand(name string) bool { return name == "du" || name == "summary" || name == "ls" }

func (s *session) resolveBucketRead(ctx context.Context, t typedTarget, anonymous bool, region string) (resolved, error) {
	at, err := s.resolve(ctx, t)
	if err != nil {
		return resolved{}, err
	}
	if at.public != nil && anonymous {
		if region != "" {
			if t.scheme == "s3" {
				if err := checkAWSRegion(region); err != nil {
					return resolved{}, err
				}
			} else if aliasProto, _, isAlias := storage.ProtocolOfAlias(t.scheme); !isAlias || aliasProto.Scheme != "s3" {
				return resolved{}, mistake("--s3-region needs an unrecorded S3 Bucket")
			}
			at.public.region = &region
		}
		s.target = &at
	} else if region != "" {
		_, alias, isAlias := storage.ProtocolOfAlias(t.scheme)
		if !isAlias || !anonymous || alias.Resolution != source.AliasReaderLookup || optionOf(at.storage, storage.OptionRegion) != region {
			return resolved{}, mistake("--s3-region needs an unrecorded S3 Bucket")
		}
	}
	return at, nil
}

func (s *session) publicUsage(ctx context.Context, at resolved, p apiv1.GetUsageParams) (*apiv1.GetUsageResponse, error) {
	target := at.public
	response, err := s.client.GetPublicBucketUsageWithResponse(ctx, &apiv1.GetPublicBucketUsageParams{URI: target.uri, Option: target.options(), Depth: p.Depth, Sort: p.Sort, View: p.View, MaxDurationSeconds: p.MaxDurationSeconds})
	if err != nil {
		return nil, err
	}
	body := response.JSON200
	if body == nil {
		return nil, unexpected(response.Status())
	}
	target.answered(body.Options, body.StorageID)
	return &apiv1.GetUsageResponse{JSON200: &body.PathUsage, Body: response.Body, HTTPResponse: response.HTTPResponse}, nil
}

func (s *session) readPatterns(ctx context.Context, at resolved, p apiv1.GetPathPatternsParams) (*apiv1.GetPathPatternsResponse, error) {
	target := at.public
	if target == nil {
		return s.client.GetPathPatternsWithResponse(ctx, at.storage.ID, &p)
	}
	response, err := s.client.GetPublicBucketPathPatternsWithResponse(ctx, &apiv1.GetPublicBucketPathPatternsParams{URI: target.uri, Option: target.options(), MaxDurationSeconds: p.MaxDurationSeconds})
	if err != nil {
		return nil, err
	}
	body := response.JSON200
	if body == nil {
		return nil, unexpected(response.Status())
	}
	target.answered(body.Options, body.StorageID)
	return &apiv1.GetPathPatternsResponse{JSON200: &body.PathPatterns, Body: response.Body, HTTPResponse: response.HTTPResponse}, nil
}

func (s *session) readEntries(ctx context.Context, at resolved, p apiv1.ListEntriesParams) (*apiv1.ListEntriesResponse, error) {
	target := at.public
	if target == nil {
		return s.client.ListEntriesWithResponse(ctx, at.storage.ID, &p)
	}
	response, err := s.client.ListPublicBucketEntriesWithResponse(ctx, &apiv1.ListPublicBucketEntriesParams{URI: target.uri, Option: target.options(), MaxDurationSeconds: p.MaxDurationSeconds, Sort: p.Sort, Direction: p.Direction, Limit: p.Limit, Cursor: p.Cursor})
	if err != nil {
		return nil, err
	}
	body := response.JSON200
	if body == nil {
		return nil, unexpected(response.Status())
	}
	target.answered(body.Options, body.StorageID)
	return &apiv1.ListEntriesResponse{JSON200: &body.EntryPage, Body: response.Body, HTTPResponse: response.HTTPResponse}, nil
}

func (s *session) publicBucketLocation(t typedTarget) (location, error) {
	if _, alias, isAlias := storage.ProtocolOfAlias(t.scheme); isAlias {
		var opts map[string]string
		if region, _ := s.command.Flags().GetString("s3-region"); region != "" {
			opts = map[string]string{storage.OptionRegion: region}
		}
		bucket, path, _, err := storage.SplitPublicBucketURI(t.word, opts)
		if err != nil {
			return location{}, err
		}
		root := alias.Scheme + "://" + bucket.Name
		if bucket.Namespace != "" {
			root = alias.Scheme + "://" + bucket.Namespace + "/" + bucket.Name
		}
		return location{storage: &apiv1.Storage{URI: root, Kind: apiv1.StorageKindBucket, Anonymous: true, LiveListing: true}, path: path}, nil
	}
	bucket, path, err := storage.SplitBucketURI(t.word)
	if err != nil {
		return location{}, err
	}
	if protocol, known := storage.ProtocolOf(bucket.Provider); known && !protocol.Anonymous {
		return location{}, mistakef("--anonymous cannot be used with %s://, which has no reads without credentials", protocol.Scheme)
	}
	return location{storage: &apiv1.Storage{URI: bucket.URI(), Kind: apiv1.StorageKindBucket, Anonymous: true, LiveListing: true}, path: path}, nil
}
