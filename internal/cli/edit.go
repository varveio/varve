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
	addAttributes     []string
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
	flags.addAttributeEdits(command)

	editRules := rules{
		excludes:   [][2]string{{"description", "remove-description"}},
		needsOneOf: []string{"description", "remove-description", "tag", "remove-tag", "attr", "attr-json", "add-attr", "remove-attr"},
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
		patch.Attributes, patch.AddAttributes, patch.RemoveAttributeValues = flags.attributePatch()

		return a.updatePath(command, typed, patch, flags.metadataFlags)
	}

	return command
}

// addAttributeEdits adds --add-attr and --remove-attr for string-set and
// key-removal edits on paths and storage containers.
func (f *editFlags) addAttributeEdits(command *cobra.Command) {
	arrayFlag(command, &f.addAttributes, "add-attr", "", formKeyValue, "Add a string member to an attribute set (promotes a non-empty scalar string)")
	arrayFlag(command, &f.removeAttributes, "remove-attr", "", formKeyOptValue, "Remove an attribute key (KEY) or a member from a string-set attribute (KEY=VALUE)")
}

// addAttributeMutators adds --attr, --attr-json, --add-attr, and --remove-attr.
func (f *editFlags) addAttributeMutators(command *cobra.Command) {
	f.addAttributeSetters(command)
	f.addAttributeEdits(command)
}

// attributePatch turns the attribute flags into the wire patch fields.
func (f *editFlags) attributePatch() (wire.Field[map[string]any], *map[string][]string, *map[string][]string) {
	attributes := f.attributeValues()
	removeValues := map[string][]string{}
	for _, raw := range f.removeAttributes {
		key, value, hasValue, _ := parseKeyOptValue(raw)
		if !hasValue {
			attributes[key] = nil
			continue
		}
		removeValues[key] = append(removeValues[key], value)
	}
	addValues := map[string][]string{}
	for _, raw := range f.addAttributes {
		key, value, _ := parseKeyValue(raw)
		addValues[key] = append(addValues[key], value)
	}

	var attrsField wire.Field[map[string]any]
	if len(attributes) > 0 {
		attrsField = wire.Of(attributes)
	}
	var addField, removeField *map[string][]string
	if len(addValues) > 0 {
		addField = &addValues
	}
	if len(removeValues) > 0 {
		removeField = &removeValues
	}
	return attrsField, addField, removeField
}

// addDescriptionAndTags adds --description and --tag with their removals:
// the part of edit that an edit of a machine, a storage or a cloud account
// also takes, without the attributes and --no-refresh only a path has.
func (f *editFlags) addDescriptionAndTags(command *cobra.Command) {
	f.addDescriptionAndTag(command)
	command.Flags().BoolVar(&f.removeDescription, "remove-description", false, "Remove the description")
	arrayFlag(command, &f.removeTags, "remove-tag", "", "KEY", "Remove a tag")
}

// checkSetAndRemoved refuses conflicting mutations of one key in one call.
func (f *editFlags) checkSetAndRemoved() error {
	for _, tag := range f.tags {
		if key, _, _ := parseKeyValue(tag); slices.Contains(f.removeTags, key) {
			return mistake("--tag and --remove-tag cannot be used together")
		}
	}
	if err := checkAttributeSetters(f.attributes, f.attrJSON); err != nil {
		return err
	}

	removeWhole := map[string]bool{}
	removeMember := map[string]bool{}
	for _, raw := range f.removeAttributes {
		key, _, hasValue, _ := parseKeyOptValue(raw)
		if hasValue {
			removeMember[key] = true
		} else {
			removeWhole[key] = true
		}
	}
	for key := range removeWhole {
		if removeMember[key] {
			return mistake("--remove-attr cannot both remove a key and a member of the same key")
		}
	}
	addKeys := map[string]bool{}
	for _, raw := range f.addAttributes {
		key, _, _ := parseKeyValue(raw)
		addKeys[key] = true
	}

	for _, attribute := range f.attributes {
		key, _, _ := parseKeyValue(attribute)
		if removeWhole[key] || removeMember[key] {
			return mistake("--attr and --remove-attr cannot be used together")
		}
		if addKeys[key] {
			return mistake("--attr and --add-attr cannot be used together")
		}
	}
	for _, attribute := range f.attrJSON {
		key, _, _ := parseKeyValue(attribute)
		if removeWhole[key] || removeMember[key] {
			return mistake("--attr-json and --remove-attr cannot be used together")
		}
		if addKeys[key] {
			return mistake("--attr-json and --add-attr cannot be used together")
		}
	}
	for key := range addKeys {
		if removeWhole[key] || removeMember[key] {
			return mistake("--add-attr and --remove-attr cannot be used together")
		}
	}

	return nil
}

