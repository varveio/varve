// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/storage"
)

// thingLimit bounds one call of a command about a machine, a storage or a
// cloud account, with the reads that resolve its operand.
const thingLimit = 30 * time.Second

// addLimit bounds storage add, the short live reading of the folder it
// registers included.
const addLimit = time.Minute

// ownMachine names the record's own machine in a machine route, whether or
// not the record has one yet.
const ownMachine = "-"

// thingCommands are the command groups of machines, storage, cloud
// accounts and inventories.
func (a *app) thingCommands() []*cobra.Command {
	return []*cobra.Command{a.newMachineGroup(), a.newStorageGroup(), a.newProtocolGroup(), a.newCloudAccountGroup(), a.newInventoryGroup()}
}

// groupCommand is a command that only groups others: alone it prints its
// help, and an operand is a command that does not exist.
func groupCommand(use, short string, commands ...*cobra.Command) *cobra.Command {
	group := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  unknownCommandArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return command.Help()
		},
	}
	group.AddCommand(commands...)

	return group
}

func (a *app) newMachineGroup() *cobra.Command {
	return groupCommand("machine COMMAND", "Name this machine and see its disks",
		a.newMachineList(),
		a.newMachineShow(),
		a.newMachineAdd(),
		a.newMachineEdit(),
		a.newMachineMounts(),
		a.newMachineCheck(),
		a.newMachineRefresh(),
	)
}

// operandKind is what a STORAGE, MACHINE or CLOUD_ACCOUNT operand asks for,
// as a mistake names it.
type operandKind string

const (
	operandStorage      operandKind = "STORAGE"
	operandMachine      operandKind = "MACHINE"
	operandCloudAccount operandKind = "CLOUD_ACCOUNT"
)

// parseOperand reads a slug or an ID given as STORAGE, MACHINE or
// CLOUD_ACCOUNT. A STORAGE or MACHINE may end in one ":", as a root is
// printed; a "/", or a ":" anywhere else, is a mistake of the command line.
// So are "." and "..", which in a route would name another resource, and a
// typed ownMachine, which only a MACHINE left out stands for. A STORAGE may
// also be a machine's slug or ID, ":" and an absolute path, the address of
// a Filesystem's root, which it returns as it is (session.storageName).
func parseOperand(h host, kind operandKind, word string) (string, error) {
	shown := displayWord(word)
	if kind == operandStorage {
		shown = displayOperand(word)
		if err := h.grammar().refuseAddress(word, false); err != nil {
			return "", err
		}
	}

	if head, rest, ok := strings.Cut(word, ":"); ok && kind == operandStorage && machinePathShape(rest) && !strings.HasPrefix(rest, "//") && (storage.ValidSlug(head) || idShape.MatchString(head)) {
		return word, nil
	}

	name := word
	if kind != operandCloudAccount {
		name = strings.TrimSuffix(word, ":")
	}

	switch {
	case name == "", name == ".", name == "..", strings.ContainsAny(name, "/:"), kind == operandMachine && name == ownMachine:
		return "", mistakef("%q is not a %s", shown, kind)
	}

	return name, nil
}

// machineOperand is the optional MACHINE operand, ownMachine when it is
// left out.
func machineOperand(h host, args []string) (string, error) {
	if len(args) == 0 {
		return ownMachine, nil
	}

	return parseOperand(h, operandMachine, args[0])
}

// typedFlags reports, for a flag of flags, whether it was given something
// to send: typed, and for a switch not turned off, since --NAME=false sends
// what leaving the switch out sends.
func typedFlags(flags *pflag.FlagSet) func(name string) bool {
	return func(name string) bool {
		if !flags.Changed(name) {
			return false
		}
		on, err := flags.GetBool(name)
		return err != nil || on
	}
}

// answered returns a 2xx body the client decoded, or the failure of an
// answer the command does not know.
func answered[T any](body *T, status string) (*T, error) {
	if body == nil {
		return nil, unexpected(status)
	}

	return body, nil
}
