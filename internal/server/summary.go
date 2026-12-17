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

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
	"github.com/varveio/varve/internal/storage"
)

// Keep the route and its allowed query together.
func init() {
	queryParameters["GET /api/v1/storage/{storage}/layouts"] = []string{"path", "exact", "source", "max_duration_seconds", "anonymous", "read_large"}
}

// layoutsLimit bounds the read of one summary, as UsageTimeout bounds a
// usage report's; past it the operation answers LAYOUTS_TIME_LIMIT. A test
// lowers it.
var layoutsLimit = 30 * time.Second

// errLayoutsLimit is the cause of the summary's own deadline, which tells it
// from any other that ends the read.
var errLayoutsLimit = errors.New("summary time limit")

func (ops *operations) featuresWithLayouts() []string {
	features := recordFeatures()
	if ops.backend.Service.SupportsPathLayouts() {
		features = append(features, "layouts")
	}
	return features
}

// GetLayouts describes repeating layouts under a Bucket prefix in its
// current inventory. The time limit covers the reading of the inventory's
// listing, from when it may begin (storage.LayoutsRequest.Begin): on a
// read-only server, once the request has its turn among the reads of
// inventories, which a wait that fails answers UNAVAILABLE. A caller that
// gives up is answered CANCELED first, whatever the read returned, then a
// read its own deadline ended, even one that finished after it,
// LAYOUTS_TIME_LIMIT, unless the read failed of itself.
func (ops *operations) GetLayouts(ctx context.Context, request apiv1.GetLayoutsRequestObject) (apiv1.GetLayoutsResponseObject, error) {
	if !ops.servesPaths() {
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
		return ops.getLiveLayouts(ctx, request, budget)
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
			deadline = time.Now().Add(layoutsLimit)
		}
		limited, cancel := context.WithDeadlineCause(ctx, deadline, errLayoutsLimit)
		readCtx = limited
		return limited, func() {
			cancel()
			leave()
		}, nil
	}
	report, path, entriesRead, err := ops.getLayouts(ctx, request, begin)

	ended := err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	switch {
	case ctx.Err() != nil:
		return nil, domainError(ctx.Err(), request.Storage)
	case ended && readCtx != nil && errors.Is(context.Cause(readCtx), errLayoutsLimit):
		entries := entriesRead
		var stopped *pathsummary.Stopped
		if errors.As(err, &stopped) {
			entries = stopped.Entries
		}
		return nil, layoutsTimedOut(path, entries, err)
	case err != nil:
		return nil, domainError(layoutsRowLimitAt(err, path), request.Storage)
	}
	return apiv1.GetLayouts200JSONResponse(report), nil
}

func (ops *operations) getLiveLayouts(ctx context.Context, request apiv1.GetLayoutsRequestObject, budget time.Duration) (apiv1.GetLayoutsResponseObject, error) {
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
	summary, facts, err := ops.backend.Service.LivePathLayouts(ctx, id, path, budget, request.Params.Anonymous != nil && *request.Params.Anonymous)
	if err != nil {
		return nil, domainErrorWithContext(ctx, layoutsRowLimitAt(err, path), request.Storage)
	}

	report := liveLayoutReport(summary, facts, path)
	report.StorageID = id.String()
	return liveLayoutsResponse{report, ops.liveInventorySuggestion(ctx, id, true)}, nil
}

func liveLayoutReport(summary pathsummary.Summary, facts storage.LiveRead, path string) apiv1.PathLayouts {
	report := layoutReport(summary)
	report.Path = path
	report.ObservedAt = timestamp(facts.Finished)
	report.Coverage = apiv1.CoverageFull
	if facts.Stopped || facts.Omitted || facts.Unread > 0 {
		report.Coverage = apiv1.CoverageTruncated
		if !facts.Stopped && !facts.Omitted {
			report.UnreadEntriesOnly = &facts.Unread
		}
	}

	return report
}

type liveLayoutsResponse struct {
	apiv1.PathLayouts
	suggestedInventory string
}

// VisitGetLayoutsResponse writes the live summary and its optional inventory step.
func (response liveLayoutsResponse) VisitGetLayoutsResponse(w http.ResponseWriter) error {
	setLiveInventorySuggestion(w, response.suggestedInventory)
	return apiv1.GetLayouts200JSONResponse(response.PathLayouts).VisitGetLayoutsResponse(w)
}

