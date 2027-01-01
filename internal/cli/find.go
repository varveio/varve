// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathquery"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

// findFlags are the flags find and search share (cli.yaml, find's
// `flags`; search takes them without the group flags).
type findFlags struct {
	tags            []string
	directTags      []string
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
	// includeAutomatic lists the automatic registrations too.
	includeAutomatic bool
	queryText        string
	sort             string
	reverse          bool
	groupBy          []string
	groupSort        string
	groupLimit       string
	facets           []string
	facetLimit       string
	paging           pageFlags
}

func (f *findFlags) add(command *cobra.Command, groups bool) {
	arrayFlag(command, &f.tags, "tag", "t", formKeyValue, "Only paths the tag applies to, inherited or set")
	arrayFlag(command, &f.directTags, "direct-tag", "", formKeyValue, "Only paths the tag is set on directly")
	arrayFlag(command, &f.missingTags, "missing-tag", "", "KEY", "Only paths no value of KEY applies to")
	wordArrayFlag(command, &f.refreshStatus, "refresh-status", "STATUS", []string{"never", "absent", "truncated", "full"}, "Only paths whose last refresh is: never, absent, truncated or full")
	stringFlag(command, &f.minSize, "min-size", "", formSize, "Only paths of at least SIZE: on disk for a machine's Filesystem")
	stringFlag(command, &f.maxSize, "max-size", "", formSize, "Only paths of at most SIZE: on disk for a machine's Filesystem")
	stringFlag(command, &f.minFileSize, "min-file-size", "", formSize, "Only paths whose files add up to at least SIZE")
	stringFlag(command, &f.maxFileSize, "max-file-size", "", formSize, "Only paths whose files add up to at most SIZE")
	stringFlag(command, &f.registeredSince, "registered-since", "", formTime, "Only paths registered at or after TIME")
	stringFlag(command, &f.registeredUntil, "registered-before", "", formTime, "Only paths registered before TIME")
	stringFlag(command, &f.refreshedSince, "refreshed-since", "", formTime, "Only paths refreshed at or after TIME")
	stringFlag(command, &f.refreshedUntil, "refreshed-before", "", formTime, "Only paths last refreshed before TIME")
	stringFlag(command, &f.modifiedSince, "modified-since", "", formTime, "Only paths with a file modified at or after TIME")
	stringFlag(command, &f.modifiedUntil, "modified-before", "", formTime, "Only paths with no file modified at or after TIME")
	command.Flags().BoolVar(&f.includeVarve, "include-varve", false, "Also the folders Varve registers for itself")
	command.Flags().BoolVar(&f.includeAutomatic, "include-automatic", false, "Also the folders an inventory analysis registered automatically")
	stringFlag(command, &f.queryText, "query", "q", "QUERY", "Only paths that meet a query: env:prod @exit-code:137,143 size:>1GiB")
	stringFlag(command, &f.sort, "sort", "", "FIELD", "Order by: path, size, file_size, on_disk, files, modified, registered, refreshed, a tag KEY or @KEY")
	command.Flags().BoolVar(&f.reverse, "reverse", false, "The other way round")
	if groups {
		arrayFlag(command, &f.groupBy, "group-by", "", "KEY", "Print the values of a tag with their totals instead of the paths")
		wordFlag(command, &f.groupSort, "group-sort", "FIELD", []string{"size", "on_disk", "file_size", "files", "paths"}, "Order the values by: size, on_disk, file_size, files or paths")
		stringFlag(command, &f.groupLimit, "group-limit", "", formN, "Print at most N values of each key (default 100)")
	}
	arrayFlag(command, &f.facets, "facet", "", "@KEY", "Count matching paths by the values of an attribute (counts can overlap for string-set attributes)")
	stringFlag(command, &f.facetLimit, "facet-limit", "", formN, "Print at most N values of each facet key (default 50, up to 500)")
	f.paging.add(command)
}

var findRules = rules{
	excludes: [][2]string{
		{"limit", "all"},
		{"group-by", "limit"},
		{"group-by", "all"},
		{"group-by", "sort"},
		{"group-by", "facet"},
		{"facet", "limit"},
		{"facet", "all"},
		{"facet", "sort"},
	},
	needs: [][2]string{
		{"group-sort", "group-by"},
		{"group-limit", "group-by"},
		{"facet-limit", "facet"},
	},
}

