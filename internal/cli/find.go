// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storagepath"
)

// findFlags are the flags find and search share (cli.yaml, find's
// `flags`; search takes them without the group flags).
type findFlags struct {
	tags            []string
	ownTags         []string
	missingTags     []string
	refreshStatus   []string
	minSize         string
	minFileSize     string
	maxFileSize     string
	maxSize         string
	registeredSince string
	registeredUntil string
	refreshedSince  string
	refreshedUntil  string
	modifiedSince   string
	modifiedUntil   string
	includeVarve    bool
	sort            string
	reverse         bool
	groupBy         []string
	groupSort       string
	groupLimit      string
	paging          pageFlags
}

func (f *findFlags) add(command *cobra.Command, groups bool) {
	arrayFlag(command, &f.tags, "tag", "t", formKeyValue, "Only paths the tag applies to, inherited or set")
	arrayFlag(command, &f.ownTags, "own-tag", "", formKeyValue, "Only paths the tag is set on")
	arrayFlag(command, &f.missingTags, "missing-tag", "", "KEY", "Only paths no value of KEY applies to")
	arrayFlag(command, &f.refreshStatus, "refresh-status", "", "STATUS", "Only paths whose last refresh is: never, absent, truncated or full")
	stringFlag(command, &f.minSize, "min-size", "", formSize, "Only paths of at least SIZE: on disk for a Filesystem")
	stringFlag(command, &f.maxSize, "max-size", "", formSize, "Only paths of at most SIZE: on disk for a Filesystem")
	stringFlag(command, &f.minFileSize, "min-file-size", "", formSize, "Only paths whose files add up to at least SIZE")
	stringFlag(command, &f.maxFileSize, "max-file-size", "", formSize, "Only paths whose files add up to at most SIZE")
	stringFlag(command, &f.registeredSince, "registered-since", "", formTime, "Only paths registered at or after TIME")
	stringFlag(command, &f.registeredUntil, "registered-before", "", formTime, "Only paths registered before TIME")
	stringFlag(command, &f.refreshedSince, "refreshed-since", "", formTime, "Only paths refreshed at or after TIME")
	stringFlag(command, &f.refreshedUntil, "refreshed-before", "", formTime, "Only paths last refreshed before TIME")
	stringFlag(command, &f.modifiedSince, "modified-since", "", formTime, "Only paths with a file modified at or after TIME")
	stringFlag(command, &f.modifiedUntil, "modified-before", "", formTime, "Only paths with no file modified at or after TIME")
	command.Flags().BoolVar(&f.includeVarve, "include-varve", false, "Also the folders Varve registers for itself")
	wordFlag(command, &f.sort, "sort", "FIELD", []string{"path", "registered", "refreshed", "size", "on-disk", "file-size", "files", "modified"}, "Order by: path, registered, refreshed, size, on-disk, file-size, files or modified")
	command.Flags().BoolVar(&f.reverse, "reverse", false, "The other way round")
	if groups {
		arrayFlag(command, &f.groupBy, "group-by", "", "KEY", "Print the values of a tag with their totals instead of the paths")
		wordFlag(command, &f.groupSort, "group-sort", "FIELD", []string{"size", "file-size", "files", "paths"}, "Order the values by: size, file-size, files or paths")
		stringFlag(command, &f.groupLimit, "group-limit", "", formN, "Print at most N values of each key (default 100)")
	}
	f.paging.add(command)
}

var findRules = rules{
	excludes: [][2]string{{"limit", "all"}, {"group-by", "limit"}, {"group-by", "all"}, {"group-by", "sort"}},
	needs:    [][2]string{{"group-sort", "group-by"}, {"group-limit", "group-by"}},
}

