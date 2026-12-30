// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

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
			// Only a MACHINE left out reads VARVE_MACHINE.
			var implicit implicitMachine
			if machine == ownMachine {
				var err error
				if implicit, err = s.implicitMachine(ctx); err != nil {
					return err
				}
			}
			if named := implicit.here; named != nil {
				check, err := s.checkHere(ctx, named)
				if err != nil {
					return err
				}
				if a.format == formatJSON {
					body, err := json.Marshal(check)
					if err != nil {
						return err
					}
					err = writeJSON(command.OutOrStdout(), body)
				} else {
					if check.EligibleCount == 0 {
						a.note(command, "no Filesystem of "+printable(named.slug())+" requires its marker")
					}
					err = writeCheck(ctx, s, command.OutOrStdout(), check)
				}
				if err == nil && len(check.Unreachable) > 0 {
					return errReported
				}
				return err
			}
			if machine == ownMachine {
				if implicit.machine == nil {
					return implicit.missing(s.app.host)
				}
				machine = string(implicit.machine.ID)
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

// checkHere is the marker check of the machine VARVE_MACHINE names, made on
// this one: it opens the recorded place of each of its Filesystems that
// requires its marker, a network mount's too, as every read of the disk does.
func (s *session) checkHere(ctx context.Context, named *namedMachine) (apiv1.FilesystemMarkerCheck, error) {
	if !named.recorded() {
		return apiv1.FilesystemMarkerCheck{}, notRecordedYet(s.app.host, named)
	}
	filesystems, err := s.filesystemsOf(ctx, named.machine.ID)
	if err != nil {
		return apiv1.FilesystemMarkerCheck{}, err
	}
	check := apiv1.FilesystemMarkerCheck{
		MachineID:   named.machine.ID,
		Unchecked:   []apiv1.UncheckedFilesystem{},
		Unreachable: []apiv1.UnreachableFilesystem{},
	}
	for _, filesystem := range filesystems {
		if !filesystem.Filesystem.MarkerRequired {
			continue
		}
		check.EligibleCount++
		check.CheckedCount++
		_, refusal, err := s.clientDiskFor(ctx, filesystem)
		if err != nil {
			return apiv1.FilesystemMarkerCheck{}, err
		}
		if refusal == nil {
			continue
		}
		unreachable := apiv1.UnreachableFilesystem{StorageID: filesystem.ID, Path: filesystem.Filesystem.Path, Reason: refusal.reason}
		if refusal.reason == apiv1.UnreachableReasonMarkerMismatch {
			unreachable.MarkerID = &refusal.top.ID
		}
		check.Unreachable = append(check.Unreachable, unreachable)
	}
	slices.SortFunc(check.Unreachable, func(a, b apiv1.UnreachableFilesystem) int {
		return strings.Compare(a.StorageID, b.StorageID)
	})
	return check, nil
}
