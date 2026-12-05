// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"slices"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// editFlags are edit's flags: the setters register has, and a removal
// beside each.
type editFlags struct {
	metadataFlags
	removeDescription bool
	removeTags        []string
	removeAttributes  []string
}

func (a *app) newEdit() *cobra.Command {
	var flags editFlags
	command := &cobra.Command{
		Use:   "edit TARGET",
		Short: "Change a path's description, tags and attributes",
		Args:  operands([]string{"TARGET"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	flags.addDescriptionAndTags(command)
	flags.addPathSetters(command)
	arrayFlag(command, &flags.removeAttributes, "remove-attr", "", "KEY", "Remove an attribute")

	editRules := rules{
		excludes:   [][2]string{{"description", "remove-description"}},
		needsOneOf: []string{"description", "remove-description", "tag", "remove-tag", "attr", "attr-json", "remove-attr"},
	}

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := editRules.check(command); err != nil {
			return err
		}
		if err := flags.checkSetAndRemoved(); err != nil {
			return err
		}
		if err := flags.checkTagValues(); err != nil {
			return err
		}
		typed, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}

		patch := apiv1.PathPatch{}
		switch {
		case command.Flags().Changed("description"):
			patch.Description = wire.Of(flags.description)
		case flags.removeDescription:
			patch.Description = wire.Null[string]()
		}
		if tags := flags.tagValues(); len(tags)+len(flags.removeTags) > 0 {
			for _, key := range flags.removeTags {
				tags[key] = nil
			}
			patch.Tags = wire.Of(tags)
		}
		if attributes := flags.attributeValues(); len(attributes)+len(flags.removeAttributes) > 0 {
			for _, key := range flags.removeAttributes {
				attributes[key] = nil
			}
			patch.Attributes = wire.Of(attributes)
		}

		return a.updatePath(command, typed, patch, flags.noRefresh, flags.anonymous)
	}

	return command
}

// addDescriptionAndTags adds --description and --tag with their removals:
// the part of edit that an edit of a machine, a storage or a cloud account
// also takes, without the attributes and --no-refresh only a path has.
func (f *editFlags) addDescriptionAndTags(command *cobra.Command) {
	f.addDescriptionAndTag(command)
	command.Flags().BoolVar(&f.removeDescription, "remove-description", false, "Remove the description")
	arrayFlag(command, &f.removeTags, "remove-tag", "", "KEY", "Remove a tag")
}

// checkSetAndRemoved refuses one key set and removed in one call.
func (f *editFlags) checkSetAndRemoved() error {
	for _, tag := range f.tags {
		if key, _, _ := parseKeyValue(tag); slices.Contains(f.removeTags, key) {
			return mistake("--tag and --remove-tag cannot be used together")
		}
	}
	for _, attribute := range f.attributes {
		if key, _, _ := parseKeyValue(attribute); slices.Contains(f.removeAttributes, key) {
			return mistake("--attr and --remove-attr cannot be used together")
		}
	}
	for _, attribute := range f.attrJSON {
		if key, _, _ := parseKeyValue(attribute); slices.Contains(f.removeAttributes, key) {
			return mistake("--attr-json and --remove-attr cannot be used together")
		}
	}

	return nil
}

// updatePath sends one updatePath and prints what edit prints (cli.yaml,
// edit's `prints`). It is edit, tag with a TARGET, and untag.
func (a *app) updatePath(command *cobra.Command, typed typedTarget, patch apiv1.PathPatch, noRefresh, anonymous bool) error {
	return a.run(command, writeRecord, registerLimit, func(ctx context.Context, s *session) error {
		at, err := s.resolve(ctx, typed)
		if err != nil {
			return err
		}

		params := &apiv1.UpdatePathParams{Path: at.path}
		if anonymous {
			params.Anonymous = new(true)
		}
		if noRefresh {
			refresh := false
			params.Refresh = &refresh
		}
		response, err := s.client.UpdatePathWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, string(at.storage.ID), params, patch)
		if err != nil {
			return err
		}
		if response.JSON200 == nil {
			return unexpected(response.Status())
		}
		if a.format == formatJSON {
			return writeJSON(command.OutOrStdout(), response.Body)
		}

		if a.format == formatTSV {
			return s.writePathTSV(ctx, command.OutOrStdout(), response.JSON200.Registration)
		}

		return s.writeTagReceipt(ctx, at, *response.JSON200, patch.Tags.Value)
	})
}

func (a *app) newUntag() *cobra.Command {
	command := &cobra.Command{
		Use:   "untag TARGET KEY...",
		Short: "Remove tags from a path",
		Args:  operands([]string{"TARGET", "KEY"}, 0, true),
	}
	operationCommand(command)
	setSingleRecordTSV(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		typed, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}

		tags := map[string]*string{}
		for _, key := range args[1:] {
			tags[key] = nil
		}

		return a.updatePath(command, typed, apiv1.PathPatch{Tags: wire.Of(tags)}, false, false)
	}

	return command
}