// getLayouts resolves the storage and reads its summary under ctx,
// whose listing it reads from begin on. It returns the path it read, the
// path as given until a read decides it.
func (ops *operations) getLayouts(ctx context.Context, request apiv1.GetLayoutsRequestObject, begin func(context.Context) (context.Context, func(), error)) (apiv1.PathLayouts, string, int64, error) {
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return apiv1.PathLayouts{}, "", 0, err
	}
	path := ""
	if request.Params.Path != nil {
		path = *request.Params.Path
	}
	// A path without its final slash is decided first, taking its own turn
	// where it reads the inventory to decide (admitOf); the summary then
	// takes its turn only where it reads the listing (Begin).
	var layouts storage.Layouts
	err = ops.readResolved(ctx, id, path, request.Params.Exact != nil && *request.Params.Exact, false, func(resolved string) (*extid.Payload, error) {
		path = resolved
		var err error
		layouts, err = ops.backend.Service.PathLayouts(ctx, id, path, storage.LayoutsRequest{
			ReadLarge: request.Params.ReadLarge != nil && *request.Params.ReadLarge,
			Begin:     begin,
		})
		if err != nil {
			return nil, err
		}
		return &layouts.Inventory.ID, nil
	})
	if err != nil {
		return apiv1.PathLayouts{}, path, 0, err
	}
	summary, record := layouts.Summary, layouts.Inventory
	if record.Result == nil || record.Result.ListingFinishedAt.IsZero() {
		return apiv1.PathLayouts{}, path, summary.EntriesRead, unanswerable("observed_at")
	}

	report := layoutReport(summary)
	report.StorageID = id.String()
	report.Path = path
	report.InventoryID = new(extid.NewInventoryID(record.ID).String())
	report.ObservedAt = timestamp(record.Result.ListingFinishedAt)
	report.Coverage = apiv1.Coverage(record.Result.Coverage)
	report.UnreadEntriesOnly = record.Result.UnreadEntriesOnly
	if layouts.Stopped {
		// Where the read stops depends on how fast it read, not on the
		// request and the record alone.
		keepNoAnswer(ctx)
		report.ReadStopped = &apiv1.LayoutReadStopped{LimitSeconds: int(layoutsLimit / time.Second), FileCount: layouts.Files}
	}
	return report, path, summary.EntriesRead, nil
}

// layoutsTimedOut is the refusal of a summary of path whose read ran out
// of layoutsLimit, with the distinct entries it had read.
func layoutsTimedOut(path string, entries int64, cause error) error {
	seconds := int64(layoutsLimit / time.Second)
	message := fmt.Sprintf("the summary did not finish in %d seconds; it had read %d entries", seconds, entries)

	return apierr.Wrap(apierr.CodeLayoutsTimeLimit, message, map[string]any{
		"path":          path,
		"entries_read":  entries,
		"limit_seconds": seconds,
	}, cause)
}

// layoutsRowLimitAt is err, naming path in its details where it is
// LAYOUTS_ROW_LIMIT: a client sees which path was read, as a Bucket path
// given without its final slash may be read with it.
func layoutsRowLimitAt(err error, path string) error {
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Code() != apierr.CodeLayoutsRowLimit {
		return err
	}
	details := refusal.Details()
	details["path"] = path

	return apierr.Wrap(refusal.Code(), refusal.Message(), details, refusal.Unwrap())
}

// layoutReport keeps the engine's row order, which is the order a client shows.
func layoutReport(s pathsummary.Summary) apiv1.PathLayouts {
	report := apiv1.PathLayouts{
		Abstained:           &s.Abstain,
		AlgorithmVersion:    s.Version,
		CandidateCount:      s.Distinct,
		Subtree:             filePatternMeasure(s.Total, s.OnDisk),
		Direct:              filePatternMeasure(s.Direct, s.OnDisk),
		Covered:             filePatternMeasure(s.Matched, s.OnDisk),
		Outside:             filePatternMeasure(s.Loose.Measure, s.OnDisk),
		OutsideUnnamedCount: s.Loose.Unnamed,
		SampledFileCount:    *s.Inference.SampleSize,
		Caps:                append([]string{}, s.Inference.Reasons...),
		OutsideExamples:     layoutFiles(s.Loose.Sample, s.OnDisk),
		Descriptors:         filePatternMeasure(s.Descriptors, s.OnDisk),
		DescriptorFiles:     make([]apiv1.LayoutDescriptor, 0, len(s.DescriptorFiles)),
		LargestFiles:        layoutFiles(s.Largest, s.OnDisk),
		Rows:                make([]apiv1.LayoutRow, 0, len(s.Top)),
		ImmediateFolders:    layoutFolders(s),
		UncoveredBranches:   make([]apiv1.LayoutBranch, 0, len(s.UncoveredBranches)),
	}
	if s.OnDisk {
		report.OtherEntries = new(filePatternMeasure(s.Others, true))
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
		report.Estimate = &apiv1.LayoutEstimate{
			EligibleFileCount: estimate.Eligible,
			HeavyFileCount:    estimate.Heavy,
			UniformSampleSize: estimate.Uniform,
			CoveredFileShare:  estimate.Covered,
		}
		report.Covered, report.Outside, report.Descriptors = uncountedMeasure(), uncountedMeasure(), uncountedMeasure()
	}
	for _, r := range s.Top {
		row := apiv1.LayoutRow{
			Template: r.Template,
			Group:    r.Group,
			Matched:  filePatternMeasure(r.Measure, s.OnDisk),
			Examples: r.Examples,
			Fields:   make([]apiv1.LayoutField, 0, len(r.Fields)),
		}
		if estimate != nil {
			row.Matched, row.EstimatedFileShare = uncountedMeasure(), r.Share
		}
		for _, e := range r.Fields {
			row.Fields = append(row.Fields, layoutField(e))
		}
		report.Rows = append(report.Rows, row)
	}
	for _, d := range s.DescriptorFiles {
		descriptor := apiv1.LayoutDescriptor{Name: d.Name, Matched: filePatternMeasure(d.Measure, s.OnDisk)}
		if d.Nearest != "" {
			descriptor.Nearest = &d.Nearest
		}
		report.DescriptorFiles = append(report.DescriptorFiles, descriptor)
	}
	for _, b := range s.UncoveredBranches {
		report.UncoveredBranches = append(report.UncoveredBranches, apiv1.LayoutBranch{
			Name:             b.Name,
			Subtree:          filePatternMeasure(b.Total, s.OnDisk),
			Covered:          filePatternMeasure(b.Covered, s.OnDisk),
			UnexplainedBytes: b.UnexplainedBytes,
		})
	}
	return report
}