// query is the queryPaths body the flags send, without the scope of a
// TARGET.
func (f *findFlags) query(a *app) apiv1.PathQuery {
	filter := apiv1.PathFilter{}
	if len(f.tags) > 0 {
		filter.EffectiveTags = tagFilter(f.tags)
	}
	if len(f.ownTags) > 0 {
		filter.Tags = tagFilter(f.ownTags)
	}
	if len(f.missingTags) > 0 {
		keys := slices.Clone(f.missingTags)
		filter.MissingTags = &keys
	}
	if len(f.refreshStatus) > 0 {
		statuses := make([]apiv1.PathFilterObservationStatus, len(f.refreshStatus))
		for i, status := range f.refreshStatus {
			statuses[i] = apiv1.PathFilterObservationStatus(status)
		}
		filter.ObservationStatus = &statuses
	}
	filter.SizeBytes = sizeBounds(f.minFileSize, f.maxFileSize)
	// The size bounds apply to space on disk on a Filesystem and size in a Bucket.
	filter.ShownBytes = sizeBounds(f.minSize, f.maxSize)
	filter.RegisteredAt = a.timeRange(f.registeredSince, f.registeredUntil)
	filter.ObservedAt = a.timeRange(f.refreshedSince, f.refreshedUntil)
	filter.LastModifiedAt = a.timeRange(f.modifiedSince, f.modifiedUntil)
	if f.includeVarve {
		include := true
		filter.IncludeVarve = &include
	}

	query := apiv1.PathQuery{Filter: &filter, Limit: f.paging.limitValue()}
	if f.sort != "" {
		sort := map[string]apiv1.PathSort{
			"path":       apiv1.PathSortPath,
			"registered": apiv1.PathSortRegisteredAt,
			"refreshed":  apiv1.PathSortObservedAt,
			"size":       apiv1.PathSortShownBytes,
			"on-disk":    apiv1.PathSortShownBytes,
			"file-size":  apiv1.PathSortSizeBytes,
			"files":      apiv1.PathSortFileCount,
			"modified":   apiv1.PathSortLastModifiedAt,
		}[f.sort]
		query.Sort = &sort
	}
	if f.reverse {
		direction := apiv1.DirectionDesc
		query.Direction = &direction
	}
	if len(f.groupBy) > 0 {
		keys := slices.Clone(f.groupBy)
		query.GroupBy = &keys
		include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}
		query.Include = &include
	}
	if f.groupSort != "" {
		sort := map[string]apiv1.PathQueryGroupSort{
			"size":      apiv1.PathQueryGroupSortShownBytes,
			"file-size": apiv1.PathQueryGroupSortSizeBytes,
			"files":     apiv1.PathQueryGroupSortFileCount,
			"paths":     apiv1.PathQueryGroupSortPathCount,
		}[f.groupSort]
		query.GroupSort = &sort
	}
	if f.groupLimit != "" {
		limit, _ := parseN(f.groupLimit)
		value := int(min(limit, 1<<31-1))
		query.GroupLimit = &value
	}

	return query
}

// tagFilter groups KEY=VALUE pairs by key, the values of one key in one
// list.
func tagFilter(pairs []string) *apiv1.TagFilter {
	filter := apiv1.TagFilter{}
	for _, pair := range pairs {
		key, value, _ := parseKeyValue(pair)
		filter[key] = append(filter[key], value)
	}

	return &filter
}

func (a *app) timeRange(since, before string) *apiv1.TimeRange {
	if since == "" && before == "" {
		return nil
	}

	now := a.now()
	window := &apiv1.TimeRange{}
	if since != "" {
		at, _ := parseTime(now, since)
		window.Gte = &apiv1.Timestamp{Time: at}
	}
	if before != "" {
		at, _ := parseTime(now, before)
		window.Lt = &apiv1.Timestamp{Time: at}
	}

	return window
}

// sizeBounds converts inclusive CLI bounds to the query's half-open range.
func sizeBounds(minimum, maximum string) *apiv1.SizeRange {
	if minimum == "" && maximum == "" {
		return nil
	}

	bounds := &apiv1.SizeRange{}
	if minimum != "" {
		least, fraction, _ := sizeBytes(minimum)
		if fraction {
			least++
		}
		bounds.Gte = &least
	}
	if maximum != "" {
		most, _ := parseSize(maximum)
		if most < math.MaxInt64 {
			below := most + 1
			bounds.Lt = &below
		} else if bounds.Gte == nil {
			// A lower bound of zero still requires a measurement.
			bounds.Gte = new(int64)
		}
	}

	return bounds
}

func (a *app) newFind() *cobra.Command {
	var flags findFlags
	command := &cobra.Command{
		Use:   "find [TARGET]",
		Short: "Find registered paths by place, tags, size and age",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	flags.add(command, true)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := findRules.check(command); err != nil {
			return err
		}
		var typed *typedTarget
		if len(args) == 1 {
			read, err := a.readTarget(args[0])
			if err != nil {
				return err
			}
			typed = &read
		}

		return a.queryPaths(command, typed, flags.query(a), flags.paging.all, queryView{})
	}

	return command
}

