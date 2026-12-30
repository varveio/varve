// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

const anonymousRegistrationHelp = "Use no credentials if registration reads the Bucket live"

// registerLimit is a registration's own time limit: none, as registering
// a path of an analyzed Bucket reads its keys for as
// long as that takes, and the server bounds a live first reading.
const registerLimit time.Duration = 0

// metadataFlags are the flags that set what is written on a path: those of
// register, and those of edit with the removals beside them.
type metadataFlags struct {
	description string
	tags        []string
	attributes  []string
	attrJSON    []string
	anonymous   bool
	noRefresh   bool
	exact       bool
}

// addSetters adds register's flags that set what is written on a path.
func (m *metadataFlags) addSetters(command *cobra.Command) {
	m.addDescriptionAndTag(command)
	m.addPathSetters(command)
}

// addDescriptionAndTag adds --description and --tag, which a path, a
// machine, a storage and a cloud account all take.
func (m *metadataFlags) addDescriptionAndTag(command *cobra.Command) {
	stringFlag(command, &m.description, "description", "d", "TEXT", "Set the description")
	arrayFlag(command, &m.tags, "tag", "t", formKeyValue, "Set a tag")
}

// addAttributeSetters adds --attr and --attr-json, which paths and storage
// containers both take.
func (m *metadataFlags) addAttributeSetters(command *cobra.Command) {
	arrayFlag(command, &m.attributes, "attr", "", formKeyValue, `Set an attribute string (repeat KEY for a string set; KEY=a,b writes literal "a,b")`)
	arrayFlag(command, &m.attrJSON, "attr-json", "", formKeyJSON, "Set an attribute to a JSON string, string array, number or boolean ([] removes key)")
}

// addPathSetters adds the setters only a path takes: its attributes, and
// --no-refresh for the first reading of a path the write registers.
func (m *metadataFlags) addPathSetters(command *cobra.Command) {
	m.addAttributeSetters(command)
	command.Flags().BoolVar(&m.anonymous, "anonymous", false, anonymousRegistrationHelp)
	command.Flags().BoolVar(&m.noRefresh, "no-refresh", false, "Do not read storage for a first size when this registers a path")
	m.addExact(command)
}

// addExact adds --exact, which takes a Bucket path without its final
// slash as typed, with no read to learn which path is meant (writeTarget).
func (m *metadataFlags) addExact(command *cobra.Command) {
	command.Flags().BoolVar(&m.exact, "exact", false, exactHelp)
}

const exactHelp = "Take a Bucket path without its final slash as typed, even where only its folder exists"

// checkTagValues checks path tag assignments before resolving the target.
func (m *metadataFlags) checkTagValues() error {
	for _, pair := range m.tags {
		key, value, _ := parseKeyValue(pair) // checkForms already checked the pair.
		if err := checkTagValue(key, value); err != nil {
			return err
		}
	}
	return nil
}

// tagValues are the --tag pairs as the wire's tags.
func (m *metadataFlags) tagValues() map[string]*string {
	values := map[string]*string{}
	for _, tag := range m.tags {
		key, value, _ := parseKeyValue(tag)
		values[key] = &value
	}

	return values
}

// attributeValues are --attr and --attr-json as the wire's attributes.
// Repeating --attr for the same key builds a sorted, deduplicated string
// array; a single --attr writes a literal scalar string.
func (m *metadataFlags) attributeValues() map[string]any {
	return buildAttributeValues(m.attributes, m.attrJSON)
}

// checkAttributeSetters refuses setting the same key with both --attr and
// --attr-json in one command.
func checkAttributeSetters(attrs, attrJSON []string) error {
	attrKeys := map[string]bool{}
	for _, attribute := range attrs {
		key, _, _ := parseKeyValue(attribute)
		attrKeys[key] = true
	}
	for _, attribute := range attrJSON {
		if key, _, _ := parseKeyValue(attribute); attrKeys[key] {
			return mistake("--attr and --attr-json cannot be used together for the same key")
		}
	}
	return nil
}

