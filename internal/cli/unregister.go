// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

func (a *app) newUnregister() *cobra.Command {
	var force bool
	command := &cobra.Command{
		Use:   "unregister TARGET",
		Short: "Take a path out of the record",
		Args:  operands([]string{"TARGET"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)
	command.Flags().BoolVar(&force, "force", false, "Unregister it although it has a description, tags or attributes")

	command.RunE = func(command *cobra.Command, args []string) error {
		typed, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, readLimit, func(ctx context.Context, s *session) error {
			at, err := s.resolve(ctx, typed)
			if err != nil {
				return err
			}

			params := &apiv1.UnregisterPathParams{Path: at.path}
			if force {
				params.Force = &force
			}
			response, err := s.client.UnregisterPathWithResponse(ctx, string(at.storage.ID), params)
			if folder, ok := unregisteredFolder(at, err); ok {
				params.Path = folder.path
				if again, folderErr := s.client.UnregisterPathWithResponse(ctx, string(folder.storage.ID), params); folderErr == nil {
					at, response, err = s.useFolder(folder), again, nil
				}
			}
			if err != nil {
				return err
			}
			if response.JSON200 == nil {
				return unexpected(response.Status())
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}

			return writeUnregistered(command.OutOrStdout(), printableTarget(at.at(response.JSON200.Path)), *response.JSON200)
		})
	}

	return command
}

// writeUnregistered writes "Unregistered " and shown, the removed path's
// address as text prints it and then what went with it,
// each line indented by two spaces and left out when there is none.
func writeUnregistered(writer io.Writer, shown string, removed apiv1.Path) error {
	lines := []string{"Unregistered " + shown}
	if removed.Description != nil {
		lines = append(lines, "  Description: "+printable(*removed.Description))
	}
	if len(removed.Tags) > 0 {
		lines = append(lines, "  Tags: "+printable(tagPairs(removed.Tags)))
	}
	if len(removed.Attributes) > 0 {
		pairs := make([]string, 0, len(removed.Attributes))
		for _, key := range slices.Sorted(maps.Keys(removed.Attributes)) {
			pairs = append(pairs, key+"="+attributeText(removed.Attributes[key]))
		}
		lines = append(lines, "  Attributes: "+printable(strings.Join(pairs, " ")))
	}

	_, err := fmt.Fprintln(writer, strings.Join(lines, "\n"))
	return err
}