// query is the queryPaths body the flags send, without the scope of a
// TARGET, once check has passed them. The filter flags write terms of
// filter.query, after words, the free text search looks for, and before
// --query.
func (f *findFlags) query(now time.Time, words ...string) apiv1.PathQuery {
	filter := apiv1.PathFilter{}
	terms := make([]string, 0, len(words))
	for _, word := range words {
		terms = append(terms, pathquery.QuoteValue(word))
	}
	terms = append(terms, f.terms(now)...)
	if text := pathquery.And(strings.Join(terms, " "), f.queryText); text != "" {
		filter.Query = &text
	}
	if f.includeVarve {
		include := true
		filter.IncludeVarve = &include
	}
	if f.includeAutomatic {
		filter.IncludeAutomatic = new(true)
	}

	query := apiv1.PathQuery{Filter: &filter, Limit: f.paging.limitValue()}
	if f.sort != "" {
		sort := f.sort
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
		sort := apiv1.PathQueryGroupSort(f.groupSort)
		query.GroupSort = &sort
	}
	if f.groupLimit != "" {
		limit, _ := parseN(f.groupLimit)
		value := int(min(limit, 1<<31-1))
		query.GroupLimit = &value
	}
	if len(f.facets) > 0 {
		// checkFacets has refused a key without its @.
		keys := make([]string, len(f.facets))
		for i, key := range f.facets {
			keys[i] = strings.TrimPrefix(key, "@")
		}
		query.Facets = &keys
		include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeFacets}
		query.Include = &include
	}
	if f.facetLimit != "" {
		limit, _ := parseN(f.facetLimit)
		value := int(min(limit, 1<<31-1))
		query.FacetLimit = &value
	}

	return query
}

// check refuses what the query would not read as typed: a tag key or a
// value of --tag, --direct-tag and --missing-tag, as a key the record
// does not read, as storage.CheckReadKey refuses it, or an empty value;
// and a --query that cannot be read. Each is checked alone, before any is
// written into the text, so a refusal names what was typed and where.
func (f *findFlags) check(now time.Time) error {
	if err := checkTags("tag", f.tags); err != nil {
		return err
	}
	if err := checkTags("direct-tag", f.directTags); err != nil {
		return err
	}
	for _, key := range f.missingTags {
		if err := checkKey("missing-tag", key); err != nil {
			return err
		}
	}

	return checkQuery("filter.query", f.queryText, now, pathquery.Parse)
}

// checkFacets refuses a --facet that is not @KEY, the spelling of an attribute
// everywhere: KEY alone names a tag, whose values --group-by counts.
func (a *app) checkFacets(command *cobra.Command, facets []string) error {
	for _, facet := range facets {
		key, attribute := strings.CutPrefix(facet, "@")
		if attribute && key != "" {
			continue
		}
		mistake := &usageError{sentence: fmt.Sprintf("--facet needs @KEY, got %q", displayOperand(facet))}
		if storage.CheckReadKey(key) == nil {
			finder := &session{app: a, command: command}
			mistake.steps = a.connected(command, []step{
				{"to count the values of an attribute", a.commandLine("--facet", "@"+key)},
				{"to count the values of a tag", finder.groupByCommand(key)},
			})
		}
		return mistake
	}

	return nil
}

// checkQuery refuses a query text that read cannot read, at its place in
// member. An empty text is no query.
func checkQuery[Query any](member, text string, now time.Time, read func(string, time.Time) (Query, error)) error {
	if text == "" {
		return nil
	}
	_, err := read(text, now)
	var invalid *pathquery.Error
	if errors.As(err, &invalid) {
		return invalid.Refused(member, text)
	}

	return err
}

// checkTags refuses a flag's KEY=VALUE pair whose key the record does not
// read, or whose value no tag holds: empty, or with U+0000.
func checkTags(flag string, pairs []string) error {
	for _, pair := range pairs {
		key, value, _ := parseKeyValue(pair)
		if err := checkKey(flag, key); err != nil {
			return err
		}
		switch {
		case value == "":
			return mistakef(`--%s: a value of "%s" is empty`, flag, key)
		case strings.ContainsRune(value, 0):
			// No tag holds one; the flag refuses text that is not UTF-8.
			return mistakef(`--%s: a value of "%s" holds U+0000`, flag, key)
		}
	}

	return nil
}

