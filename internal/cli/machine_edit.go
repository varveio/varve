// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

func (a *app) newMachineEdit() *cobra.Command {
	var (
		slug     string
		metadata editFlags
	)
	command := &cobra.Command{
		Use:   "edit [MACHINE]",
		Short: "Change a machine's slug, description and tags",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	stringFlag(command, &slug, "slug", "", "SLUG", "A new slug")
	metadata.addDescriptionAndTags(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		edit := rules{
			excludes:   [][2]string{{"description", "remove-description"}},
			needsOneOf: append([]string{"slug"}, metadataFlagNames...),
		}
		if err := edit.check(command); err != nil {
			return err
		}
		machine, err := machineOperand(a.host, args)
		if err != nil {
			return err
		}
		patch := apiv1.MachinePatch{}
		if command.Flags().Changed("slug") {
			patch.Slug = wire.Of(slug)
		}
		if patch.Description, patch.Tags, err = thingMetadataPatch(command, &metadata); err != nil {
			return err
		}

		return a.run(command, writeRecord, thingLimit, func(ctx context.Context, s *session) error {
			body, updated, err := updateMachine(ctx, s, machine, patch)
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), body)
			}
			if a.format == formatTSV {
				return writeOneTSV(a, command.OutOrStdout(), machineColumns, *updated)
			}
			writer := command.OutOrStdout()
			if err := writeUpdated(writer, string(updated.Slug)); err != nil {
				return err
			}

			return writeFields(writer, machineFields(*updated))
		})
	}

	return command
}

// updateMachine sends patch to the machine named, or without one to the
// record's own, which updateRecordMachine creates when there is none.
func updateMachine(ctx context.Context, s *session, machine string, patch apiv1.MachinePatch) ([]byte, *apiv1.Machine, error) {
	if machine == ownMachine {
		response, err := s.client.UpdateRecordMachineWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, patch)
		if err != nil {
			return nil, nil, err
		}
		updated, err := answered(response.JSON200, response.Status())
		return response.Body, updated, err
	}

	response, err := s.client.UpdateMachineWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, machine, patch)
	if err != nil {
		return nil, nil, err
	}
	updated, err := answered(response.JSON200, response.Status())
	return response.Body, updated, err
}

// writeUpdated writes the receipt of an edit: "Updated SLUG", with the slug
// the thing has afterwards.
func writeUpdated(writer io.Writer, slug string) error {
	_, err := fmt.Fprintf(writer, "Updated %s\n", printable(slug))
	return err
}

// metadataFlagNames are the flags addDescriptionAndTags adds.
var metadataFlagNames = []string{"description", "remove-description", "tag", "remove-tag"}

// thingMetadataPatch is the description and tags members the flags of
// addDescriptionAndTags send: a flag not given sends no member.
func thingMetadataPatch(command *cobra.Command, flags *editFlags) (wire.Field[string], wire.Field[map[string]*string], error) {
	if err := flags.checkSetAndRemoved(); err != nil {
		return wire.Field[string]{}, wire.Field[map[string]*string]{}, err
	}

	var description wire.Field[string]
	switch {
	case command.Flags().Changed("description"):
		description = wire.Of(flags.description)
	case flags.removeDescription:
		description = wire.Null[string]()
	}

	tags := flags.tagValues()
	if len(tags)+len(flags.removeTags) == 0 {
		return description, wire.Field[map[string]*string]{}, nil
	}
	for _, key := range flags.removeTags {
		tags[key] = nil
	}

	return description, wire.Of(tags), nil
}

// tagSet is --tag of a command that adds a thing, as the wire's tags.
func tagSet(pairs []string) *apiv1.Tags {
	if len(pairs) == 0 {
		return nil
	}

	tags := apiv1.Tags{}
	for _, pair := range pairs {
		key, value, _ := parseKeyValue(pair)
		tags[key] = value
	}
	return &tags
}
