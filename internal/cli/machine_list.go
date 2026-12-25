// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

// machineColumns are the columns of machine list.
var machineColumns = []column[apiv1.Machine]{
	textColumn("SLUG", "slug", everywhere,
		func(m apiv1.Machine) string { return m.Slug },
		func(m apiv1.Machine) any { return m.Slug }),
	textColumn("FILESYSTEMS", "filesystem_count", everywhere,
		func(m apiv1.Machine) string { return fmt.Sprint(m.FilesystemCount) },
		func(m apiv1.Machine) any { return m.FilesystemCount }),
	textColumn("DESCRIPTION", "description", everywhere,
		func(m apiv1.Machine) string { return cellText(m.Description) },
		func(m apiv1.Machine) any { return m.Description }),
	textColumn("ID", "id", wideOnly,
		func(m apiv1.Machine) string { return m.ID },
		func(m apiv1.Machine) any { return m.ID }),
	textColumn("TAGS", "tags", wideOnly,
		func(m apiv1.Machine) string { return tagCell(m.Tags) },
		func(m apiv1.Machine) any { return m.Tags }),
}

func (a *app) newMachineList() *cobra.Command {
	var paging pageFlags
	command := &cobra.Command{
		Use:   "list",
		Short: "List the machines of the record",
		Args:  operands(nil, 0, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (rules{excludes: [][2]string{{"limit", "all"}}}).check(command); err != nil {
			return err
		}
		params := apiv1.ListMachinesParams{Limit: paging.limitValue()}

		return a.run(command, readRecord, pagesLimit(paging.all, thingLimit), func(ctx context.Context, s *session) error {
			stream := newRowStream(a, command, paging.all, machineColumns)
			defer stream.end()

			result, err := readEachPage[apiv1.Machine](paging.all, func(cursor *string) ([]byte, error) {
				params.Cursor = cursor
				response, err := s.client.ListMachinesWithResponse(ctx, &params)
				if err != nil {
					return nil, err
				}
				if _, err := answered(response.JSON200, response.Status()); err != nil {
					return nil, err
				}
				return response.Body, nil
			}, stream.page)
			if err != nil {
				return err
			}
			if len(result.items) > 0 && (a.format == formatTable || a.format == formatWide) {
				if marks := s.machineMarks(ctx); marks.any() {
					stream.columns = slices.Clone(machineColumns)
					stream.columns[0].text = func(m apiv1.Machine) string {
						return marks.mark(m.Slug, string(m.ID))
					}
				}
			}
			if err := stream.print(result); err != nil {
				return err
			}
			if len(result.items) == 0 && result.last.NextCursor == nil {
				a.note(command, "no machines yet; the first Filesystem added creates this one",
					step{"to name it first", "varve machine edit --slug SLUG"})
			}
			return nil
		})
	}

	return command
}

// machineMarks are the IDs of the machines marked where a machine is printed,
// "" for none. here is the machine this command runs on, server the server's
// own. Without a server they are the same machine.
type machineMarks struct {
	here, server string
}

func (s *session) machineMarks(ctx context.Context) machineMarks {
	var marks machineMarks
	if record, err := s.getRecord(ctx); err == nil && record.OwnMachine != nil {
		marks.server = string(record.OwnMachine.ID)
	}
	if s.endpoint == "" {
		marks.here = marks.server
	}
	if named := s.namedHere(ctx); named.recorded() {
		marks.here = string(named.machine.ID)
	}
	return marks
}

// any reports whether a machine is marked.
func (m machineMarks) any() bool {
	return m.here != "" || m.server != ""
}

// mark is slug with the words that say whether id is this machine or the
// server's.
func (m machineMarks) mark(slug, id string) string {
	switch {
	case id == "":
		return slug
	case id == m.here:
		return slug + " (this machine)"
	case id == m.server:
		return slug + " (the server's machine)"
	default:
		return slug
	}
}