// checkKey refuses a flag's key that the record does not read.
func checkKey(flag, key string) error {
	var invalid *apierr.Error
	if err := storage.CheckReadKey(key); errors.As(err, &invalid) {
		return mistakef("--%s: %s", flag, invalid.Message())
	}

	return nil
}

// terms are the query terms the filter flags write, in the order of the
// flags.
func (f *findFlags) terms(now time.Time) []string {
	terms := tagTerms("", f.tags)
	terms = append(terms, tagTerms("direct:", f.directTags)...)
	for _, key := range f.missingTags {
		terms = append(terms, "-"+pathquery.TagField(key)+":*")
	}
	if len(f.refreshStatus) > 0 {
		terms = append(terms, "refresh:"+strings.Join(f.refreshStatus, ","))
	}
	terms = append(terms, sizeTerms("size", f.minSize, f.maxSize)...)
	terms = append(terms, sizeTerms("file_size", f.minFileSize, f.maxFileSize)...)
	terms = append(terms, timeTerms(now, "registered", f.registeredSince, f.registeredUntil)...)
	terms = append(terms, timeTerms(now, "refreshed", f.refreshedSince, f.refreshedUntil)...)
	terms = append(terms, timeTerms(now, "modified", f.modifiedSince, f.modifiedUntil)...)

	return terms
}

// tagTerms writes KEY=VALUE pairs as one term for each key, in the order
// of their first pair, the values given for it in one list, each quoted:
// KEY:"V1","V2". prefix is direct: for the tags set on the path itself.
func tagTerms(prefix string, pairs []string) []string {
	var keys []string
	values := map[string][]string{}
	for _, pair := range pairs {
		key, value, _ := parseKeyValue(pair)
		if _, seen := values[key]; !seen {
			keys = append(keys, key)
		}
		values[key] = append(values[key], pathquery.QuoteValue(value))
	}

	terms := make([]string, len(keys))
	for index, key := range keys {
		terms[index] = prefix + pathquery.TagField(key) + ":" + strings.Join(values[key], ",")
	}

	return terms
}

// timeTerms writes the CLI's inclusive since and exclusive before as
// FIELD:>=TIME and FIELD:<TIME, each an RFC 3339 instant.
func timeTerms(now time.Time, field, since, before string) []string {
	var terms []string
	if since != "" {
		at, _ := parseTime(now, since)
		terms = append(terms, timeTerm(field, ">=", at))
	}
	if before != "" {
		at, _ := parseTime(now, before)
		terms = append(terms, timeTerm(field, "<", at))
	}

	return terms
}

// timeTerm writes FIELD:OPERATORTIME, the time an RFC 3339 instant in
// UTC.
func timeTerm(field, operator string, at time.Time) string {
	return field + ":" + operator + at.UTC().Format(time.RFC3339Nano)
}

// sizeTerms writes the CLI's inclusive bounds as FIELD:>=BYTES and
// FIELD:<=BYTES, BYTES with its unit, as 1024B, so that no word after it is
// read as one; a minimum that is not whole bytes starts at the next.
func sizeTerms(field, minimum, maximum string) []string {
	var terms []string
	if minimum != "" {
		least, fraction, _ := sizeBytes(minimum)
		if fraction {
			least++
		}
		terms = append(terms, field+":>="+strconv.FormatInt(least, 10)+"B")
	}
	if maximum != "" {
		most, _ := parseSize(maximum)
		terms = append(terms, field+":<="+strconv.FormatInt(most, 10)+"B")
	}

	return terms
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

		now := a.now()
		if err := flags.check(now); err != nil {
			return a.refused(command, err)
		}
		if err := a.checkFacets(command, flags.facets); err != nil {
			return err
		}

		return a.queryPaths(command, typed, flags.query(now), flags.paging.all, queryView{})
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

		now := a.now()
		if err := flags.check(now); err != nil {
			return a.refused(command, err)
		}
		if err := a.checkFacets(command, flags.facets); err != nil {
			return err
		}

		return a.queryPaths(command, typed, flags.query(now, args...), flags.paging.all, queryView{matches: true})
	}

	return command
}