// updatePath sends one updatePath and prints what edit prints (cli.yaml,
// edit's `prints`). It is edit, tag with a TARGET, and untag. Of
// metadata it reads noRefresh, anonymous and exact. The path is sent
// where writeTarget says.
func (a *app) updatePath(command *cobra.Command, typed typedTarget, patch apiv1.PathPatch, metadata metadataFlags) error {
	return a.run(command, writeRecord, registerLimit, func(ctx context.Context, s *session) error {
		at, err := s.resolve(ctx, typed)
		if err != nil {
			return err
		}

		params := &apiv1.UpdatePathParams{}
		if metadata.anonymous {
			params.Anonymous = new(true)
		}
		if metadata.noRefresh {
			refresh := false
			params.Refresh = &refresh
		}
		update := func(at resolved) (*apiv1.UpdatePathResponse, error) {
			params.Path = at.path
			response, err := s.client.UpdatePathWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, string(at.storage.ID), params, patch)
			if err == nil && response.JSON200 == nil {
				err = unexpected(response.Status())
			}
			return response, err
		}

		// A patch that sets a value registers the path it is sent for, which
		// writeTarget says; one of removals alone takes the key as typed,
		// and where it found nothing to remove, the one read names the
		// folder that exists in a step (removedFromFolder).
		sets := setsValue(patch)
		if sets {
			at = s.writeTarget(ctx, at, metadata.exact)
		}
		response, err := update(at)
		if err != nil {
			return err
		}
		if !sets && !metadata.exact && response.JSON200.Registration == nil {
			s.removedFromFolder(ctx, at)
		}

		answer := response.Body
		var clientMeasured bool
		if sets {
			if answer, clientMeasured, err = s.measureOnClient(ctx, clientMeasurement{at: at, result: response.JSON200, body: answer, metadata: metadata}); err != nil {
				return s.interruptedRegistration(ctx, at, err)
			}
		}
		if a.format == formatJSON {
			return writeJSON(command.OutOrStdout(), answer)
		}

		if a.format == formatTSV {
			return s.writePathTSV(ctx, command.OutOrStdout(), response.JSON200.Registration)
		}

		return s.writeTagReceipt(ctx, at, *response.JSON200, patch.Tags.Value, !clientMeasured)
	})
}

// setsValue reports whether patch sets a description, tag or attribute,
// which registers a path that is not registered.
func setsValue(patch apiv1.PathPatch) bool {
	if patch.Description.Set && !patch.Description.Null {
		return true
	}
	for _, value := range patch.Tags.Value {
		if value != nil {
			return true
		}
	}
	for _, value := range patch.Attributes.Value {
		if value != nil && !isEmptyAttributeSlice(value) {
			return true
		}
	}
	if patch.AddAttributes != nil && len(*patch.AddAttributes) > 0 {
		return true
	}

	return false
}

func isEmptyAttributeSlice(value any) bool {
	switch typed := value.(type) {
	case []string:
		return len(typed) == 0
	case []any:
		return len(typed) == 0
	default:
		return false
	}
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

		return a.updatePath(command, typed, apiv1.PathPatch{Tags: wire.Of(tags)}, metadataFlags{})
	}

	return command
}