// buildAttributeValues turns --attr and --attr-json flags into the wire
// attributes map. Repeating --attr for one key produces a sorted unique
// string array, while a single --attr KEY=VALUE writes literal VALUE.
func buildAttributeValues(attrs, attrJSON []string) map[string]any {
	values := map[string]any{}
	byKey := map[string][]string{}
	for _, attribute := range attrs {
		key, value, _ := parseKeyValue(attribute)
		byKey[key] = append(byKey[key], value)
	}
	for key, list := range byKey {
		if len(list) == 1 {
			values[key] = list[0]
			continue
		}
		sorted := slices.Clone(list)
		slices.Sort(sorted)
		values[key] = slices.Compact(sorted)
	}
	for _, attribute := range attrJSON {
		key, value, _ := parseKeyJSON(attribute)
		values[key] = value
	}

	return values
}

var registerRules = rules{
	excludes: [][2]string{{"file", "description"}, {"file", "tag"}, {"file", "attr"}, {"file", "attr-json"}, {"file", "no-refresh"}, {"file", "exact"}},
	needs:    [][2]string{{"dry-run", "file"}, {"atomic", "file"}},
}

func (a *app) newRegister() *cobra.Command {
	var (
		metadata metadataFlags
		file     string
		dryRun   bool
		atomic   bool
	)
	command := &cobra.Command{
		Use:   "register TARGET",
		Short: "Register a path, with a description, tags and attributes",
		Args:  operands([]string{"TARGET"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	metadata.addSetters(command)
	stringFlag(command, &file, "file", "f", "FILE", "Register every path in a JSON file; - reads standard input")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "With -f, check and report without writing")
	command.Flags().BoolVar(&atomic, "atomic", false, "With -f, write every path or none")

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := registerRules.check(command); err != nil {
			return err
		}
		if err := metadata.checkTagValues(); err != nil {
			return err
		}
		if err := checkAttributeSetters(metadata.attributes, metadata.attrJSON); err != nil {
			return err
		}

		typed, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}

		var batch pathFile
		if command.Flags().Changed("file") {
			read, err := readPathFile(file, command.InOrStdin())
			if err != nil {
				return err
			}
			batch = read
		}

		mode := writeRecord
		if dryRun {
			mode = readRecord
		}

		return a.run(command, mode, registerLimit, func(ctx context.Context, s *session) error {
			at, err := s.resolve(ctx, typed)
			if err != nil {
				return err
			}
			if command.Flags().Changed("file") {
				return s.applyBatch(ctx, at, batch, dryRun, atomic, metadata.anonymous)
			}
			at = s.writeTarget(ctx, at, metadata.exact)
			body := apiv1.CreatePathRequest{Path: at.path}
			if command.Flags().Changed("description") {
				body.Description = wire.Of(metadata.description)
			}
			if len(metadata.tags) > 0 {
				body.Tags = wire.Of(metadata.tagValues())
			}
			if len(metadata.attributes)+len(metadata.attrJSON) > 0 {
				body.Attributes = wire.Of(metadata.attributeValues())
			}
			if metadata.anonymous {
				body.Anonymous = new(true)
			}
			if metadata.noRefresh {
				refresh := false
				body.Refresh = &refresh
			}

			result, answer, clientMeasured, err := s.registerPath(ctx, at, body, metadata, nil)
			if err != nil {
				return s.interruptedRegistration(ctx, at, err)
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), answer)
			}

			if a.format == formatTSV {
				return s.writePathTSV(ctx, command.OutOrStdout(), result.Registration)
			}

			return s.writePathReceipt(command.OutOrStdout(), at, *result, "is already registered", !clientMeasured)
		})
	}

	return command
}