// refused reports err, found before any request was sent, as the
// refusal of a request is reported: a usage error as one, an API error in
// the command's format.
func (a *app) refused(command *cobra.Command, err error) error {
	ctx := command.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	s := &session{app: a, command: command, endpoint: a.endpointValue(command)}

	return s.report(ctx, err)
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
			return projectLsColumns(append(columns, typeAsColumn(a.host, target)), view.projection)
		}
		columns := columnsFor(listFigures{})
		// A list the command line groups or facets is one answer and has no pages.
		paged := all && query.GroupBy == nil && query.Facets == nil
		stream := newRowStream(a, command, paged, columns)
		defer stream.end()
		if paged && typed != nil {
			shown := displayWord(typed.word)
			if s.target != nil {
				shown = s.target.shownAddress()
			}
			stream.progress.start(printableTarget(shown), false)
		}

		var groups map[string]apiv1.PathGroup
		var facets *[]apiv1.PathAttributeFacet
		var omitted int64
		var total int64
		var rows []pathRow
		result, err := readEachPage(all, func(cursor *string) ([]byte, error) {
			query.Cursor = cursor
			answer, body, err := s.queryPaths(ctx, query)
			if err != nil {
				return nil, err
			}
			groups, facets, omitted, total = answer.Groups, answer.Facets, answer.OmittedAutomaticCount, answer.Total
			return body, nil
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
			if err := s.noteGroupsMeasuredAfter(ctx, *query.Filter, groups); err != nil {
				return err
			}
			if total == 0 {
				s.noteTagAsAttributeHint(ctx, query.Filter)
			}
			a.noteOmittedAutomatic(command, omitted)
			return nil
		}

		if query.Facets != nil {
			if a.format == formatJSON {
				return writeJSON(out, result.body)
			}
			var list []apiv1.PathAttributeFacet
			if facets != nil {
				list = *facets
			}
			if err := s.writeFacets(out, list, total); err != nil {
				return err
			}
			if total == 0 {
				s.noteTagAsAttributeHint(ctx, query.Filter)
			} else {
				s.noteUncarriedFacets(ctx, query.Filter, list)
			}
			a.noteOmittedAutomatic(command, omitted)
			return nil
		}

		if len(rows) == 0 && a.format != formatJSON && !stream.streaming {
			if view.folder && a.format != formatTSV {
				s.noteNoneUnder(ctx, *typed, s.target, "no registered paths at or under ")
				a.noteOmittedAutomatic(command, omitted)
				return nil
			}
			if err := writeNoRow(s, out, columns); err != nil {
				return err
			}
			if !view.folder {
				s.noteTagAsAttributeHint(ctx, query.Filter)
			}
			a.noteOmittedAutomatic(command, omitted)
			return nil
		}

		list := figuresOfRows(ctx, s, rows, func(r pathRow) string { return r.storageID })
		list.wide = a.format == formatWide
		stream.columns = columnsFor(list)
		if err := stream.print(pages[pathRow]{items: rows, last: page[pathRow]{NextCursor: result.last.NextCursor, Total: result.last.Total}, body: result.body}); err != nil {
			return err
		}
		list.note(a, command)
		s.notePathRows(ctx, list, stream.columns, rows)
		noteUntyped(a, command, rows, target)
		a.noteOmittedAutomatic(command, omitted)

		return nil
	})
}

