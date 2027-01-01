// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

func (a *app) newRelink() *cobra.Command {
	command := &cobra.Command{
		Use:   "relink SRC DST",
		Short: "Point a registered path, and those under it, at where its data moved",
		Args:  operands([]string{"SRC", "DST"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := a.grammar().refuseTargetAddress(args[1]); err != nil {
			return err
		}

		typedSource, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}
		typedDestination, err := a.readWriteTarget(args[1])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, readLimit, func(ctx context.Context, s *session) error {
			source, err := s.resolve(ctx, typedSource)
			if err != nil {
				return err
			}
			destination, err := s.resolve(ctx, typedDestination)
			if err != nil {
				return err
			}
			// A failure names its paths in SRC's storage.
			s.target = &source
			if source.storage.ID != destination.storage.ID {
				return mistake("SRC and DST are in different storages: relink keeps a path in its storage")
			}

			params := &apiv1.RelinkPathParams{Path: source.path}
			response, err := s.client.RelinkPathWithResponse(ctx, string(source.storage.ID), params, apiv1.RelinkRequest{ToPath: destination.path})
			if err != nil {
				return err
			}
			if response.JSON200 == nil {
				return unexpected(response.Status())
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}

			return a.writeRelinked(command.OutOrStdout(), source, *response.JSON200)
		})
	}

	return command
}

// writeRelinked writes one line for each path moved, in the answer's
// order as "Relinked slug:from_path to slug:path".
func (a *app) writeRelinked(writer io.Writer, at resolved, result apiv1.RelinkResult) error {
	for _, moved := range result.Paths {
		from := at.at(moved.FromPath)
		to := at.at(moved.Registration.Path)
		if _, err := fmt.Fprintf(writer, "Relinked %s to %s\n", printableTarget(from), printableTarget(to)); err != nil {
			return err
		}
	}

	return nil
}
