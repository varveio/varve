// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// parseTagEdit reads the KEY=VALUE pairs a command sets and the keys it
// removes into the wire's tags, where a removed key is null. Every command
// that writes tags reads them here, so each refuses the same input in the
// same words, before it resolves what it writes to. The operation checks the
// keys and values. A pair is of its form already: checkForms, or tag for its
// operands, refused it otherwise.
func parseTagEdit(set, remove []string) (map[string]*string, error) {
	tags := make(map[string]*string, len(set)+len(remove))
	for _, key := range remove {
		tags[key] = nil
	}
	for _, pair := range set {
		if key, _, _ := parseKeyValue(pair); slices.Contains(remove, key) {
			return nil, mistake("--tag and --remove-tag cannot be used together")
		}
	}
	for _, pair := range set {
		key, value, _ := parseKeyValue(pair)
		if value == "" {
			return nil, mistakef("tag %q needs a value", displayOperand(key))
		}
		tags[key] = &value
	}

	return tags, nil
}

// newTags is --tag of a command that adds a thing, as the wire's tags: nil
// for none.
func newTags(pairs []string) (*apiv1.Tags, error) {
	edit, err := parseTagEdit(pairs, nil)
	if err != nil || len(edit) == 0 {
		return nil, err
	}

	tags := make(apiv1.Tags, len(edit))
	for key, value := range edit {
		tags[key] = *value
	}

	return &tags, nil
}

// metadataFlagNames are the flags addDescriptionAndTags adds.
var metadataFlagNames = []string{"description", "remove-description", "tag", "remove-tag"}

// metadataPatch is the description and tags members the flags of
// addDescriptionAndTags send, for a path, a storage, a machine and a cloud
// account alike: a flag not given sends no member. It also refuses attribute
// flags that conflict, for the commands that have them.
func (f *editFlags) metadataPatch(command *cobra.Command) (description wire.Field[string], tags wire.Field[map[string]*string], err error) {
	edit, err := parseTagEdit(f.tags, f.removeTags)
	if err != nil {
		return description, tags, err
	}
	if err := f.checkAttributeEdits(); err != nil {
		return description, tags, err
	}

	switch {
	case command.Flags().Changed("description"):
		description = wire.Of(f.description)
	case f.removeDescription:
		description = wire.Null[string]()
	}
	if len(edit) > 0 {
		tags = wire.Of(edit)
	}

	return description, tags, nil
}
