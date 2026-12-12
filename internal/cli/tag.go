// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// tag has two forms (api/v1/spec/cli/commands/tag.md): the list form is
// --list, and also no operand at all; the form with TARGET is every
// other. --include-varve, --limit and --all belong to the list form,
// and --no-refresh and --exact to the form with TARGET, however the form
// was chosen.
func (a *app) newTag() *cobra.Command {
	var (
		list         bool
		includeVarve bool
		metadata     metadataFlags
		paging       pageFlags
	)
	command := &cobra.Command{
		Use:   "tag TARGET KEY=VALUE...",
		Short: "Set tags on a path, or list the tags in use",
		Args:  cobra.ArbitraryArgs,
	}
	operationCommand(command)
	setFormats(command, listFormats)
	command.Flags().BoolVar(&list, "list", false, "List the keys in use, or with KEY its values")
	command.Flags().BoolVar(&includeVarve, "include-varve", false, "When listing, also the keys Varve sets on its own folders")
	command.Flags().BoolVar(&metadata.anonymous, "anonymous", false, anonymousRegistrationHelp)
	command.Flags().BoolVar(&metadata.noRefresh, "no-refresh", false, "Do not read storage for a first size when this registers a path")
	metadata.addExact(command)
	paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		flags := command.Flags()
		if list || len(args) == 0 {
			if metadata.anonymous {
				return mistake("--list and --anonymous cannot be used together")
			}
			if metadata.noRefresh {
				return mistake("--list and --no-refresh cannot be used together")
			}
			if metadata.exact {
				return mistake("--list and --exact cannot be used together")
			}
			if err := (rules{excludes: [][2]string{{"limit", "all"}}}).check(command); err != nil {
				return err
			}
			if len(args) > 1 {
				return mistakef(programName+" tag takes at most 1 operand, got %d", len(args))
			}
			return a.listTags(command, args, includeVarve, paging)
		}

		for _, name := range []string{"include-varve", "limit", "all"} {
			if flags.Changed(name) {
				return mistakef("--%s needs --list", name)
			}
		}
		// The form with TARGET prints what edit prints: wide is
		// a mistake from -o and read as table from VARVE_OUTPUT.
		if a.format == formatWide {
			if flags.Changed("output") {
				return mistakef(programName+" tag has no -o %s", a.format)
			}
			a.format = formatTable
		}
		if len(args) < 2 {
			return mistake(programName + " tag needs KEY=VALUE")
		}

		tags := map[string]*string{}
		for _, pair := range args[1:] {
			key, value, err := parseKeyValue(pair)
			if err != nil {
				return mistakef(programName+" tag needs KEY=VALUE, got %q", displayWord(pair))
			}
			if err := checkTagValue(key, value); err != nil {
				return err
			}
			tags[key] = &value
		}
		typed, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}

		return a.updatePath(command, typed, apiv1.PathPatch{Tags: wire.Of(tags)}, metadata)
	}

	return command
}

var tagKeyColumns = []column[apiv1.TagKeySummary]{
	valueColumn("KEY", "key", func(k apiv1.TagKeySummary) any { return string(k.Key) }),
	valueColumn("PATHS", "path_count", func(k apiv1.TagKeySummary) any { return k.PathCount }),
	valueColumn("VALUES", "value_count", func(k apiv1.TagKeySummary) any { return k.ValueCount }),
}

var tagValueColumns = []column[apiv1.TagValueSummary]{
	valueColumn("VALUE", "value", func(v apiv1.TagValueSummary) any { return v.Value }),
	valueColumn("PATHS", "path_count", func(v apiv1.TagValueSummary) any { return v.PathCount }),
}

// checkPathKey refuses a key of "." or "..", which no key is: the client
// sends the key as a segment of the URL path, where either would be read
// as a step through the path and ask for another operation. The refusal is
// the one the operation gives for a key outside the grammar. Every other
// key is sent as typed, and the operation checks it.
func checkPathKey(key string) error {
	if key != "." && key != ".." {
		return nil
	}

	details := map[string]any{"key": key, "reason": "grammar"}
	text := describeKey(failureDetails(details), failureText{})

	return newFailure(apierr.CodeInvalidKey, details, text.sentence, text.steps...)
}

// listTags is the list form: listTagKeys, or with KEY listTagValues.
func (a *app) listTags(command *cobra.Command, args []string, includeVarve bool, paging pageFlags) error {
	var include *bool
	if includeVarve {
		include = &includeVarve
	}

	return a.run(command, readRecord, pagesLimit(paging.all, readLimit), func(ctx context.Context, s *session) error {
		if len(args) == 0 {
			stream := newRowStream(a, command, paging.all, tagKeyColumns)
			defer stream.end()

			result, err := readEachPage[apiv1.TagKeySummary](paging.all, func(cursor *string) ([]byte, error) {
				response, err := s.client.ListTagKeysWithResponse(ctx, &apiv1.ListTagKeysParams{IncludeVarve: include, Limit: paging.limitValue(), Cursor: cursor})
				if err != nil {
					return nil, err
				}
				if response.JSON200 == nil {
					return nil, unexpected(response.Status())
				}
				return response.Body, nil
			}, stream.page)
			if err != nil {
				return err
			}
			return stream.print(result)
		}

		if err := checkPathKey(args[0]); err != nil {
			return err
		}
		stream := newRowStream(a, command, paging.all, tagValueColumns)
		defer stream.end()

		// A path that inherits the key is counted under the value it inherits.
		basis := apiv1.ListTagValuesParamsBasisEffective
		result, err := readEachPage[apiv1.TagValueSummary](paging.all, func(cursor *string) ([]byte, error) {
			response, err := s.client.ListTagValuesWithResponse(ctx, args[0], &apiv1.ListTagValuesParams{IncludeVarve: include, Basis: &basis, Limit: paging.limitValue(), Cursor: cursor})
			if err != nil {
				return nil, err
			}
			if response.JSON200 == nil {
				return nil, unexpected(response.Status())
			}
			return response.Body, nil
		}, stream.page)
		if err != nil {
			return err
		}

		return stream.print(result)
	})
}

func checkTagValue(key, value string) error {
	if value == "" {
		return mistakef("tag %q needs a value", displayWord(key))
	}
	return nil
}