// registerPath registers body's path in at's storage and takes the first
// measurement the server skipped, as measureOnClient does with checked. It
// returns the answer, 201 or 200, with that measurement in it, its body, and
// whether the client handled the first measurement.
func (s *session) registerPath(ctx context.Context, at resolved, body apiv1.CreatePathRequest, metadata metadataFlags, checked func() clientReader) (*apiv1.PathWriteResult, []byte, bool, error) {
	response, err := s.client.RegisterPathWithResponse(ctx, string(at.storage.ID), body)
	if err != nil {
		return nil, nil, false, err
	}
	result := response.JSON201
	if result == nil {
		result = response.JSON200
	}
	if result, err = answered(result, response.Status()); err != nil {
		return nil, nil, false, err
	}
	answer, clientMeasured, err := s.measureOnClient(ctx, clientMeasurement{at: at, result: result, body: response.Body, metadata: metadata, checked: checked})
	if err != nil {
		return nil, nil, clientMeasured, err
	}
	return result, answer, clientMeasured, nil
}

// interruptedRegistrationRead is how long register, interrupted, reads
// whether its path is registered.
const interruptedRegistrationRead = 2 * time.Second

// interruptedRegistration is err, the end of a registration of at, unless
// the command was interrupted and the path is registered all the same: a
// registration is committed before the first measurement it waits for,
// so the interrupt may come after it. It reads at's path exactly as
// written, so a Bucket key is never read as its folder. The failure then
// says the path is registered, and how to see it.
func (s *session) interruptedRegistration(ctx context.Context, at resolved, err error) error {
	if ctx.Err() == nil {
		return err
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), interruptedRegistrationRead)
	defer cancel()
	response, readErr := s.client.GetPathWithResponse(read, string(at.storage.ID), &apiv1.GetPathParams{Path: at.path, Exact: new(true)})
	if readErr != nil || response.JSON200 == nil || !s.marked(response.JSON200) {
		return err
	}
	target := at.at(response.JSON200.Path)
	return newFailure(apierr.CodeCanceled, nil, "canceled; "+printableTarget(target)+" is registered",
		step{"to see it", s.app.commandLine(programName+" show", target)})
}

// writePathReceipt includes the stored path alongside the write outcome.
func (s *session) writePathReceipt(writer io.Writer, at resolved, result apiv1.PathWriteResult, same string, noteServerCreds bool) error {
	if err := s.writeReceipt(writer, at, result, same, noteServerCreds); err != nil {
		return err
	}
	if result.Registration == nil {
		return nil
	}
	if err := s.writeReceiptPathFields(writer, at, *result.Registration); err != nil {
		return err
	}
	if result.Created {
		s.noteNothingThere()
		s.noteFolder(at, result.Registration)
	}

	return nil
}

// noteNothingThere writes the note of a path just registered that was
// typed as a path on this machine where nothing is now (cli.yaml,
// register's `prints`). The path is registered all the same. The note
// names no path: the receipt above it has it.
func (s *session) noteNothingThere() {
	if s.typedLocal == "" {
		return
	}
	if _, err := os.Lstat(s.typedLocal); errors.Is(err, fs.ErrNotExist) {
		s.app.note(s.command, "nothing is at that path now")
	}
}

// writeReceiptPathFields renders the show fields without a cost lookup.
func (s *session) writeReceiptPathFields(writer io.Writer, at resolved, path apiv1.Path) error {
	lines := s.pathFields(at, path, "")
	if err := writeFields(writer, lines); err != nil {
		return err
	}
	s.noteUnreadObservation(path)
	if path.Observation != nil && path.Observation.Exclusions != nil {
		s.app.noteOtherDisks(s.command, path.Observation.Exclusions.NestedMount)
	}
	return nil
}

