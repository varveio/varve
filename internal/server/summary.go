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

// Keep the experimental route and its allowed query together.
func init() {
	queryParameters["GET /api/v1/storage/{storage}/file-patterns"] = []string{"path", "source", "max_duration_seconds", "anonymous"}
}

// filePatternsLimit bounds the read of one summary, as UsageTimeout bounds a
// usage report's; past it the operation answers FILE_PATTERNS_TIME_LIMIT. A test
// lowers it.
var filePatternsLimit = 30 * time.Second

// errFilePatternsLimit is the cause of the summary's own deadline, which tells it
// from any other that ends the read.
var errFilePatternsLimit = errors.New("summary time limit")

func (ops *operations) featuresWithFilePatterns() []string {
	features := recordFeatures()
	if ops.backend.Service.SupportsFilePatternSummary() {
		features = append(features, "file-patterns")
	}
	return features
}

// GetFilePatterns describes repeating layouts under a Bucket prefix in its
// current inventory. The time limit covers the whole operation: a caller that
// gives up is answered CANCELLED first, whatever the read returned, then a
// read its own deadline ended, even one that finished after it,
// FILE_PATTERNS_TIME_LIMIT, unless the read failed of itself.
func (ops *operations) GetFilePatterns(ctx context.Context, request apiv1.GetFilePatternsRequestObject) (apiv1.GetFilePatternsResponseObject, error) {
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
	if live {
		return ops.getLiveFilePatterns(ctx, request, budget)
	}

	readCtx, cancel := context.WithTimeoutCause(ctx, filePatternsLimit, errFilePatternsLimit)
	defer cancel()
	report, entriesRead, err := ops.getFilePatterns(readCtx, request)

	ended := err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	switch {
	case ctx.Err() != nil:
		return nil, domainError(ctx.Err(), request.Storage)
	case ended && errors.Is(context.Cause(readCtx), errFilePatternsLimit):
		entries := entriesRead
		var stopped *pathsummary.Stopped
		if errors.As(err, &stopped) {
			entries = stopped.Entries
		}
		return nil, filePatternsTimedOut(entries, err)
	case err != nil:
		return nil, domainError(err, request.Storage)
	}
	return apiv1.GetFilePatterns200JSONResponse(report), nil
}

func (ops *operations) getLiveFilePatterns(ctx context.Context, request apiv1.GetFilePatternsRequestObject, budget time.Duration) (apiv1.GetFilePatternsResponseObject, error) {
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
		return nil, domainErrorWithContext(ctx, err, request.Storage)
	}

	report := liveLayoutReport(summary, facts, path)
	report.StorageID = id.String()
	return liveFilePatternsResponse{report, ops.liveInventorySuggestion(ctx, id, true)}, nil
}

