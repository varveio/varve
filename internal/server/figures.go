// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// AnalyzeInventory starts to count the inventory in use of the Bucket the route
// names into stored totals, and answers that inventory with the state of the
// analysis (api/v1/spec/api/analyzeInventory.md).
func (ops *operations) AnalyzeInventory(ctx context.Context, request apiv1.AnalyzeInventoryRequestObject) (apiv1.AnalyzeInventoryResponseObject, error) {
	if !ops.servesPaths() || ops.backend.Lister == nil {
		return nil, errNotImplemented
	}
	// Both rules apply unless the request says not to: the folders above
	// the manual registrations, and every folder too large to read on
	// request (storage.DefaultRegisterMinObjects).
	options := storage.FiguresOptions{RegisterParents: true, RegisterMinObjects: storage.DefaultRegisterMinObjects}
	if body := request.Body; body != nil {
		if field := body.RegisterMinObjects; field.Set {
			switch {
			case field.Null:
				options.RegisterMinObjects = 0
			case field.Value < 1:
				return nil, invalidMember("register_min_objects", "must be at least 1, or null to register no folder by its count of objects")
			default:
				options.RegisterMinObjects = field.Value
			}
		}
		if body.RegisterParents != nil {
			options.RegisterParents = *body.RegisterParents
		}
		if body.RegisterLimit != nil {
			if *body.RegisterLimit < 1 {
				return nil, invalidMember("register_limit", "must be at least 1")
			}
			if options.RegisterMinObjects == 0 && !options.RegisterParents {
				return nil, invalidMember("register_limit", "needs a rule: register_min_objects is null and register_parents false")
			}
			options.RegisterLimit = *body.RegisterLimit
		}
		if body.PatternCounts != nil {
			if !body.PatternCounts.Valid() {
				return nil, invalidMember("pattern_counts", "must be sampled, known or fresh")
			}
			options.PatternCounts = storage.PatternCounts(*body.PatternCounts)
		}
	}

	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return nil, err
	}

	started, err := ops.backend.Lister.Analyze(ctx, id, options)
	if err != nil {
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}
	// The analysis goes on whatever comes of the request.
	shown := ops.withInventoryDetails(context.WithoutCancel(ctx), started.Inventory)
	// Another can have started already.
	shown.Analysis = started.Inventory.Analysis
	inventory, err := ops.backend.showInventory(shown)
	if err != nil {
		return nil, err
	}
	return apiv1.AnalyzeInventory200JSONResponse{Inventory: inventory, Changed: started.Changed}, nil
}

// analysisWire is analysis, of an inventory of the storage id, as the contract
// shows it.
func analysisWire(id extid.StorageID, analysis storage.AnalysisState) *apiv1.InventoryAnalysisState {
	shown := &apiv1.InventoryAnalysisState{ID: extid.ID{Type: extid.Analysis, Payload: analysis.ID}.String(), Status: apiv1.InventoryStatus(analysis.Status), StartedAt: wire.Time{Time: analysis.StartedAt}}
	if analysis.Progress != nil {
		shown.Progress = progressWire(*analysis.Progress)
	}
	if analysis.Result != nil {
		shown.Result = analysisResultWire(id, *analysis.Result)
	}
	if analysis.Err != nil {
		// The work outlived its request: no error of it is the caller's.
		failure := errorBody(detachedError(analysis.Err, id.String()))
		shown.Error = &failure
	}
	return shown
}

func analysisResultWire(id extid.StorageID, build storage.InventoryAnalysis) *apiv1.InventoryAnalysis {
	var automatic *apiv1.AutomaticRegistrations
	if registered := build.Automatic; registered != nil {
		automatic = &apiv1.AutomaticRegistrations{
			RegisterParents:  registered.Parents,
			Truncated:        registered.Truncated,
			RegisteredCount:  int64(len(registered.Registered)),
			RegisteredPaths:  firstAutomaticPaths(registered.Registered),
			RemovedCount:     int64(len(registered.Removed)),
			RemovedPaths:     firstAutomaticPaths(registered.Removed),
			KeptCount:        int64(registered.Kept),
			InvalidNameCount: int64(registered.Unnamed),
		}
		if registered.MinObjects > 0 {
			automatic.RegisterMinObjects = &registered.MinObjects
		}
	}
	return &apiv1.InventoryAnalysis{
		StorageID:          id.String(),
		InventoryID:        extid.NewInventoryID(build.InventoryID).String(),
		ManifestDigest:     apiv1.ManifestDigest(storage.ManifestDigest(build.ManifestSHA256)),
		PathCount:          int64(build.Paths),
		AutomaticPathCount: int64(build.AutomaticPaths),
		FileCount:          build.Objects,
		SizeBytes:          build.Bytes,
		UnsizedFiles:       build.UnsizedObjects,
		Coverage:           apiv1.Coverage(build.Coverage),
		CappedPathCount:    int64(build.CappedProfiles),
		Automatic:          automatic,
		Patterns: apiv1.InventoryAnalysisPatterns{
			WholeSamplePathCount:     int64(build.Patterns.Sampled),
			FullReadPathCount:        int64(build.Patterns.Counted),
			EstimatedPathCount:       int64(build.Patterns.Estimated),
			NoKnownPatternsPathCount: int64(build.Patterns.Uncounted),
			SampleLimit:              int64(build.Patterns.Limit),
			PatternCounts:            apiv1.InventoryAnalysisPatternsPatternCounts(build.Patterns.Counts),
		},
		ReadCount:      int64(build.Patterns.Reads),
		ElapsedSeconds: build.Elapsed.Seconds(),
	}
}

// maxAutomaticPaths is the most paths each list of AutomaticRegistrations
// holds.
const maxAutomaticPaths = 1000

// firstAutomaticPaths are the first maxAutomaticPaths of paths, never nil.
func firstAutomaticPaths(paths []string) []string {
	return append([]string{}, paths[:min(len(paths), maxAutomaticPaths)]...)
}
