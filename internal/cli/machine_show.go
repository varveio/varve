// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

func (a *app) newMachineShow() *cobra.Command {
	command := &cobra.Command{
		Use:   "show [MACHINE]",
		Short: "Show a machine",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		machine, err := machineOperand(a.host, args)
		if err != nil {
			return err
		}

		return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
			body, shown, err := showMachine(ctx, s, machine)
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), machineColumns, *shown)
			}
			return writeFields(command.OutOrStdout(), machineFields(*shown))
		})
	}

	return command
}

// showMachine returns the machine named, or the one a MACHINE left out stands
// for, and its body. A machine the record does not have is MACHINE_NOT_FOUND.
func showMachine(ctx context.Context, s *session, machine string) ([]byte, *apiv1.Machine, error) {
	if machine != ownMachine {
		return s.machineAnswer(ctx, machine)
	}
	implicit, err := s.implicitMachine(ctx)
	switch {
	case err != nil:
		return nil, nil, err
	case implicit.machine == nil:
		return nil, nil, implicit.missing(s.app.host)
	case implicit.here != nil:
		return s.machineAnswer(ctx, string(implicit.machine.ID))
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(s.recordBody, &members); err != nil {
		return nil, nil, fmt.Errorf("the server's answer is not JSON: %w", err)
	}
	return members["own_machine"], implicit.machine, nil
}

// noOwnMachine is the failure of asking for the record's own machine when
// it has none. describe words it, by its null details.machine.
func noOwnMachine() error {
	return apierr.New(apierr.CodeMachineNotFound, "this record has no machine yet", map[string]any{"machine": nil})
}

// machineFields are the lines of machine show.
func machineFields(machine apiv1.Machine) []field {
	lines := []field{
		{"Slug", printable(machine.Slug)},
		{"ID", printable(machine.ID)},
	}
	if machine.Description != nil {
		lines = append(lines, field{"Description", printable(*machine.Description)})
	}
	lines = append(lines, tagFields(machine.Tags)...)

	return append(lines,
		field{"Filesystems", FormatCount(machine.FilesystemCount)},
		field{"Added", lineTime(machine.CreatedAt)},
		field{"Updated", lineTime(machine.UpdatedAt)},
	)
}