// noteOmittedAutomatic says how many automatic registrations the answer
// left out, and how to list them.
func (a *app) noteOmittedAutomatic(command *cobra.Command, omitted int64) {
	switch omitted {
	case 0:
	case 1:
		a.note(command, "1 automatic registration is hidden; --include-automatic lists it")
	default:
		a.note(command, FormatCount(omitted)+" automatic registrations are hidden; --include-automatic lists them")
	}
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
	scope, err := s.resolveScope(ctx, typed, nil)
	if err != nil {
		return err
	}

	at := scope.at
	if at.storage != nil {
		ids := []apiv1.StorageID{at.storage.ID}
		filter.StorageIds = &ids
		filter.UnderPath = &scope.path
		target := s.addressed(ctx, *at.storage, scope.path)
		s.target = &target
		s.traceTarget(typed.word, s.target.address())
		return nil
	}

	machine := apiv1.MachineScope{ID: at.machine.ID}
	if scope.path != "" {
		machine.Path = &scope.path
	}
	filter.Machine = &machine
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

// facetRow is one typed value bucket of a faceted attribute key.
type facetRow struct {
	key    string
	bucket apiv1.PathFacetBucket
}

// writeFacets prints the typed value buckets of each requested attribute facet
// in request order, in table, wide or TSV format, with a truncation note when
// any facet key has more distinct buckets than shown. total is how many paths
// match: with some and no bucket, noteUncarriedFacets says why nothing is
// printed.
func (s *session) writeFacets(writer io.Writer, facets []apiv1.PathAttributeFacet, total int64) error {
	var rows []facetRow
	for _, facet := range facets {
		for _, bucket := range facet.Buckets {
			rows = append(rows, facetRow{key: facet.Key, bucket: bucket})
		}
	}

	columns := []column[facetRow]{
		valueColumn("KEY", "key", func(r facetRow) any { return r.key }),
		{
			header:   "TYPE",
			tsvNames: []string{"type"},
			show:     tsvOnly,
			tsv:      func(r facetRow) []string { return []string{facetValueType(r.bucket.Value)} },
		},
		{
			header:   "VALUE",
			tsvNames: []string{"value"},
			text:     func(r facetRow) string { return facetValueText(r.bucket.Value) },
			tsv:      func(r facetRow) []string { return []string{tsvValue(r.bucket.Value)} },
		},
		{
			header:   "PATHS",
			tsvNames: []string{"path_count"},
			text:     func(r facetRow) string { return costGroupedDigits(r.bucket.PathCount) },
			tsv:      func(r facetRow) []string { return []string{tsvValue(r.bucket.PathCount)} },
		},
	}
	if len(rows) == 0 {
		if total > 0 && s.app.format != formatTSV {
			return nil
		}
		return writeNoRow(s, writer, columns)
	}
	if err := writeList(writer, s.app.format, s.app.listOptions(), columns, rows); err != nil {
		return err
	}
	for _, facet := range facets {
		if facet.Truncated {
			sentence := fmt.Sprintf("%s values of %s shown; more exist", costGroupedDigits(int64(len(facet.Buckets))), facet.Key)
			if len(facet.Buckets) < storage.MaxFacetLimit {
				sentence += fmt.Sprintf("; --facet-limit up to %d for more", storage.MaxFacetLimit)
			}
			writeMessage(s.command.ErrOrStderr(), "note", sentence, nil)
		}
	}
	return nil
}

// noteUncarriedFacets says, for each key of --facet that no matching path has
// as an attribute, that none does, and that it is a tag key where a matching
// path has it as a tag. Omitted for JSON and TSV formats.
func (s *session) noteUncarriedFacets(ctx context.Context, filter *apiv1.PathFilter, facets []apiv1.PathAttributeFacet) {
	if s.app.format == formatJSON || s.app.format == formatTSV {
		return
	}
	for _, facet := range facets {
		if len(facet.Buckets) > 0 {
			continue
		}
		sentence := fmt.Sprintf(`no matching path has the attribute "%s"`, facet.Key)
		if s.isTagKey(ctx, filter, facet.Key) {
			s.app.note(s.command, sentence+", which is a tag key", step{"to count its values", s.groupByCommand(facet.Key)})
			continue
		}
		s.app.note(s.command, sentence)
	}
}

// searchTerm is a word of a search as a query a user types: as it is where it
// is plain, since PowerShell can be given no double quote, and quoted where it
// is not.
func searchTerm(word string) string {
	if plainTerm.MatchString(word) && !slices.Contains([]string{"and", "or", "not", "in"}, strings.ToLower(word)) {
		return word
	}
	return pathquery.QuoteValue(word)
}

var plainTerm = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// groupByCommand is the find that totals the values of the tag key over the
// paths this find or search matches: with its TARGET and each flag that says
// which paths match, and the words of a search as a query.
func (s *session) groupByCommand(key string) string {
	flags := s.command.Flags()
	target := flags.Arg(0)
	var words, values []string
	add := func(name, value string) {
		values = append(values, value)
		if strings.HasPrefix(value, "-") {
			words = append(words, "--"+name+"="+value)
			return
		}
		words = append(words, "--"+name, value)
	}
	query, _ := flags.GetString("query")
	if s.command.Name() == "search" {
		target, _ = flags.GetString("in")
		terms := make([]string, flags.NArg())
		for i, word := range flags.Args() {
			terms[i] = searchTerm(word)
		}
		query = pathquery.And(strings.Join(terms, " "), query)
	}
	flags.Visit(func(flag *pflag.Flag) {
		switch flag.Name {
		case "tag", "direct-tag", "missing-tag", "refresh-status", "min-size", "max-size", "min-file-size", "max-file-size",
			"registered-since", "registered-before", "refreshed-since", "refreshed-before", "modified-since", "modified-before":
			for _, value := range flagValues(flag) {
				add(flag.Name, value)
			}
		case "include-varve", "include-automatic":
			if flag.Value.String() == "true" {
				words = append(words, "--"+flag.Name)
			}
		}
	})
	if query != "" {
		add("query", query)
	}
	add("group-by", key)
	if _, kept := redacted(target); kept != len(target) || slices.ContainsFunc(values, hidesValue) || termsShown(query) != query {
		return withheld
	}
	if target == "" {
		return s.app.commandLine(programName+" find", words...)
	}
	return s.app.targetLine(programName+" find", target, words...)
}

// hidesValue reports whether displayOperand hides a part of a flag's value, or of
// what follows the = of a KEY=VALUE.
func hidesValue(value string) bool {
	if _, after, found := strings.Cut(value, "="); found {
		value = after
	}

	return displayOperand(value) != value
}

// isTagKey reports whether a path that filter matches has the tag key, and
// false where the record cannot say.
func (s *session) isTagKey(ctx context.Context, filter *apiv1.PathFilter, key string) bool {
	include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeGroups}
	answer, _, err := s.queryPaths(ctx, apiv1.PathQuery{Filter: filter, GroupBy: &[]string{key}, Include: &include})
	if err != nil {
		return false
	}
	return slices.ContainsFunc(answer.Groups[key].Values, func(value apiv1.PathGroupValue) bool { return value.Value != nil })
}