func (a *app) newSearch() *cobra.Command {
	var (
		flags findFlags
		in    string
	)
	command := &cobra.Command{
		Use:   "search TERM...",
		Short: "Find registered paths by words in what was written about them",
		Args:  operands([]string{"TERM"}, 0, true),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	flags.add(command, false)
	stringFlag(command, &in, "in", "", "TARGET", "Only paths at or under TARGET")

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := findRules.check(command); err != nil {
			return err
		}
		var typed *typedTarget
		if command.Flags().Changed("in") {
			read, err := a.readTarget(in)
			if err != nil {
				return err
			}
			typed = &read
		}

		query := flags.query(a)
		terms := slices.Clone(args)
		query.Filter.Terms = &terms

		return a.queryPaths(command, typed, query, flags.paging.all, queryView{matches: true})
	}

	return command
}

// queryView is what a command prints of queryPaths beside its rows: search
// the column MATCH; paths the columns of --fields and --add-field and, for
// a list with no row, the note of a folder with nothing registered under it
// in place of find's.
type queryView struct {
	matches    bool
	projection lsProjection
	folder     bool
}

// queryPaths scopes the query by the TARGET, when there is one, calls
// queryPaths, and prints its paths, or its groups when it asked for them.
func (a *app) queryPaths(command *cobra.Command, typed *typedTarget, query apiv1.PathQuery, all bool, view queryView) error {
	return a.run(command, readRecord, pagesLimit(all, readLimit), func(ctx context.Context, s *session) error {
		if typed != nil {
			if err := s.scopeQuery(ctx, *typed, query.Filter); err != nil {
				return err
			}
		}

		target := s.rowTarget(ctx)
		// The size columns are headed once the rows are known.
		columnsFor := func(list listFigures) []column[pathRow] {
			columns := append(s.registeredColumns(ctx, list), subtreeLeftOutColumns()...)
			if view.matches {
				columns = append(columns, column[pathRow]{
					header:   "MATCH",
					tsvNames: []string{"match"},
					show:     wideOnly,
					text:     func(r pathRow) string { return matchFields(r.match) },
					tsv:      func(r pathRow) []string { return []string{tsvValue(matchFields(r.match))} },
				})
			}
			return projectLsColumns(append(columns, typeAsColumn(target)), view.projection)
		}
		columns := columnsFor(listFigures{})
		// A list the command line groups is one answer and has no pages.
		paged := all && query.GroupBy == nil
		stream := newRowStream(a, command, paged, columns)
		defer stream.end()
		if paged && typed != nil {
			shown := displayWord(typed.word)
			if s.target != nil {
				shown = s.target.address()
			}
			stream.progress.start(printableTarget(shown), false)
		}

		var groups map[string]apiv1.PathGroup
		var rows []pathRow
		result, err := readEachPage(all, func(cursor *string) ([]byte, error) {
			query.Cursor = cursor
			response, err := s.client.QueryPathsWithResponse(ctx, query)
			if err != nil {
				return nil, err
			}
			if response.JSON200 == nil {
				return nil, unexpected(response.Status())
			}
			groups = response.JSON200.Groups
			return response.Body, nil
		}, func(items []apiv1.PathQueryItem, answered pageInfo) error {
			pageRows := make([]pathRow, len(items))
			for i, item := range items {
				pageRows[i] = rowOfQueryItem(item)
			}
			rows = append(rows, pageRows...)
			return stream.page(pageRows, answered)
		})
		if err != nil {
			return err
		}
		stream.end()

		out := command.OutOrStdout()
		if query.GroupBy != nil {
			if a.format == formatJSON {
				return writeJSON(out, result.body)
			}
			if err := s.writeGroups(ctx, out, *query.GroupBy, groups); err != nil {
				return err
			}
			return s.noteGroupsMeasuredAfter(ctx, *query.Filter, groups)
		}

		if len(rows) == 0 && a.format != formatJSON && !stream.streaming {
			if view.folder && a.format != formatTSV {
				s.noteNoneUnder(ctx, *typed, s.target, "no registered paths at or under ")
				return nil
			}
			return writeNoRow(s, out, columns)
		}

		list := figuresOfRows(rows, func(r pathRow) string { return r.storageID })
		list.wide = a.format == formatWide
		stream.columns = columnsFor(list)
		if err := stream.print(pages[pathRow]{items: rows, last: page[pathRow]{NextCursor: result.last.NextCursor, Total: result.last.Total}, body: result.body}); err != nil {
			return err
		}
		list.note(a, command)
		s.notePathRows(list, stream.columns, rows)
		noteUntyped(a, command, rows, target)

		return nil
	})
}

