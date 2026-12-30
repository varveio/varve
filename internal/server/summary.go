// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/explore"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// Keep the route and its allowed query together.
func init() {
	queryParameters["GET /api/v1/storage/{storage}/path-patterns"] = []string{"path", "exact", "source", "max_duration_seconds", "anonymous", "read_large"}
}

// patternsLimit bounds the read of one summary, as UsageTimeout bounds a
// usage report's; past it the operation answers PATH_PATTERNS_TIME_LIMIT. A test
// lowers it.
var patternsLimit = 30 * time.Second

// errPatternsLimit is the cause of the summary's own deadline, which tells it
// from any other that ends the read.
var errPatternsLimit = errors.New("summary time limit")

// featuresWithPathPatterns are the features getRecord reports, each once,
// as the wire's uniqueItems asks, in the order first given.
func (ops *operations) featuresWithPathPatterns() []string {
	given := recordFeatures()
	if ops.backend.Features != nil {
		given = ops.backend.Features
	}
	if ops.backend.Explore != nil && ops.backend.Explore.SupportsPathPatterns() {
		given = append(slices.Clip(given), "path-patterns")
	}
	features := make([]string, 0, len(given))
	for _, feature := range given {
		if !slices.Contains(features, feature) {
			features = append(features, feature)
		}
	}
	return features
}

// GetPathPatterns describes repeating patterns under a Bucket prefix in its
// current inventory. The time limit covers the reading of the inventory's
// listing, from when it may begin (explore.PatternsRequest.Begin): on a
// read-only server, once the request has its turn among the reads of
// inventories, which a wait that fails answers UNAVAILABLE. A caller that
// gives up is answered CANCELED first, whatever the read returned, then a
// read its own deadline ended, even one that finished after it,
// PATH_PATTERNS_TIME_LIMIT, unless the read failed of itself.
func (ops *operations) GetPathPatterns(ctx context.Context, request apiv1.GetPathPatternsRequestObject) (apiv1.GetPathPatternsResponseObject, error) {
	if !ops.servesExplore() {
		return nil, errNotImplemented
	}
	live, budget, err := liveReadParams(request.Params.Source, request.Params.MaxDurationSeconds)
	if err != nil {
		return nil, err
	}
	if request.Params.Anonymous != nil && !live {
		return nil, invalidParameter("anonymous", "anonymous needs source live")
	}
	if request.Params.ReadLarge != nil && *request.Params.ReadLarge && live {
		return nil, invalidParameter("read_large", "read_large reads the inventory in use, not storage live")
	}
	if live {
		return ops.getLivePathPatterns(ctx, request, budget)
	}

	// The limit runs from the first time the listing may be read: a read
	// begun again, for a path decided again (readResolved), has what is
	// left of it.
	var readCtx context.Context
	var deadline time.Time
	begin := func(ctx context.Context) (context.Context, func(), error) {
		leave := func() {}
		if admit := inventoryReadAdmission(ctx); admit != nil {
			var err error
			if leave, err = admit(ctx); err != nil {
				return nil, nil, err
			}
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(patternsLimit)
		}
		limited, cancel := context.WithDeadlineCause(ctx, deadline, errPatternsLimit)
		readCtx = limited
		return limited, func() {
			cancel()
			leave()
		}, nil
	}
	report, path, read, err := ops.getPathPatterns(ctx, request, begin)

	switch {
	case ctx.Err() != nil:
		return nil, domainError(ctx.Err(), request.Storage)
	case outOfTime(err, readCtx, read.stored):
		entries := read.entries
		var stopped *pathshape.Stopped
		if errors.As(err, &stopped) {
			entries = stopped.Entries
		}
		return nil, patternsTimedOut(path, entries, err)
	case err != nil:
		return nil, domainError(patternsReadLimitAt(err, path), request.Storage)
	}
	return apiv1.GetPathPatterns200JSONResponse(report), nil
}

// patternsOutcome is what the server needs of a summary beside its
// report: the entries it read, and whether it is a stored one.
type patternsOutcome struct {
	entries int64
	stored  bool
}