// facetValueType is the TSV `type` column of a facet bucket: string, number
// or boolean.
func facetValueType(value any) string {
	switch value.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, json.Number, int, int64:
		return "number"
	default:
		return tsvNull
	}
}

// facetValueText writes a facet bucket value for table and wide output:
// string buckets are double-quoted so "137" and "true" stay distinct from
// numeric 137 and boolean true, while numbers and booleans render unquoted.
func facetValueText(value any) string {
	if s, ok := value.(string); ok {
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(s); err == nil {
			return strings.TrimSuffix(out.String(), "\n")
		}
		return strconv.Quote(s)
	}
	return attributeText(value)
}

// noteTagAsAttributeHint emits a structured warning on stderr when a query
// matched 0 paths and filtered on a tag key that actually exists as an
// attribute key in the queried scope (for example, format -> @format).
// Omitted for JSON and TSV formats.
func (s *session) noteTagAsAttributeHint(ctx context.Context, filter *apiv1.PathFilter) {
	if s.app.format == formatJSON || s.app.format == formatTSV || filter == nil || filter.Query == nil {
		return
	}
	tagKeys := queryTagFilterKeys(*filter.Query, s.app.now())
	if len(tagKeys) == 0 {
		return
	}

	scopeFilter := *filter
	scopeFilter.Query = nil
	include := []apiv1.PathQueryInclude{apiv1.PathQueryIncludeAttributeKeys}
	probe, _, err := s.queryPaths(ctx, apiv1.PathQuery{
		Filter:  &scopeFilter,
		Include: &include,
	})
	if err != nil || probe == nil || probe.AttributeKeys == nil {
		return
	}

	attrKeys := make(map[string]bool, len(*probe.AttributeKeys))
	for _, summary := range *probe.AttributeKeys {
		if summary.PathCount > 0 {
			attrKeys[summary.Key] = true
		}
	}
	for _, key := range tagKeys {
		if attrKeys[key] {
			s.app.warn(s.command, fmt.Sprintf(`"%s" is an attribute key, not a tag; filter attributes with @%s`, key, key))
		}
	}
}

