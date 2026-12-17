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

// newInventoryCount is inventory count over buildFigures: it counts a
// Bucket's inventory in use into the stored figures of its registered
// paths. The read has no time limit: a large Bucket takes minutes.
func (a *app) newInventoryCount() *cobra.Command {
	command := &cobra.Command{
		Use:   "count STORAGE",
		Short: "Count a Bucket's inventory into stored figures",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)

	command.RunE = func(command *cobra.Command, args []string) error {
		storage, err := parseOperand(operandStorage, args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			name, err := s.storageName(ctx, storage)
			if err != nil {
				return err
			}
			response, err := s.client.BuildFiguresWithResponse(ctx, name)
			if err != nil {
				return err
			}
			build, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			return writeFiguresBuild(command.OutOrStdout(), storage, *build)
		})
	}

	return command
}

// writeFiguresBuild writes what inventory count stored, the storage named
// as it was typed.
func writeFiguresBuild(writer io.Writer, storage string, build apiv1.FiguresBuild) error {
	_, err := fmt.Fprintf(writer, "Counted %s into %s of %s from %s in %.1f s\n",
		plural(build.ObjectCount, "object"), plural(build.PathCount, "registered path"), printable(storage), build.InventoryID, build.ElapsedSeconds)
	if err != nil {
		return err
	}

	size := "Bytes: " + formatBytes(build.TotalBytes)
	if build.UnsizedFiles > 0 {
		size += ", " + FormatCount(build.UnsizedFiles) + " without a length"
	}
	if _, err := fmt.Fprintln(writer, size); err != nil {
		return err
	}
	if build.Coverage == apiv1.CoverageTruncated {
		if _, err := fmt.Fprintln(writer, "Coverage: truncated"); err != nil {
			return err
		}
	}
	if build.CappedPathCount > 0 {
		_, err = fmt.Fprintf(writer, "Capped lists: %s\n", plural(build.CappedPathCount, "path"))
	}
	return err
}