func matchFields(match *apiv1.PathMatch) string {
	if match == nil {
		return ""
	}
	fields := make([]string, len(match.Fields))
	for i, field := range match.Fields {
		fields[i] = string(field)
	}

	return strings.Join(fields, ",")
}

// scopeQuery puts what the TARGET names into the filter (cli.yaml, find's
// TARGET): a path in a storage sends storage_ids and under_path, "" for
// its root; a path
// on a machine sends machine with its ID and the path, unplaced.
func (s *session) scopeQuery(ctx context.Context, typed typedTarget, filter *apiv1.PathFilter) error {
	at, err := s.locate(ctx, typed)
	if err != nil {
		return err
	}

	if at.storage != nil {
		ids := []apiv1.StorageID{at.storage.ID}
		filter.StorageIds = &ids
		path := s.diskSpelling(ctx, at)
		filter.UnderPath = &path
		target := s.addressed(ctx, *at.storage, path)
		s.target = &target
		s.traceTarget(typed.word, s.target.address())
		return nil
	}

	scope := apiv1.MachineScope{ID: at.machine.ID}
	path := at.machineScopePath()
	if path != "" {
		scope.Path = &path
	}
	filter.Machine = &scope
	s.traceTarget(typed.word, string(at.machine.Slug)+":"+at.machinePath)

	return nil
}

// machineScopePath writes the path using the grammar selected when it was read.
func (at location) machineScopePath() string {
	return storagepath.MachinePath(at.machinePath, at.windowsPath)
}

// writeNoRow writes a list of find or search that has no row
// (api/v1/spec/cli/commands/find.md): the header row alone with tsv,
// and with table and wide nothing on standard output and a note that
// nothing matched.
func writeNoRow[T any](s *session, writer io.Writer, columns []column[T]) error {
	if s.app.format == formatTSV {
		return writeTSV(writer, s.app.listOptions(), columns, nil)
	}
	s.app.note(s.command, "no registered paths match")

	return nil
}

// groupRow is one value of a key of group_by.
type groupRow struct {
	key   string
	value apiv1.PathGroupValue
}

