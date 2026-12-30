// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

func (a *app) newProtocolGroup() *cobra.Command {
	return groupCommand("protocol COMMAND", "See what kinds of storage are added by address",
		a.newProtocolList(),
	)
}

// protocolColumns are the columns of protocol list. ADDRESS, ALIASES and OPTIONS are
// the words to type to storage add, in every format of rows.
var protocolColumns = []column[apiv1.Protocol]{
	valueColumn("NAME", "name", func(v apiv1.Protocol) any { return v.Name }),
	valueColumn("KIND", "kind", func(v apiv1.Protocol) any { return v.Kind }),
	valueColumn("ADDRESS", "address", func(v apiv1.Protocol) any { return protocolAddress(v) }),
	valueColumn("ALIASES", "aliases", func(v apiv1.Protocol) any { return protocolAliases(v) }),
	valueColumn("LABEL", "label", func(v apiv1.Protocol) any { return v.Label }),
	valueColumn("OPTIONS", "options", func(v apiv1.Protocol) any { return protocolFlags(v) }),
}

// protocolAddress is the form of a protocol's addresses, as
// az://ACCOUNT/CONTAINER.
func protocolAddress(protocol apiv1.Protocol) string {
	parts := make([]string, len(protocol.Address))
	for i, part := range protocol.Address {
		parts[i] = strings.ToUpper(part.Name)
	}
	return protocol.Scheme + "://" + strings.Join(parts, "/")
}

// protocolAliases are the short addresses of a protocol, each the scheme of
// one service, as t3://.
func protocolAliases(protocol apiv1.Protocol) string {
	aliases := make([]string, len(protocol.Aliases))
	for i, alias := range protocol.Aliases {
		aliases[i] = alias.Scheme + "://"
	}
	return strings.Join(aliases, " ")
}

// protocolFlags are the flags of storage add that give a protocol's options.
func protocolFlags(protocol apiv1.Protocol) string {
	flags := make([]string, len(protocol.Options))
	for i, option := range protocol.Options {
		flags[i] = "--" + storage.OptionFlagOf(protocol.Name, option.Name)
	}
	return strings.Join(flags, " ")
}

func (a *app) newProtocolList() *cobra.Command {
	command := &cobra.Command{
		Use:   "list",
		Short: "List the kinds of storage that are added by address",
		Args:  operands(nil, 0, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)

	command.RunE = func(command *cobra.Command, _ []string) error {
		return a.run(command, readRecord, thingLimit, func(ctx context.Context, s *session) error {
			response, err := s.client.ListProtocolsWithResponse(ctx)
			if err != nil {
				return err
			}
			list, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}
			return writeList(command.OutOrStdout(), a.format, a.listOptions(), protocolColumns, list.Items)
		})
	}

	return command
}
