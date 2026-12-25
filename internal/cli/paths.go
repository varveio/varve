// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

// pathsFlags are the controls of paths.
type pathsFlags struct {
	nearest          bool
	includeAutomatic bool
	sort             string
	reverse          bool
	fields           fieldFlags
	paging           pageFlags
}

var pathsRules = rules{
	excludes: [][2]string{{"limit", "all"}},
}

func (a *app) newPaths() *cobra.Command {
	var flags pathsFlags
	command := &cobra.Command{
		Use:   "paths [TARGET]",
		Short: "List the registered paths at or under TARGET",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	command.Flags().BoolVar(&flags.nearest, "nearest", false, "Only the first registered path on each branch below TARGET")
	command.Flags().BoolVar(&flags.includeAutomatic, "include-automatic", false, "Also the folders an inventory analysis registered automatically")
	wordFlag(command, &flags.sort, "sort", "FIELD", []string{"path", "registered", "refreshed", "size", "on_disk", "file_size", "files", "modified", "kind", "tags"}, "Order by: path, registered, refreshed, size, on_disk, file_size, files, modified, kind or tags; kind and tags with --nearest")
	command.Flags().BoolVar(&flags.reverse, "reverse", false, "The other way round")
	flags.fields.add(command)
	flags.paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := pathsRules.check(command); err != nil {
			return err
		}
		if (flags.sort == "kind" || flags.sort == "tags") && !flags.nearest {
			return mistakef("--sort %s needs --nearest", flags.sort)
		}
		catalog := &session{app: a}
		var columns []column[pathRow]
		if flags.nearest {
			columns = catalog.registeredPathColumns(command.Context(), listFigures{})
		} else {
			columns = append(catalog.registeredColumns(command.Context(), listFigures{}), subtreeLeftOutColumns()...)
		}
		projection, err := planFields(command, a.format, flags.fields, columns)
		if err != nil {
			return err
		}

		word := "."
		if len(args) == 1 {
			word = args[0]
		}
		typed, err := a.readTarget(word)
		if err != nil {
			return err
		}

		if !flags.nearest {
			query := (&findFlags{reverse: flags.reverse, includeAutomatic: flags.includeAutomatic, paging: flags.paging}).query(a.now())
			if flags.sort != "" {
				query.Sort = &flags.sort
			}
			return a.queryPaths(command, &typed, query, flags.paging.all, queryView{projection: projection, folder: true})
		}
		return a.run(command, readRecord, pagesLimit(flags.paging.all, readLimit), func(ctx context.Context, s *session) error {
			at, err := s.resolve(ctx, typed)
			if err != nil {
				return err
			}
			return s.listNearest(ctx, at, typed, flags, projection)
		})
	}

	return command
}

// listNearest is paths --nearest: the first registered path on each
// branch below the folder, the root's path "" included.
func (s *session) listNearest(ctx context.Context, at resolved, typed typedTarget, flags pathsFlags, projection lsProjection) error {
	paging := flags.paging
	nearest := true
	path := at.path
	params := apiv1.ListPathsParams{UnderPath: &path, NearestDescendants: &nearest, Limit: paging.limitValue()}
	if flags.includeAutomatic {
		params.IncludeAutomatic = &flags.includeAutomatic
	}
	if flags.sort != "" {
		params.Sort = new(apiv1.PathListSort(flags.sort))
	}
	if flags.reverse {
		direction := apiv1.DirectionDesc
		params.Direction = &direction
	}

	list := storageFigures(string(at.storage.ID))
	columns := s.registeredPathColumns(ctx, list)
	target := s.rowTarget(ctx)
	columns = append(columns, typeAsColumn(s.app.host, target))
	columns = projectLsColumns(columns, projection)
	stream := newRowStream(s.app, s.command, paging.all, columns)
	defer stream.end()
	if paging.all {
		shown := printableTarget(at.address())
		stream.progress.start(shown, false)
	}

	var rows []pathRow
	result, err := readEachPage(paging.all, func(cursor *string) ([]byte, error) {
		params.Cursor = cursor
		response, err := s.client.ListPathsWithResponse(ctx, string(at.storage.ID), &params)
		if err != nil {
			return nil, err
		}
		if response.JSON200 == nil {
			return nil, unexpected(response.Status())
		}
		return response.Body, nil
	}, func(items []apiv1.Path, answered pageInfo) error {
		pageRows := make([]pathRow, len(items))
		for i, path := range items {
			pageRows[i] = rowOfPath(path)
		}
		rows = append(rows, pageRows...)
		return stream.page(pageRows, answered)
	})
	if err != nil {
		return err
	}

	if err := stream.print(pages[pathRow]{
		items: rows,
		last:  page[pathRow]{NextCursor: result.last.NextCursor, Total: result.last.Total},
		body:  result.body,
	}); err != nil {
		return err
	}
	s.notePathRows(list, columns, rows)

	if len(rows) == 0 && s.app.format != formatJSON && s.app.format != formatTSV {
		s.noteNoneUnder(ctx, typed, &at, "no registered paths under ")
	}
	noteUntyped(s.app, s.command, rows, target)

	return nil
}

// notePathsUnreadEntries reports the largest counted shortfall of the
// displayed observations, whatever their order; of equal counts, one not
// said to be of an inventory. Observations can overlap, so their counts
// cannot be added.
func (s *session) notePathsUnreadEntries(rows []pathRow) {
	var count int64
	found, inInventory := false, false
	for _, row := range rows {
		observation := row.observation
		if observation == nil || observation.Coverage != apiv1.CoverageTruncated || observation.UnreadEntriesOnly == nil {
			continue
		}
		unread := *observation.UnreadEntriesOnly
		ofInventory := observation.Source == apiv1.SourceInventory && row.path != ""
		if !found || unread > count || unread == count && !ofInventory {
			count, inInventory, found = unread, ofInventory, true
		}
	}
	if found {
		s.app.noteUnreadEntries(s.command, count, inInventory)
	}
}

// noteNoneUnder is the note of paths for a folder with nothing registered
// at or under it, or with --nearest under it, lead its first words: it
// names a typed URI as displayWord prints it, and gives no command when
// that hides part of it. A machine's path that queryPaths was asked for
// unplaced is placed for the note's steps; where it cannot be, the note
// names the word and has none.
func (s *session) noteNoneUnder(ctx context.Context, typed typedTarget, at *resolved, lead string) {
	shown, kept := redacted(typed.word)
	if kept < len(typed.word) {
		s.app.note(s.command, lead+shown)
		return
	}
	if at == nil {
		placed, err := s.resolve(ctx, typed)
		if err != nil {
			s.app.note(s.command, lead+shown)
			return
		}
		at = &placed
	}

	register := step{"to register it", s.app.commandLine(programName+" register", at.address())}
	s.app.note(s.command, lead+printableTarget(at.address()), s.folderNoteSteps(ctx, *at, register)...)
}
