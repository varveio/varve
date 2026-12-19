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
				if ownID := s.ownMachineID(ctx); ownID != "" {
					stream.columns = slices.Clone(machineColumns)
					stream.columns[0].text = func(m apiv1.Machine) string {
						return s.markOwnMachine(m.Slug, string(m.ID), ownID)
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

func (s *session) ownMachineID(ctx context.Context) string {
	if record, err := s.getRecord(ctx); err == nil && record.OwnMachine != nil {
		return string(record.OwnMachine.ID)
	}
	return ""
}

// markOwnMachine is slug with the words that say it is the record's own
// machine when id is ownID: this machine, or through a server the
// server's machine, which need not be the one the command runs on.
func (s *session) markOwnMachine(slug, id, ownID string) string {
	if ownID != "" && id == ownID {
		return slug + s.ownMachineWords()
	}
	return slug
}

// ownMachineWords are the words after the record's own machine's slug.
func (s *session) ownMachineWords() string {
	if s.endpoint != "" {
		return " (the server's machine)"
	}
	return " (this machine)"
}
