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

func (a *app) newMachineCheck() *cobra.Command {
	command := &cobra.Command{
		Use:   "check [MACHINE]",
		Short: "Report which of this machine's disks are not where they are recorded",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)

	command.RunE = func(command *cobra.Command, args []string) error {
		machine, err := machineOperand(a.host, args)
		if err != nil {
			return err
		}

		return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
			if machine == ownMachine {
				_, own, err := showMachine(ctx, s, ownMachine)
				if err != nil {
					return err
				}
				machine = own.ID
			}

			response, err := s.client.CheckMachineFilesystemMarkersWithResponse(ctx, machine)
			if err != nil {
				return err
			}
			check, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}

			if a.format == formatJSON {
				err = writeJSON(command.OutOrStdout(), response.Body)
			} else {
				err = writeCheck(ctx, s, command.OutOrStdout(), *check)
			}
			if err == nil && len(check.Unreachable) > 0 {
				return errReported
			}
			return err
		})
	}

	return command
}

// writeCheck writes a line for each Filesystem that is not in place and
// for each that was not checked, or one line saying every one is in place.
func writeCheck(ctx context.Context, s *session, writer io.Writer, check apiv1.FilesystemMarkerCheck) error {
	if len(check.Unreachable) == 0 && len(check.Unchecked) == 0 {
		_, err := fmt.Fprintln(writer, "Every Filesystem that requires its marker is in place.")
		return err
	}

	var unreachable, unchecked [][]string
	for _, filesystem := range check.Unreachable {
		unreachable = append(unreachable, []string{
			printable(s.storageLabel(ctx, filesystem.StorageID)),
			printable(filesystem.Path),
			unreachableWords(filesystem.Reason),
		})
	}
	for _, filesystem := range check.Unchecked {
		unchecked = append(unchecked, []string{
			printable(s.storageLabel(ctx, filesystem.StorageID)),
			printable(filesystem.Path),
			"not checked",
			printable(string(filesystem.Kind)),
		})
	}
	if err := writeAligned(writer, unreachable); err != nil {
		return err
	}
	return writeAligned(writer, unchecked)
}

// unreachableWords says why a Filesystem is not in place, as the sentence
// of STORAGE_UNREACHABLE does. A reason this build does not know is
// printed as the server gave it.
func unreachableWords(reason apiv1.UnreachableReason) string {
	switch reason {
	case apiv1.UnreachableReasonNotAMount:
		return "nothing is mounted at its path"
	case apiv1.UnreachableReasonMarkerMissing:
		return "its disk has no marker"
	case apiv1.UnreachableReasonMarkerMismatch:
		return "its disk has another Filesystem's marker"
	case apiv1.UnreachableReasonMarkerUnreadable:
		return "its marker cannot be read"
	default:
		return printable(string(reason))
	}
}
