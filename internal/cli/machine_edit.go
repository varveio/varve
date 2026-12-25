// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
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
// Through a server, without one it is sent to the machine VARVE_MACHINE
// names (editNamedMachine).
func updateMachine(ctx context.Context, s *session, machine string, patch apiv1.MachinePatch) ([]byte, *apiv1.Machine, error) {
	if machine != ownMachine {
		return patchMachine(ctx, s, machine, patch)
	}
	if s.endpoint != "" && patch.Slug.Set {
		// A wrong slug is refused before any request. Without an endpoint the
		// variable is not read.
		if variable, err := s.app.machineVariable(); err != nil {
			return nil, nil, err
		} else if variable != "" {
			if err := storage.CheckMachineSlug(patch.Slug.Value); err != nil {
				return nil, nil, err
			}
		}
	}
	named, err := s.namedMachine(ctx)
	if err != nil {
		return nil, nil, err
	}
	if named != nil {
		edited, err := editNamedMachine(ctx, s, named, patch)
		return edited.body, edited.machine, err
	}

	response, err := s.client.UpdateRecordMachineWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, patch)
	if err != nil {
		return nil, nil, err
	}
	updated, err := answered(response.JSON200, response.Status())
	return response.Body, updated, err
}

func patchMachine(ctx context.Context, s *session, machine string, patch apiv1.MachinePatch) ([]byte, *apiv1.Machine, error) {
	response, err := s.client.UpdateMachineWithApplicationMergePatchPlusJSONBodyWithResponse(ctx, machine, patch)
	if err != nil {
		return nil, nil, err
	}
	updated, err := answered(response.JSON200, response.Status())
	return response.Body, updated, err
}

// editedMachine is the machine an edit left, as the server sent it.
type editedMachine struct {
	body    []byte
	machine *apiv1.Machine
	// servers is whether another client made the machine the server's own while
	// this command ran. This command then does not take it as the machine it
	// runs on.
	servers bool
}

// editNamedMachine edits the machine VARVE_MACHINE names, and creates it when
// the record does not have it. It refuses a --slug that is not its slug, since
// the variable would no longer name it. The slug is never sent, so an edit
// never renames the machine.
func editNamedMachine(ctx context.Context, s *session, named *namedMachine, patch apiv1.MachinePatch) (editedMachine, error) {
	if patch.Slug.Set {
		slug := patch.Slug.Value
		if err := storage.CheckMachineSlug(slug); err != nil {
			return editedMachine{}, err
		}
		if slug != named.named && slug != named.slug() {
			return editedMachine{}, otherSlugRefusal(s.app.host, named, slug)
		}
		patch.Slug = wire.Field[string]{}
	}
	if named.recorded() {
		return s.editNamed(ctx, named, string(named.machine.ID), patch, false)
	}
	if !named.creatable() {
		return editedMachine{}, notRecordedYet(s.app.host, named)
	}

	body := apiv1.CreateMachineRequest{Slug: named.named}
	if patch.Description.Set && !patch.Description.Null {
		body.Description = &patch.Description.Value
	}
	if patch.Tags.Set {
		set := apiv1.Tags{}
		for key, value := range patch.Tags.Value {
			if value == nil {
				if err := storage.CheckMachineTagKey(key); err != nil {
					return editedMachine{}, err
				}
				continue
			}
			set[key] = *value
		}
		if len(set) > 0 {
			body.Tags = &set
		}
	}
	response, err := s.client.AddMachineWithResponse(ctx, body)
	var conflict *apierr.Error
	if errors.As(err, &conflict) && conflict.Code() == apierr.CodeMachineConflict {
		// Another client recorded the machine meanwhile, without this edit.
		id, _ := conflict.Details()["machine_id"].(string)
		return s.editFound(ctx, named, id, patch)
	}
	if err != nil {
		return editedMachine{}, err
	}
	if response.JSON200 != nil {
		return s.editFound(ctx, named, string(response.JSON200.Machine.ID), patch)
	}
	result, err := answered(response.JSON201, response.Status())
	if err != nil {
		return editedMachine{}, err
	}
	s.recordNamed(named, result.Machine)
	machine, err := json.Marshal(result.Machine)
	return editedMachine{body: machine, machine: &result.Machine}, err
}

// editFound sends the whole patch to id, the machine addMachine found already
// recorded. It reads the record again, since another client may have made that
// machine the server's own.
func (s *session) editFound(ctx context.Context, named *namedMachine, id string, patch apiv1.MachinePatch) (editedMachine, error) {
	if id == "" {
		return editedMachine{}, unexpected("a machine conflict without the machine's ID")
	}
	s.record, s.recordBody = nil, nil
	record, err := s.getRecord(ctx)
	if err != nil {
		return editedMachine{}, err
	}
	return s.editNamed(ctx, named, id, patch, record.OwnMachine != nil && string(record.OwnMachine.ID) == id)
}

// editNamed sends patch to id; an empty patch, which --slug alone leaves,
// sends none. servers is editedMachine.servers.
func (s *session) editNamed(ctx context.Context, named *namedMachine, id string, patch apiv1.MachinePatch, servers bool) (editedMachine, error) {
	var (
		body    []byte
		machine *apiv1.Machine
		err     error
	)
	if emptyPatch(patch) {
		body, machine, err = s.machineAnswer(ctx, id)
	} else {
		body, machine, err = patchMachine(ctx, s, id, patch)
	}
	if err != nil {
		return editedMachine{}, err
	}
	if !servers {
		s.recordNamed(named, *machine)
	}
	return editedMachine{body: body, machine: machine, servers: servers}, nil
}

// emptyPatch reports whether patch changes nothing.
func emptyPatch(patch apiv1.MachinePatch) bool {
	return !patch.Slug.Set && !patch.Description.Set && !patch.Tags.Set
}

// otherSlugRefusal refuses machine edit --slug without a MACHINE when
// VARVE_MACHINE names another machine.
func otherSlugRefusal(h host, named *namedMachine, slug string) error {
	sentence := fmt.Sprintf("%s names the machine %s, and --slug %s names another; machine edit without MACHINE does not rename the machine the variable names",
		machineVariable, named.slug(), slug)
	steps := []step{{"to name this machine " + slug, machineVariable + "=" + slug}}
	if named.recorded() {
		steps = append(steps, step{"to rename " + named.slug(), h.commandLine(programName+" machine edit", named.slug(), "--slug", slug) + ", then set " + machineVariable + "=" + slug})
	}
	return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "slug"}, printable(sentence), steps...)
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
