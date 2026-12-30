// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

func (a *app) newMachineAdd() *cobra.Command {
	var (
		description string
		tags        []string
	)
	command := &cobra.Command{
		Use:   "add SLUG",
		Short: "Add a machine whose disks the server does not reach",
		Args:  operands([]string{"SLUG"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	stringFlag(command, &description, "description", "d", "TEXT", "Set the description")
	arrayFlag(command, &tags, "tag", "t", formKeyValue, "Set a tag")

	command.RunE = func(command *cobra.Command, args []string) error {
		set, err := newTags(tags)
		if err != nil {
			return err
		}
		body := apiv1.CreateMachineRequest{Slug: args[0], Tags: set}
		if command.Flags().Changed("description") {
			body.Description = &description
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			response, err := s.client.AddMachineWithResponse(ctx, body)
			if err != nil {
				return err
			}
			result := response.JSON201
			if result == nil {
				result = response.JSON200
			}
			if result, err = answered(result, response.Status()); err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), machineColumns, result.Machine)
			}

			line := "Added machine " + printable(result.Machine.Slug)
			if !result.Created {
				line = "Machine " + printable(result.Machine.Slug) + " is already added"
			}
			writer := command.OutOrStdout()
			if _, err := fmt.Fprintln(writer, line); err != nil {
				return err
			}

			return writeFields(writer, machineFields(result.Machine))
		})
	}

	return command
}