// outOfTime reports whether the summary's reading ran out of its time
// limit before the summary ended. A stored answer, as one found after a
// move to another version, read no listing, and stands.
func outOfTime(err error, readCtx context.Context, stored bool) bool {
	if readCtx == nil || !errors.Is(context.Cause(readCtx), errPatternsLimit) {
		return false
	}
	if err == nil {
		return !stored
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (ops *operations) getLivePathPatterns(ctx context.Context, request apiv1.GetPathPatternsRequestObject, budget time.Duration) (apiv1.GetPathPatternsResponseObject, error) {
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
	summary, facts, err := ops.backend.Explore.LivePathPatterns(ctx, id, path, budget, request.Params.Anonymous != nil && *request.Params.Anonymous)
	if err != nil {
		return nil, domainErrorWithContext(ctx, patternsReadLimitAt(err, path), request.Storage)
	}

	report := livePatternReport(summary, facts, path)
	report.StorageID = id.String()
	return livePatternsResponse{report, ops.liveInventorySuggestion(ctx, id, true)}, nil
}

func livePatternReport(summary pathshape.Summary, facts explore.LiveRead, path string) apiv1.PathPatterns {
	report := patternReport(summary)
	report.Path = path
	report.ObservedAt = timestamp(facts.Finished)
	report.CurrentThrough = report.ObservedAt
	report.Coverage = apiv1.CoverageFull
	if facts.Stopped || facts.Omitted || facts.Unread > 0 {
		report.Coverage = apiv1.CoverageTruncated
		if !facts.Stopped && !facts.Omitted {
			report.UnreadEntriesOnly = &facts.Unread
		}
	}

	return report
}

type livePatternsResponse struct {
	apiv1.PathPatterns
	suggestedInventory string
}

// VisitGetPathPatternsResponse writes the live summary and its optional inventory step.
func (response livePatternsResponse) VisitGetPathPatternsResponse(w http.ResponseWriter) error {
	setLiveInventorySuggestion(w, response.suggestedInventory)
	return apiv1.GetPathPatterns200JSONResponse(response.PathPatterns).VisitGetPathPatternsResponse(w)
}

// getPathPatterns resolves the storage and reads its summary under ctx,
// whose listing it reads from begin on. It returns the path it read, the
// path as given until a read decides it.
func (ops *operations) getPathPatterns(ctx context.Context, request apiv1.GetPathPatternsRequestObject, begin func(context.Context) (context.Context, func(), error)) (apiv1.PathPatterns, string, patternsOutcome, error) {
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return apiv1.PathPatterns{}, "", patternsOutcome{}, err
	}
	path := ""
	if request.Params.Path != nil {
		path = *request.Params.Path
	}
	// A path without its final slash is decided first, taking its own turn
	// where it reads the inventory to decide (admitOf); the summary then
	// takes its turn only where it reads the listing (Begin).
	var layouts explore.Patterns
	err = ops.readResolved(ctx, id, path, request.Params.Exact != nil && *request.Params.Exact, false, func(resolved string) (*extid.Payload, error) {
		path = resolved
		var err error
		layouts, err = ops.backend.Explore.PathPatterns(ctx, id, path, explore.PatternsRequest{
			ReadLarge: request.Params.ReadLarge != nil && *request.Params.ReadLarge,
			Begin:     begin,
		})
		if err != nil {
			return nil, err
		}
		return &layouts.Inventory.ID, nil
	})
	if err != nil {
		return apiv1.PathPatterns{}, path, patternsOutcome{}, err
	}
	summary, record := layouts.Summary, layouts.Inventory
	outcome := patternsOutcome{entries: summary.EntriesRead, stored: layouts.Stored}
	if record.Result == nil || record.Result.ListingFinishedAt.IsZero() {
		return apiv1.PathPatterns{}, path, outcome, unanswerable("observed_at")
	}

	report := patternReport(summary)
	report.StorageID = id.String()
	report.Path = path
	report.InventoryID = new(extid.NewInventoryID(record.ID).String())
	report.ObservedAt = timestamp(record.Result.ListingFinishedAt)
	report.CurrentThrough = timestamp(record.Result.CurrentThrough())
	report.Coverage = apiv1.Coverage(record.Result.Coverage)
	report.UnreadEntriesOnly = record.Result.UnreadEntriesOnly
	if layouts.Stored && storage.PatternsOutdated(summary) {
		report.OutdatedAlgorithm = new(true)
	}
	if layouts.Stopped {
		// Where the read stops depends on how fast it read, not on the
		// request and the record alone.
		keepNoAnswer(ctx)
		report.ReadStopped = &apiv1.PathPatternReadStopped{LimitSeconds: int(patternsLimit / time.Second), FileCount: layouts.Files}
	}
	return report, path, outcome, nil
}

// patternsTimedOut is the refusal of a summary of path whose read ran out
// of patternsLimit, with the distinct entries it had read.
func patternsTimedOut(path string, entries int64, cause error) error {
	seconds := int64(patternsLimit / time.Second)
	message := fmt.Sprintf("the summary did not finish in %d seconds; it had read %d entries", seconds, entries)

	return apierr.Wrap(apierr.CodePathPatternsTimeLimit, message, map[string]any{
		"path":          path,
		"entries_read":  entries,
		"limit_seconds": seconds,
	}, cause)
}

// patternsReadLimitAt is err, naming path in its details where it is
// PATH_PATTERNS_READ_LIMIT: a client sees which path was read, as a Bucket path
// given without its final slash may be read with it.
func patternsReadLimitAt(err error, path string) error {
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodePathPatternsReadLimit {
		return err
	}
	details := refusal.Details()
	details["path"] = path

	return apierr.Wrap(refusal.Code(), refusal.Message(), details, refusal.Unwrap())
}

// patternReport keeps the engine's row order, which is the order a client
// shows. Of a summary that another release made it leaves out the gaps and the
// combinations, which may have meant something else there (ClaimsOmitted).
func patternReport(s pathshape.Summary) apiv1.PathPatterns {
	report := apiv1.PathPatterns{
		Abstained:           &s.Abstain,
		AlgorithmVersion:    s.Version,
		CandidateCount:      s.Distinct,
		Subtree:             filePatternMeasure(s.Total, s.OnDisk),
		Direct:              filePatternMeasure(s.Direct, s.OnDisk),
		Covered:             filePatternMeasure(s.Matched, s.OnDisk),
		Outside:             filePatternMeasure(s.Outside.Measure, s.OnDisk),
		OutsideUnnamedCount: s.Outside.Unnamed,

		SampledFileCount:  *s.Inference.SampleSize,
		Caps:              append([]string{}, s.Inference.Reasons...),
		OutsideExamples:   patternFiles(s.Outside.Sample, s.OnDisk),
		Descriptors:       filePatternMeasure(s.Descriptors, s.OnDisk),
		DescriptorFiles:   make([]apiv1.PathPatternDescriptor, 0, len(s.DescriptorFiles)),
		LargestFiles:      patternFiles(s.Largest, s.OnDisk),
		Rows:              make([]apiv1.PathPatternRow, 0, len(s.Top)),
		ImmediateFolders:  patternFolders(s),
		UncoveredBranches: make([]apiv1.PathPatternBranch, 0, len(s.UncoveredBranches)),
	}
	// Another release may not have counted these, and an estimate compares no
	// name with the patterns: null, not a 0 that nobody counted.
	if !storage.PatternsOutdated(s) {
		report.OutsideFolderMarkerCount = &s.Outside.FolderMarkers
		if s.Inference.Estimate == nil {
			report.OutsideSkippedCount = &s.Outside.Skipped
		}
	}
	if s.OnDisk {
		report.OtherEntries = new(filePatternMeasure(s.Others, true))
	}
	if folder, found := strings.CutSuffix(s.NextPrefix, "/"); found {
		report.NextFolder = &folder
	}
	if s.FoldersCapped {
		report.Caps = append(report.Caps, "folder_limit")
		slices.Sort(report.Caps)
	}

	estimate := s.Inference.Estimate
	if estimate != nil {
		// An estimate counts neither the rows nor what lies outside them,
		// and does not decide whether they describe the path.
		report.Abstained = nil
		report.Estimate = &apiv1.PathPatternEstimate{
			EligibleFileCount: estimate.Eligible,
			LargestFileCount:  estimate.Heavy,
			UniformSampleSize: estimate.Uniform,
			CoveredFileShare:  estimate.Covered,
		}
		report.Covered, report.Outside, report.Descriptors = uncountedMeasure(), uncountedMeasure(), uncountedMeasure()
	}
	claims := !s.ClaimsOmitted()
	for _, r := range s.Top {
		row := apiv1.PathPatternRow{
			Pattern:  r.Template,
			Group:    r.Group,
			Matched:  filePatternMeasure(r.Measure, s.OnDisk),
			Examples: r.Examples,
			Fields:   make([]apiv1.PathPatternField, 0, len(r.Fields)),
		}
		if estimate != nil {
			row.Matched, row.EstimatedFileShare = uncountedMeasure(), r.Share
		}
		if claims && r.PossibleCombinations > 0 {
			row.PossibleCombinationCount = &r.PossibleCombinations
			if r.Combinations > 0 {
				row.CombinationCount = &r.Combinations
			}
		}
		for _, e := range r.Fields {
			row.Fields = append(row.Fields, patternField(e, claims))
		}
		report.Rows = append(report.Rows, row)
	}
	for _, d := range s.DescriptorFiles {
		descriptor := apiv1.PathPatternDescriptor{Name: d.Name, Matched: filePatternMeasure(d.Measure, s.OnDisk)}
		if d.Nearest != "" {
			descriptor.Nearest = &d.Nearest
		}
		report.DescriptorFiles = append(report.DescriptorFiles, descriptor)
	}
	for _, b := range s.UncoveredBranches {
		report.UncoveredBranches = append(report.UncoveredBranches, apiv1.PathPatternBranch{
			Name:             b.Name,
			Subtree:          filePatternMeasure(b.Total, s.OnDisk),
			Covered:          filePatternMeasure(b.Covered, s.OnDisk),
			UnexplainedBytes: b.UnexplainedBytes,
		})
	}
	return report
}

// patternField omits both endpoints and the range if any value is too long,
// including a zero-padded counter between two shorter endpoints, and the range
// too without claims.
func patternField(e pathshape.Evidence, claims bool) apiv1.PathPatternField {
	field := apiv1.PathPatternField{
		Placeholder:     e.Position + 1,
		Name:            e.Name,
		Type:            apiv1.PathPatternFieldType(strings.ToLower(e.Type)),
		TopValues:       []apiv1.PathPatternFieldValue{},
		MissingExamples: []string{},
	}
	if e.SameAsField > 0 {
		field.SameAsField = &e.SameAsField
	}
	if e.Type == "SHORT_CODE" && e.Codes != "" {
		field.Values = new(strings.Split(e.Codes, ","))
	}
	st := e.Statistics
	if e.Complete && (st == nil || !st.Overlong) &&
		len(e.Min) <= pathshape.TemplateValueBytes && len(e.Max) <= pathshape.TemplateValueBytes {
		field.Min, field.Max = &e.Min, &e.Max
	}

	if st == nil {
		return field
	}
	if st.MoreThan > 0 {
		field.DistinctMoreThan = &st.MoreThan
	} else {
		field.Distinct = &st.Distinct
	}
	if st.Width > 0 {
		field.FixedWidth = &st.Width
	}
	field.CalendarTimestamp = st.Timestamp
	if st.DistinctNumbers > 0 {
		field.DistinctNumbers = &st.DistinctNumbers
	}
	if claims && st.Range != "" && field.Min != nil {
		field.RangeStatus = new(apiv1.PathPatternFieldRangeStatus(st.Range))
		field.MissingCount = st.Missing
		field.MissingExamples = append(field.MissingExamples, st.MissingExamples...)
	}
	for _, v := range st.Top {
		field.TopValues = append(field.TopValues, apiv1.PathPatternFieldValue{Value: v.Value, FileCount: v.Paths})
	}
	return field
}

// patternFolders preserves the engine’s file count, size and name ordering.
func patternFolders(s pathshape.Summary) []apiv1.PathPatternFolder {
	folders := make([]apiv1.PathPatternFolder, 0, len(s.Folders))
	for _, f := range s.Folders {
		folder := apiv1.PathPatternFolder{Name: f.Name, Subtree: filePatternMeasure(f.Measure, s.OnDisk)}
		if s.Abstain {
			folder.PatternConfirmed = new(s.FolderLayouts[f.Name])
		}
		folders = append(folders, folder)
	}
	return folders
}

// uncountedMeasure is the measure of a set an estimate does not count: no
// count and no size.
func uncountedMeasure() apiv1.Measure {
	return apiv1.Measure{}
}

func patternMeasure(m pathshape.Measure) apiv1.Measure {
	measure := apiv1.Measure{FileCount: new(m.Count), UnsizedFiles: m.Unsized}
	if !m.Sizeless() {
		measure.SizeBytes = &m.Size
	}
	return measure
}

// filePatternMeasure gives a measure of the engine's as patternMeasure does on a
// Bucket. On a Filesystem, whose engine decides by space on disk and carries
// the lengths, it gives the lengths as size_bytes and that space as
// allocated_bytes.
func filePatternMeasure(m pathshape.Measure, onDisk bool) apiv1.Measure {
	if !onDisk {
		return patternMeasure(m)
	}
	measure := patternMeasure(pathshape.Measure{Count: m.Count, Size: m.Length, Unsized: m.Unlengthed})
	measure.UnmeasuredEntries = m.Unsized
	if !m.Sizeless() {
		measure.AllocatedBytes = &m.Size
	}
	return measure
}

func patternFiles(entries []pathshape.Example, onDisk bool) []apiv1.PathPatternFile {
	files := make([]apiv1.PathPatternFile, 0, len(entries))
	for _, e := range entries {
		file := apiv1.PathPatternFile{}
		if e.Key != "" {
			file.Path = &e.Key
		}
		length := e.Size
		if onDisk {
			length = e.Length
			if e.Size >= 0 {
				file.AllocatedBytes = &e.Size
			}
		}
		if length >= 0 {
			file.SizeBytes = &length
		}
		files = append(files, file)
	}
	return files
}