// writeReceipt writes the one line of a write of a path (cli.yaml,
// register's and edit's `prints`), and the warning of a first reading
// that failed. same is what follows the path when nothing changed.
func (s *session) writeReceipt(writer io.Writer, at resolved, result apiv1.PathWriteResult, same string, noteServerCreds bool) error {
	if result.Registration == nil {
		var steps []step
		if s.folderAfter != nil {
			steps = append(steps, *s.folderAfter)
		}
		s.app.note(s.command, printableTarget(at.address())+" is not registered; nothing to remove", steps...)
		return nil
	}
	written := printableTarget(at.at(result.Registration.Path))

	var line string
	switch {
	case result.Created:
		line = "Registered " + written + firstReading(at, result.Refresh, *result.Registration)
	case result.Changed:
		line = "Updated " + written
	default:
		line = written + " " + same
	}
	if _, err := fmt.Fprintln(writer, line); err != nil {
		return err
	}

	if result.Refresh.Outcome == apiv1.RegistrationRefreshOutcomeFailed && result.Refresh.Error != nil {
		failure := result.Refresh.Error
		var steps []step
		if failure.Code == apiv1.ErrorCodeSTORAGEUNREACHABLE && failure.Details["reason"] == "region_redirect" {
			steps = []step{regionRepair(s.app.host, at.label(), failure.Details)}
		}
		s.app.warn(s.command, "the first reading of "+written+" failed: "+failure.Message, steps...)
	}
	if noteServerCreds && firstReadingLive(result.Refresh) {
		s.noteCredentialedUse(at.storage)
	}

	return nil
}

// firstReadingLive reports whether the first reading of a path a write
// registered was a live read made or tried, which sent the storage a
// request: its source is live, or it failed and was not of an inventory.
// A reading that was skipped asked the storage nothing.
func firstReadingLive(refresh apiv1.RegistrationRefresh) bool {
	if refresh.Source != nil {
		return *refresh.Source == apiv1.SourceLive
	}

	return refresh.Outcome == apiv1.RegistrationRefreshOutcomeFailed
}

// firstReading is what follows "Registered slug:path" when its first
// reading succeeded: " (N files, SIZE)" for a folder or prefix, " (SIZE)"
// for a file or object, " (absent)" when nothing is there; see
// observationBrackets for a reading from an inventory.
func firstReading(at resolved, refresh apiv1.RegistrationRefresh, registration apiv1.Path) string {
	if refresh.Outcome != apiv1.RegistrationRefreshOutcomeSucceeded {
		return ""
	}

	return observationBrackets(at, registration)
}

// observationBrackets is what a write's receipt prints after the path for
// an observation (cli.yaml, register's and refresh's `prints`):
// " (SUMMARY)", or " (SUMMARY, from inventory INVENTORY_ID of TIME)" when
// it was read from an inventory, so that a listing made earlier is never
// read as a measurement made now; nothing when there is no summary.
func observationBrackets(at resolved, path apiv1.Path) string {
	observation := path.Observation
	summary := observationSummary(observation, at.storage.ShownOnDisk())
	if summary == "" {
		return ""
	}
	if observation.Source == apiv1.SourceInventory && observation.InventoryID != nil {
		summary += ", from inventory " + printable(*observation.InventoryID) + " of " + lineTime(observation.ObservedAt)
	}

	return " (" + summary + ")"
}

// observationSummary is an observation in a few words: "N files, SIZE",
// "SIZE" or "absent", one "at least" before a lower bound; nothing when
// there is no observation. SIZE is the space on disk, "4.0 KiB on disk",
// when disk says that its storage shows that. The count is grouped in
// thousands, and a size that is not known is "—" with no "at least" before
// it, beside a count that keeps its bound (api/v1/spec/cli/output-human.md#lower-bounds,
// *Text for people*).
func observationSummary(observation *apiv1.Observation, disk bool) string {
	if observation == nil {
		return ""
	}

	bounded := observationIsLowerBound(observation)
	figure, allocated, _ := observedSizes(observation)
	text := sizeOrUnknown(figure)
	if disk {
		figure, text = allocated, onDiskText(allocated)
	}
	switch {
	case observation.Kind == apiv1.ObservedKindAbsent:
		return "absent"
	case observation.Subtree != nil && observation.Kind != apiv1.ObservedKindFile && observation.Kind != apiv1.ObservedKindObject:
		return lowerBound(fileCount(observation.Subtree.FileCount), bounded) + ", " + text
	case observation.Entry != nil:
		return lowerBound(text, bounded && figure != nil)
	default:
		return ""
	}
}

// fileCount writes a count of files grouped in thousands: "1 file",
// "1,204 files".
func fileCount(count int64) string {
	if count == 1 {
		return "1 file"
	}

	return FormatCount(count) + " files"
}