// queryTagFilterKeys returns the sorted unique tag keys referenced by a
// filter.query expression (effective, direct, or missing tags).
func queryTagFilterKeys(text string, now time.Time) []string {
	parsed, err := pathquery.Parse(text, now)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for key := range parsed.Tags {
		seen[key] = true
	}
	for key := range parsed.Direct {
		seen[key] = true
	}
	for _, key := range parsed.Missing {
		seen[key] = true
	}
	if parsed.Condition != nil {
		for _, key := range parsed.Condition.TagKeys() {
			seen[key] = true
		}
		for _, key := range parsed.Condition.DirectTagKeys() {
			seen[key] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(seen))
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
		listed, ok, err := s.inventoryCurrentThrough(ctx, *storage)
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

// noteGroupUnobserved writes the notes of the paths of a key's printed
// values that add no figure of their own, counted in PATHS: those never
// refreshed (unobserved_count), not in FILES or SIZE; those of a Bucket
// with no stored totals whose files no path adds (without_stored_totals_count); and
// those whose files the registered path above them adds
// (totals_in_ancestor_count). The last two say an inventory analysis stores
// figures (figuresSource). The notes give no step: the answer alone does
// not say which command would give such a path figures.
func (s *session) noteGroupUnobserved(key string, group apiv1.PathGroup) {
	var unobserved, uncounted, above int64
	for _, value := range group.Values {
		unobserved += value.UnobservedCount
		uncounted += value.WithoutStoredTotalsCount
		above += value.TotalsInAncestorCount
	}
	if s.app.format == formatTSV || s.app.format == formatJSON {
		return
	}

	if unobserved > 0 {
		sentence := key + ": 1 path was never refreshed and is not in FILES or SIZE"
		if unobserved > 1 {
			sentence = key + ": " + costGroupedDigits(unobserved) + " paths were never refreshed and are not in FILES or SIZE"
		}
		if listedNothing(group) {
			sentence = key + ": 1 path was registered after the inventory in use, which lists nothing there, and is not in FILES or SIZE"
			if unobserved > 1 {
				sentence = key + ": " + costGroupedDigits(unobserved) + " paths were registered after the inventory in use, which lists nothing there, and are not in FILES or SIZE"
			}
		}
		s.app.note(s.command, sentence)
	}
	if uncounted > 0 {
		sentence := key + ": 1 path has no stored totals yet and is not in FILES or SIZE"
		if uncounted > 1 {
			sentence = key + ": " + costGroupedDigits(uncounted) + " paths have no stored totals yet and are not in FILES or SIZE"
		}
		s.app.note(s.command, sentence+figuresSource)
	}
	if above > 0 {
		sentence := key + ": 1 path has no stored totals of its own yet; its files are in FILES and SIZE under the registered path above it"
		if above > 1 {
			sentence = key + ": " + costGroupedDigits(above) + " paths have no stored totals of their own yet; their files are in FILES and SIZE under the registered paths above them"
		}
		s.app.note(s.command, sentence+figuresSource)
	}
}

// figuresSource ends the notes of paths with no figures of their own: it
// says where figures come from and names no storage, as the answer alone
// does not say which Bucket a count would take.
const figuresSource = "; an inventory analysis stores them (varve inventory analyze --help)"

// listedNothing reports whether every storage of group is a Bucket on the
// partition rule. A path of such a Bucket counted in unobserved_count was
// registered after the inventory in use, which lists nothing there.
func listedNothing(group apiv1.PathGroup) bool {
	return group.Basis == apiv1.PathGroupBasisPartition && !slices.ContainsFunc(group.Storages, func(storage apiv1.PathGroupStorage) bool {
		return !strings.HasPrefix(string(storage.StorageID), string(extid.Bucket)+"_")
	})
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
	oldest, several := shownPricing(rows, groups)
	if !oldest.IsZero() {
		s.noteCosts(estimateNote(oldest, several), marks, assumedGroupedNote)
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
// a row's amount, and whether those tables are of several days. A key's
// storages are those of all its values, shown or not: a key that has a row
// with an amount gives the tables of all its storages.
func shownPricing(rows []groupRow, groups map[string]apiv1.PathGroup) (oldest time.Time, several bool) {
	for key, group := range groups {
		if !slices.ContainsFunc(rows, func(row groupRow) bool { return row.key == key && hasAmount(row.value.EstimatedStorageCost) }) {
			continue
		}

		for _, storage := range group.Storages {
			if storage.Pricing == nil {
				continue
			}
			date := storage.Pricing.RatesAsOf.Time
			several = several || (!oldest.IsZero() && !date.Equal(oldest))
			if oldest.IsZero() || date.Before(oldest) {
				oldest = date
			}
		}
	}

	return oldest, several
}

// wide marks a column as one of wide and tsv alone.
func wide[T any](c column[T]) column[T] {
	c.show = wideOnly
	return c
}