// layoutField gives the engine's profile of a field. An endpoint longer than
// the contract keeps is null, and so is the range status that depends on it.
func layoutField(e pathsummary.Evidence) apiv1.LayoutField {
	field := apiv1.LayoutField{
		Placeholder: e.Position + 1,
		Name:        e.Name,
		Type:        apiv1.LayoutFieldType(strings.ToLower(e.Type)),
		TopValues:   []apiv1.LayoutFieldValue{},
	}
	if e.SameAsField > 0 {
		field.SameAsField = &e.SameAsField
	}
	if e.Type == "SHORT_CODE" && e.Codes != "" {
		field.Values = new(strings.Split(e.Codes, ","))
	}
	if e.Complete && len(e.Min) <= pathsummary.TemplateValueBytes && len(e.Max) <= pathsummary.TemplateValueBytes {
		field.Min, field.Max = &e.Min, &e.Max
	}

	st := e.Statistics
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
	if st.Range != "" && field.Min != nil {
		field.RangeStatus = new(apiv1.LayoutFieldRangeStatus(st.Range))
		field.MissingCount = st.Missing
	}
	for _, v := range st.Top {
		field.TopValues = append(field.TopValues, apiv1.LayoutFieldValue{Value: v.Value, FileCount: v.Paths})
	}
	return field
}

// layoutFolders preserves the engine’s file count, size and name ordering.
func layoutFolders(s pathsummary.Summary) []apiv1.LayoutFolder {
	folders := make([]apiv1.LayoutFolder, 0, len(s.Folders))
	for _, f := range s.Folders {
		folder := apiv1.LayoutFolder{Name: f.Name, Subtree: filePatternMeasure(f.Measure, s.OnDisk)}
		if s.Abstain {
			folder.LayoutConfirmed = new(s.FolderLayouts[f.Name])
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

func layoutMeasure(m pathsummary.Measure) apiv1.Measure {
	measure := apiv1.Measure{FileCount: new(m.Count), UnsizedFiles: m.Unsized}
	if !m.Sizeless() {
		measure.SizeBytes = &m.Size
	}
	return measure
}

// filePatternMeasure gives a measure of the engine's as layoutMeasure does on a
// Bucket. On a Filesystem, whose engine decides by space on disk and carries
// the lengths, it gives the lengths as size_bytes and that space as
// allocated_bytes.
func filePatternMeasure(m pathsummary.Measure, onDisk bool) apiv1.Measure {
	if !onDisk {
		return layoutMeasure(m)
	}
	measure := layoutMeasure(pathsummary.Measure{Count: m.Count, Size: m.Length, Unsized: m.Unlengthed})
	measure.UnmeasuredEntries = m.Unsized
	if !m.Sizeless() {
		measure.AllocatedBytes = &m.Size
	}
	return measure
}

func layoutFiles(entries []pathsummary.Example, onDisk bool) []apiv1.LayoutFile {
	files := make([]apiv1.LayoutFile, 0, len(entries))
	for _, e := range entries {
		file := apiv1.LayoutFile{}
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
