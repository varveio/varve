// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
)

// newMachineRefresh is machine refresh over refreshMachine: a listing of
// each Filesystem of the machine is started or joined, and the command
// waits for them all unless --no-wait is given.
func (a *app) newMachineRefresh() *cobra.Command {
	var noWait bool
	command := &cobra.Command{
		Use:   "refresh [MACHINE]",
		Short: "List every disk of this machine anew",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&noWait, "no-wait", false, "Do not wait for the listing; needs a server")

	command.RunE = func(command *cobra.Command, args []string) error {
		if noWait && a.endpointValue(command) == "" {
			return mistake("--no-wait needs a server (--endpoint)")
		}
		machine, err := machineOperand(a.host, args)
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			name := machine
			if machine == ownMachine {
				_, own, err := showMachine(ctx, s, ownMachine)
				if err != nil {
					return err
				}
				machine, name = own.ID, string(own.Slug)
			}

			response, err := s.client.RefreshMachineWithResponse(ctx, machine)
			if err != nil {
				return err
			}
			refreshed, err := answered(response.JSON202, response.Status())
			if err != nil {
				return err
			}

			if noWait {
				return s.writeMachineRefresh(ctx, command.OutOrStdout(), response.Body, *refreshed, name, false)
			}
			body, err := s.waitMachineRefresh(ctx, response.Body, refreshed)
			if err != nil {
				return err
			}
			return s.writeMachineRefresh(ctx, command.OutOrStdout(), body, *refreshed, name, true)
		})
	}

	return command
}

// waitMachineRefresh waits for the listing of each item that has one, and
// puts in the item the inventory as getInventory last gave it. It returns
// body, the answer as it came, with each such last answer in place of its
// item's inventory.
func (s *session) waitMachineRefresh(ctx context.Context, body []byte, refreshed *apiv1.MachineRefresh) ([]byte, error) {
	endedBodies := map[int]json.RawMessage{}
	for i, item := range refreshed.Items {
		if item.Inventory == nil {
			continue
		}
		ended, endedBody, err := s.waitListing(ctx, *item.Inventory, s.refreshedLabel(ctx, item))
		if err != nil {
			return nil, err
		}
		refreshed.Items[i].Inventory = &ended
		if endedBody != nil {
			endedBodies[i] = endedBody
		}
	}

	if len(endedBodies) == 0 {
		return body, nil
	}
	return withItemInventories(body, endedBodies)
}

// withItemInventories is body, a refreshMachine answer, with the inventory
// of the item at each index of inventories replaced by the raw value
// there; every other value is kept as it came.
func withItemInventories(body []byte, inventories map[int]json.RawMessage) ([]byte, error) {
	var answer struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("the server's answer is not a machine refresh: %w", err)
	}

	for i, inventory := range inventories {
		answer.Items[i]["inventory"] = inventory
	}
	items, err := json.Marshal(answer.Items)
	if err != nil {
		return nil, err
	}

	return withMembers(body, map[string]json.RawMessage{"items": items})
}

// writeMachineRefresh prints the settled answer in the selected format and
// reports unsuccessful listings before returning the command's exit error.
func (s *session) writeMachineRefresh(ctx context.Context, writer io.Writer, body []byte, refreshed apiv1.MachineRefresh, machine string, waited bool) error {
	if s.app.format == formatJSON {
		if err := writeJSON(writer, body); err != nil {
			return err
		}
		return machineRefreshEnd(refreshed, waited)
	}

	switch {
	case s.app.format == formatTSV:
		if err := s.writeMachineRefreshTSV(ctx, writer, refreshed.Items); err != nil {
			return err
		}
	case len(refreshed.Items) == 0:
		s.app.note(s.command, printable(machine)+" has no Filesystems")
	default:
		for _, item := range refreshed.Items {
			if _, err := fmt.Fprintln(writer, printable(s.refreshedLabel(ctx, item))+": "+s.machineRefreshLine(ctx, item)); err != nil {
				return err
			}
		}
	}

	for _, item := range refreshed.Items {
		if waited && item.Inventory != nil && !putInUse(*item.Inventory) {
			_ = s.reportListingEnd(ctx, *item.Inventory, s.refreshedLabel(ctx, item))
		}
	}

	return machineRefreshEnd(refreshed, waited)
}

func (s *session) writeMachineRefreshTSV(ctx context.Context, writer io.Writer, items []apiv1.MachineRefreshItem) error {
	inventories := make([]apiv1.Inventory, 0, len(items))
	for _, item := range items {
		if item.Inventory != nil {
			inventories = append(inventories, *item.Inventory)
			continue
		}
		if _, err := fmt.Fprintln(s.command.ErrOrStderr(), s.machineRefreshLine(ctx, item)); err != nil {
			return err
		}
	}

	return writeTSV(writer, s.app.listOptions(), inventoryColumns(ctx, s, listFigures{}), inventories)
}

// machineRefreshLine is what follows an item's slug: its inventory's line,
// or "error: " and the sentence of its error.
func (s *session) machineRefreshLine(ctx context.Context, item apiv1.MachineRefreshItem) string {
	if item.Inventory != nil {
		return inventoryLine(*item.Inventory)
	}
	if item.Error == nil {
		return "error"
	}

	failure := apierr.New(apierr.Code(item.Error.Code), item.Error.Message, item.Error.Details)
	return "error: " + printable(s.describe(ctx, failure).sentence)
}

// machineRefreshEnd is the exit of machine refresh: errReported (exit 1)
// when an item has an error, or, when the listings were waited for, one
// of them was not put in use.
func machineRefreshEnd(refreshed apiv1.MachineRefresh, waited bool) error {
	for _, item := range refreshed.Items {
		if item.Inventory == nil {
			return errReported
		}
		if waited && !putInUse(*item.Inventory) {
			return errReported
		}
	}

	return nil
}

// refreshedLabel uses the answer's storage ID for TSV progress and failure
// messages when no slug was given. Human-readable output can look up the root.
func (s *session) refreshedLabel(ctx context.Context, item apiv1.MachineRefreshItem) string {
	if item.Slug != nil {
		return *item.Slug
	}
	if s.app.format == formatTSV {
		return item.StorageID
	}

	return s.storageLabel(ctx, item.StorageID)
}