// writeGroups prints the groups in the order of group_by, and their notes.
func (s *session) writeGroups(ctx context.Context, writer io.Writer, keys []string, groups map[string]apiv1.PathGroup) error {
	var hasCost bool
	now := s.app.now()
	var rows []groupRow
	for _, key := range keys {
		for _, value := range groups[key].Values {
			rows = append(rows, groupRow{key: key, value: value})
			hasCost = hasCost || hasAmount(value.EstimatedStorageCost)
		}
	}

	bounded := func(r groupRow) bool { return r.value.TruncatedCount > 0 }
	values := valueColumn("VALUE", "value", func(r groupRow) any {
		if r.value.Value == nil {
			return nil
		}
		return *r.value.Value
	})
	columns := []column[groupRow]{
		valueColumn("KEY", "key", func(r groupRow) any { return r.key }),
		values,
		groupCountColumn("PATHS", "path_count", func(r groupRow) int64 { return r.value.PathCount }),
		{
			header:   "FILES",
			tsvNames: []string{"file_count"},
			text:     func(r groupRow) string { return filesCell(r.value.FileCount, bounded(r)) },
			tsv:      func(r groupRow) []string { return []string{tsvValue(r.value.FileCount)} },
		},
		{
			header:   "SIZE",
			tsvNames: []string{"size_bytes"},
			text:     func(r groupRow) string { return sizeCell(r.value.SizeBytes, bounded(r)) },
			tsv:      func(r groupRow) []string { return []string{tsvValue(r.value.SizeBytes)} },
		},
		{
			header:   "ALLOCATED",
			tsvNames: []string{"allocated_bytes"},
			show:     wideOnly,
			text:     func(r groupRow) string { return sizeCell(r.value.AllocatedBytes, bounded(r)) },
			tsv:      func(r groupRow) []string { return []string{tsvValue(r.value.AllocatedBytes)} },
		},
		{
			header:   "MODIFIED",
			tsvNames: []string{"last_modified_at"},
			show:     wideOnly,
			text:     func(r groupRow) string { return timeCell(now, r.value.LastModifiedAt) },
			tsv:      func(r groupRow) []string { return []string{timeTSV(r.value.LastModifiedAt)} },
		},
		wide(groupCountColumn("UNREFRESHED", "unobserved_count", func(r groupRow) int64 { return r.value.UnobservedCount })),
		wide(groupCountColumn("TRUNCATED", "truncated_count", func(r groupRow) int64 { return r.value.TruncatedCount })),
		{
			header:   "OLDEST",
			tsvNames: []string{"oldest_observed_at"},
			show:     wideOnly,
			text:     func(r groupRow) string { return timeCell(now, r.value.OldestObservedAt) },
			tsv:      func(r groupRow) []string { return []string{timeTSV(r.value.OldestObservedAt)} },
		},
		{
			header:   "NEWEST",
			tsvNames: []string{"newest_observed_at"},
			show:     wideOnly,
			text:     func(r groupRow) string { return timeCell(now, r.value.NewestObservedAt) },
			tsv:      func(r groupRow) []string { return []string{timeTSV(r.value.NewestObservedAt)} },
		},
	}

	columns = append(columns, wide(groupCountColumn("UNCOSTED", "cost_unknown_count", func(r groupRow) int64 { return r.value.CostUnknownCount })), column[groupRow]{
		header:   "UNPRICED",
		tsvNames: []string{"unpriced_objects", "unpriced_bytes"},
		show:     wideOnly,
		text:     func(r groupRow) string { return unpricedCostLabel(r.value.EstimatedStorageCost) },
		tsv: func(r groupRow) []string {
			cost := r.value.EstimatedStorageCost
			if cost == nil {
				return []string{tsvNull, tsvNull}
			}
			return []string{tsvValue(cost.UnpricedObjects), tsvValue(cost.UnpricedBytes)}
		},
	}, column[groupRow]{
		header:   "PRICE BASIS",
		tsvNames: []string{"price_basis"},
		show:     tsvOnly,
		tsv:      func(r groupRow) []string { return []string{priceBasisTSV(r.value.EstimatedStorageCost)} },
	}, column[groupRow]{
		header:   "LEFT OUT",
		tsvNames: []string{"unsized_files", "unmeasured_entries", "size_unknown_count", "allocation_unknown_count"},
		show:     tsvOnly,
		tsv: func(r groupRow) []string {
			value := r.value
			return []string{tsvValue(value.UnsizedFiles), tsvValue(value.UnmeasuredEntries), tsvValue(value.SizeUnknownCount), tsvValue(value.AllocationUnknownCount)}
		},
	})
	if hasCost || s.app.format == formatTSV {
		columns = slices.Insert(columns, 5, groupCostColumn())
	}
	if len(rows) == 0 {
		return writeNoRow(s, writer, columns)
	}
	if s.app.format != formatTSV {
		if err := writeGroupSource(writer, s.app.now(), keys, groups); err != nil {
			return err
		}
		if err := writeGroupBases(writer, keys, groups); err != nil {
			return err
		}
	}

	if err := writeList(writer, s.app.format, s.app.listOptions(), columns, rows); err != nil {
		return err
	}
	for _, key := range keys {
		s.noteGroupCut(key, groups[key])
	}
	leftOut := rowsLeftOut{diskColumn: "ALLOCATED"}
	for _, row := range rows {
		value := row.value
		// A path in a Bucket adds no space on disk to a figure that a
		// path of a Filesystem adds to.
		bucketPaths := value.AllocatedBytes != nil && value.AllocationUnknownCount > value.SizeUnknownCount
		leftOut.paths = leftOut.paths || bucketPaths
		if bucketPaths {
			leftOut.count(value.UnsizedFiles, 1)
		} else {
			leftOut.count(value.UnsizedFiles, value.UnmeasuredEntries)
		}
	}
	// ALLOCATED is printed in wide alone.
	if s.app.format != formatWide {
		leftOut.allocated = 0
	}
	s.noteRowsLeftOut(leftOut)

	if hasCost && s.app.format != formatTSV {
		s.noteGroupCosts(rows, groups, markedCells(columnCells(columns, "COST/MO", rows)))
		s.noteGroupTiering(ctx, groups)
	}
	var mixed bool
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		group := groups[key]
		if group.Overlaps {
			s.app.note(s.command, "the values of "+key+" overlap: a file may be counted under two of them")
		}
		s.noteGroupUnobserved(key, group)
		mixed = mixed || group.Basis == apiv1.PathGroupBasisMixed
	}
	if mixed {
		s.app.note(s.command, "for storage without an inventory in use, group totals use the last path observations")
	}

	return nil
}