func liveLayoutReport(summary pathsummary.Summary, facts storage.LiveRead, path string) apiv1.FilePatternSummary {
	report := filePatternReport(summary)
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

type liveFilePatternsResponse struct {
	apiv1.FilePatternSummary
	suggestedInventory string
}

// VisitGetFilePatternsResponse writes the live summary and its optional inventory step.
func (response liveFilePatternsResponse) VisitGetFilePatternsResponse(w http.ResponseWriter) error {
	setLiveInventorySuggestion(w, response.suggestedInventory)
	return apiv1.GetFilePatterns200JSONResponse(response.FilePatternSummary).VisitGetFilePatternsResponse(w)
}

// getFilePatterns resolves the storage and reads its summary under ctx.
func (ops *operations) getFilePatterns(ctx context.Context, request apiv1.GetFilePatternsRequestObject) (apiv1.FilePatternSummary, int64, error) {
	id, err := ops.resolveStorage(ctx, request.Storage)
	if err != nil {
		return apiv1.FilePatternSummary{}, 0, err
	}
	path := ""
	if request.Params.Path != nil {
		path = *request.Params.Path
	}
	summary, record, err := ops.backend.Service.PathLayouts(ctx, id, path)
	if err != nil {
		return apiv1.FilePatternSummary{}, 0, err
	}
	if record.Result == nil || record.Result.ListingFinishedAt.IsZero() {
		return apiv1.FilePatternSummary{}, summary.EntriesRead, unanswerable("observed_at")
	}

	report := filePatternReport(summary)
	report.StorageID = id.String()
	report.Path = path
	report.InventoryID = new(extid.NewInventoryID(record.ID).String())
	report.ObservedAt = timestamp(record.Result.ListingFinishedAt)
	report.Coverage = apiv1.Coverage(record.Result.Coverage)
	report.UnreadEntriesOnly = record.Result.UnreadEntriesOnly
	return report, summary.EntriesRead, nil
}

// filePatternsTimedOut is the refusal of a summary whose read ran out of
// filePatternsLimit, with the distinct entries it had read.
func filePatternsTimedOut(entries int64, cause error) error {
	seconds := int64(filePatternsLimit / time.Second)
	message := fmt.Sprintf("the summary did not finish in %d seconds; it had read %d entries", seconds, entries)

	return apierr.Wrap(apierr.CodeFilePatternsTimeLimit, message, map[string]any{
		"entries_read":  entries,
		"limit_seconds": seconds,
	}, cause)
}

// filePatternReport keeps the engine's row order, which is the order a client shows.
func filePatternReport(s pathsummary.Summary) apiv1.FilePatternSummary {
	report := apiv1.FilePatternSummary{
		Abstained:           s.Abstain,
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
		DescriptorFiles:     make([]apiv1.FilePatternSummaryDescriptor, 0, len(s.DescriptorFiles)),
		LargestFiles:        layoutFiles(s.Largest, s.OnDisk),
		Rows:                make([]apiv1.FilePatternSummaryRow, 0, len(s.Top)),
		ImmediateFolders:    layoutFolders(s),
		UncoveredBranches:   make([]apiv1.FilePatternSummaryBranch, 0, len(s.UncoveredBranches)),
	}
	if s.OnDisk {
		report.OtherEntries = new(filePatternMeasure(s.Others, true))
	}
	if s.FoldersCapped {
		report.Caps = append(report.Caps, "folder_limit")
		slices.Sort(report.Caps)
	}

	for _, r := range s.Top {
		row := apiv1.FilePatternSummaryRow{
			Template: r.Template,
			Group:    r.Group,
			Matched:  filePatternMeasure(r.Measure, s.OnDisk),
			Examples: r.Examples,
			Fields:   make([]apiv1.FilePatternSummaryField, 0, len(r.Fields)),
		}
		for _, e := range r.Fields {
			row.Fields = append(row.Fields, layoutField(e))
		}
		report.Rows = append(report.Rows, row)
	}
	for _, d := range s.DescriptorFiles {
		descriptor := apiv1.FilePatternSummaryDescriptor{Name: d.Name, Matched: filePatternMeasure(d.Measure, s.OnDisk)}
		if d.Nearest != "" {
			descriptor.Nearest = &d.Nearest
		}
		report.DescriptorFiles = append(report.DescriptorFiles, descriptor)
	}
	for _, b := range s.UncoveredBranches {
		report.UncoveredBranches = append(report.UncoveredBranches, apiv1.FilePatternSummaryBranch{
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
func layoutField(e pathsummary.Evidence) apiv1.FilePatternSummaryField {
	field := apiv1.FilePatternSummaryField{
		Placeholder: e.Position + 1,
		Name:        e.Name,
		Type:        apiv1.FilePatternSummaryFieldType(strings.ToLower(e.Type)),
		TopValues:   []apiv1.FilePatternSummaryFieldValue{},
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
		field.RangeStatus = new(apiv1.FilePatternSummaryFieldRangeStatus(st.Range))
	}
	for _, v := range st.Top {
		field.TopValues = append(field.TopValues, apiv1.FilePatternSummaryFieldValue{Value: v.Value, FileCount: v.Paths})
	}
	return field
}

// layoutFolders preserves the engine’s file count, size and name ordering.
func layoutFolders(s pathsummary.Summary) []apiv1.FilePatternSummaryFolder {
	folders := make([]apiv1.FilePatternSummaryFolder, 0, len(s.Folders))
	for _, f := range s.Folders {
		folder := apiv1.FilePatternSummaryFolder{Name: f.Name, Subtree: filePatternMeasure(f.Measure, s.OnDisk)}
		if s.Abstain {
			folder.LayoutConfirmed = new(s.FolderLayouts[f.Name])
		}
		folders = append(folders, folder)
	}
	return folders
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

func layoutFiles(entries []pathsummary.Example, onDisk bool) []apiv1.FilePatternSummaryFile {
	files := make([]apiv1.FilePatternSummaryFile, 0, len(entries))
	for _, e := range entries {
		file := apiv1.FilePatternSummaryFile{}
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
