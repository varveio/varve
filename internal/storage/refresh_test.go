// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"time"

	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
)

type filesystemResolver struct {
	storage.RefreshResolver
	source *localfs.Source
}

func (resolver filesystemResolver) Resolve(ctx context.Context, _ extid.StorageID, binding storage.RefreshBinding) (observation.MultiSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	locator, ok := binding.FilesystemLocator()
	if !ok {
		return nil, errors.New("unexpected refresh binding")
	}

	return resolver.source.Bind(locator)
}

func result(path string, coverage observation.Coverage) observation.TargetResult {
	now := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	return observation.TargetResult{Path: path, Meaningful: true, Result: observation.Result{Kind: observation.KindDirectory, Coverage: coverage, Consistency: observation.ConsistencyBestEffort, Stats: &observation.Stats{SizeBytes: new(int64)}, StartedAt: now, ObservedAt: now, Producer: "test", ProducerVersion: "v1"}}
}