// noteGroupsMeasuredAfter writes, for each storage whose paths a printed
// value added up from the inventory in use (basis partition), the note of
// its matching paths measured after that inventory (noteMeasuredAfter).
func (s *session) noteGroupsMeasuredAfter(ctx context.Context, filter apiv1.PathFilter, groups map[string]apiv1.PathGroup) error {
	if s.app.format == formatJSON || s.app.format == formatTSV {
		return nil
	}

	var partition []apiv1.StorageID
	for _, group := range groups {
		if len(group.Values) == 0 {
			continue
		}
		for _, storage := range group.Storages {
			if storage.Basis == apiv1.PathGroupStorageBasisPartition && !slices.Contains(partition, storage.StorageID) {
				partition = append(partition, storage.StorageID)
			}
		}
	}
	slices.Sort(partition)

	for _, id := range partition {
		storage, err := s.getStorage(ctx, string(id))
		if err != nil {
			return err
		}
		listed, ok, err := s.inventoryListedAt(ctx, *storage)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := s.noteMeasuredAfter(ctx, *storage, filter, filter.UnderPath, listed); err != nil {
			return err
		}
	}

	return nil
}

// writeGroupBases writes, above the header row, one line for each key
// whose totals are overlapping registered-path totals (basis subtree or
// mixed) and of which a value is printed, in the order of group_by.
func writeGroupBases(writer io.Writer, keys []string, groups map[string]apiv1.PathGroup) error {
	for _, key := range keys {
		group := groups[key]
		overlapping := group.Basis == apiv1.PathGroupBasisSubtree || group.Basis == apiv1.PathGroupBasisMixed
		if len(group.Values) == 0 || !overlapping {
			continue
		}
		line := printable(key) + ": overlapping registered-path totals; exclusive totals come only from an inventory"
		if _, err := fmt.Fprintln(writer, line); err != nil {
			return err
		}
	}

	return nil
}

// maxGroupLimit is the most values of a key --group-limit takes.
const maxGroupLimit = 1000

// noteGroupCut writes the note of a key that has more values than were
// printed, with table, wide and tsv, as noteCut does for a cut list. The
// flag that prints every value is named while --group-limit takes it.
func (s *session) noteGroupCut(key string, group apiv1.PathGroup) {
	shown := int64(len(group.Values))
	if shown >= group.TotalValues {
		return
	}

	sentence := costGroupedDigits(shown) + " of " + costGroupedDigits(group.TotalValues) + " values of " + key + " shown"
	if group.TotalValues <= maxGroupLimit {
		sentence += fmt.Sprintf("; --group-limit %d for every value", group.TotalValues)
	}
	writeMessage(s.command.ErrOrStderr(), "note", sentence, nil)
}

// noteGroupUnobserved writes the note of the paths of a key's printed
// values that were never refreshed: counted in PATHS, and not in FILES or
// SIZE.
func (s *session) noteGroupUnobserved(key string, group apiv1.PathGroup) {
	var unobserved int64
	for _, value := range group.Values {
		unobserved += value.UnobservedCount
	}

	switch unobserved {
	case 0:
		return
	case 1:
		s.app.note(s.command, key+": 1 path was never refreshed and is not in FILES or SIZE")
	default:
		s.app.note(s.command, key+": "+costGroupedDigits(unobserved)+" paths were never refreshed and are not in FILES or SIZE")
	}
}

func groupCountColumn(header, name string, count func(groupRow) int64) column[groupRow] {
	return column[groupRow]{
		header:   header,
		tsvNames: []string{name},
		text:     func(r groupRow) string { return costGroupedDigits(count(r)) },
		tsv:      func(r groupRow) []string { return []string{tsvValue(count(r))} },
	}
}

// filesCell is a group's file count in a cell; — when no path of the value
// is measured.
func filesCell(files *int64, truncated bool) string {
	if files == nil {
		return unknownCell
	}

	return cellBound(costGroupedDigits(*files), truncated)
}

func groupCostColumn() column[groupRow] {
	return column[groupRow]{
		header:   "COST/MO",
		tsvNames: []string{"monthly_usd"},
		text: func(r groupRow) string {
			cost := r.value.EstimatedStorageCost
			if !hasAmount(cost) {
				return unknownCell
			}
			bounded := r.value.CostUnknownCount > 0 || r.value.TruncatedCount > 0 || cost.UnpricedObjects > 0
			return costCell(cost, bounded, false)
		},
		tsv: func(r groupRow) []string {
			cost := r.value.EstimatedStorageCost
			if !hasAmount(cost) {
				return []string{tsvNull}
			}
			return []string{*cost.MonthlyUsd}
		},
	}
}

// noteGroupCosts writes the notes of the estimated costs of the groups'
// values, whose cells of COST/MO have marks. A group has no classes, so
// no cell has the mark of Intelligent-Tiering.
func (s *session) noteGroupCosts(rows []groupRow, groups map[string]apiv1.PathGroup, marks costMarks) {
	oldest, several, azure := shownPricing(rows, groups)
	if !oldest.IsZero() {
		s.noteCosts(estimateNote(oldest, several), marks, assumedGroupedNote, azure)
	}

	var unknown bool
	for _, row := range rows {
		unknown = unknown || row.value.CostUnknownCount > 0
		cost := row.value.EstimatedStorageCost
		if s.app.format != formatTable || !hasAmount(cost) || cost.UnpricedObjects == 0 {
			continue
		}
		value := unknownCell
		if row.value.Value != nil {
			value = *row.value.Value
		}
		s.app.note(s.command, row.key+"="+value+": "+unpricedCostLabel(cost)+" have no price and are not in COST/MO")
	}
	if unknown {
		s.app.note(s.command, "COST/MO leaves out the paths that have no known cost: those of a Filesystem, of a Bucket with no inventory in use, and those for which the inventory in use has no figure")
	}
}

// noteGroupTiering writes tieringNote, after the slug, for each Bucket of
// the groups priced at Amazon S3's table, from one usage report of its root.
// A Bucket whose usage report cannot be read gets a warning instead.
func (s *session) noteGroupTiering(ctx context.Context, groups map[string]apiv1.PathGroup) {
	var buckets []apiv1.StorageID
	for _, group := range groups {
		for _, storage := range group.Storages {
			if storage.Pricing != nil && storage.Pricing.Service == "aws-s3" && !slices.Contains(buckets, storage.StorageID) {
				buckets = append(buckets, storage.StorageID)
			}
		}
	}
	slices.Sort(buckets)

	for _, id := range buckets {
		storage, err := s.getStorage(ctx, string(id))
		var response *apiv1.GetUsageResponse
		if err == nil {
			response, err = s.client.GetUsageWithResponse(ctx, string(id), &apiv1.GetUsageParams{Depth: new(0)})
		}
		if err == nil && response.JSON200 == nil {
			err = unexpected(response.Status())
		}
		if err != nil {
			s.app.warn(s.command, "the Intelligent-Tiering objects of "+string(id)+" could not be read: "+err.Error())
			continue
		}

		if note := tieringNote(*response.JSON200); note != "" {
			s.app.note(s.command, s.rooted(ctx, *storage).label()+": "+note)
		}
	}
}

// shownPricing is the day of the oldest price table that may have priced
// a row's amount, whether those tables are of several days, and whether a
// table of Azure's priced a row. A key's storages are those of all its
// values, shown or not: a key that has a row with an amount gives the
// tables of all its storages, and where it has values not shown, Azure's
// table counts only where it is the key's one table.
func shownPricing(rows []groupRow, groups map[string]apiv1.PathGroup) (oldest time.Time, several, azure bool) {
	for key, group := range groups {
		if !slices.ContainsFunc(rows, func(row groupRow) bool { return row.key == key && hasAmount(row.value.EstimatedStorageCost) }) {
			continue
		}

		var priced, azurePriced int
		for _, storage := range group.Storages {
			if storage.Pricing == nil {
				continue
			}
			date := storage.Pricing.RatesAsOf.Time
			several = several || (!oldest.IsZero() && !date.Equal(oldest))
			if oldest.IsZero() || date.Before(oldest) {
				oldest = date
			}
			priced++
			if isAzure(storage.Pricing) {
				azurePriced++
			}
		}
		cut := group.TotalValues > int64(len(group.Values))
		azure = azure || azurePriced > 0 && (!cut || azurePriced == priced)
	}

	return oldest, several, azure
}

// wide marks a column as one of wide and tsv alone.
func wide[T any](c column[T]) column[T] {
	c.show = wideOnly
	return c
}
