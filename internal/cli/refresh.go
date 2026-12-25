// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// refreshFlags are refresh's flags (cli.yaml, refresh).
type refreshFlags struct {
	inventory   string
	maxEntries  string
	maxDuration string
	requireFull bool
	anonymous   bool
	noWait      bool
	exact       bool
}

// newRefresh is refresh over refreshPath, and over createInventory for a
// root, whose listing the command waits for unless --no-wait is given.
func (a *app) newRefresh() *cobra.Command {
	var flags refreshFlags
	command := &cobra.Command{
		Use:   "refresh TARGET",
		Short: "Read storage again for a path and the registered paths under it",
		Args:  operands([]string{"TARGET"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	stringFlag(command, &flags.inventory, "inventory", "", "INVENTORY", "Read from this listing of a Filesystem instead of the one in use")
	stringFlag(command, &flags.maxEntries, "max-entries", "", formN, "Stop a live read after N entries; what was read is kept as a lower bound")
	stringFlag(command, &flags.maxDuration, "max-duration", "", formDuration, "Stop a live read after this long; what was read is kept as a lower bound")
	command.Flags().BoolVar(&flags.requireFull, "require-full", false, "Write nothing unless everything could be read")
	command.Flags().BoolVar(&flags.anonymous, "anonymous", false, "Read a public Bucket without credentials")
	command.Flags().BoolVar(&flags.noWait, "no-wait", false, "Do not wait for the listing; needs a server")
	command.Flags().BoolVar(&flags.exact, "exact", false, exactHelp)

	command.RunE = func(command *cobra.Command, args []string) error {
		if flags.noWait && a.endpointValue(command) == "" {
			return mistake("--no-wait needs a server (--endpoint)")
		}
		typed, err := a.readWriteTarget(args[0])
		if err != nil {
			return err
		}
		body, err := flags.request(command)
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			at, err := s.resolve(ctx, typed)
			if err != nil {
				return err
			}
			if err := storage.CheckEntryLimit(body.MaxEntryCount); err != nil {
				return err
			}
			at = s.writeTarget(ctx, at, flags.exact)
			if at.path == "" {
				if err := refuseRootFlags(command); err != nil {
					return err
				}
			}
			reader, err := s.refreshesOnClient(ctx, at, body)
			if err != nil {
				return err
			}
			if reader != nil {
				return s.refreshReadOnClient(ctx, command, at, reader, body, flags.noWait)
			}
			if at.path == "" {
				return s.listRootOnServer(ctx, command, at, body.Anonymous, flags.noWait)
			}
			return s.refreshReadOnServer(ctx, command, at, body, flags)
		})
	}

	return command
}

// refreshReadOnClient refreshes at with reader. A root is listed and sent; a
// path below it is read.
func (s *session) refreshReadOnClient(ctx context.Context, command *cobra.Command, at resolved, reader clientReader, body apiv1.RefreshRequest, noWait bool) error {
	if at.path == "" {
		inventory, body, err := s.listOnClient(ctx, reader, noWait)
		s.noteClientRead(reader, err)
		if err != nil {
			return err
		}
		return s.waitListingReceipt(ctx, command.OutOrStdout(), body, inventory, "")
	}
	refreshed, answer, err := s.refreshOnClient(ctx, at, reader, clientLimitsOf(body))
	s.noteClientRead(reader, err)
	if err != nil {
		return err
	}
	if err := s.writeRefreshAnswer(ctx, at, *refreshed, answer); err != nil {
		return err
	}
	return nil
}

// refuseRootFlags refuses the flags that a listing of a whole storage does not
// take.
func refuseRootFlags(command *cobra.Command) error {
	for _, name := range []string{"inventory", "max-entries", "max-duration", "require-full"} {
		if command.Flags().Changed(name) {
			return mistakef("--%s is not taken for a whole storage, which refresh lists anew", name)
		}
	}
	return nil
}

// listRootOnServer starts or joins a listing of the whole storage at is the
// root of, and waits for it unless noWait.
func (s *session) listRootOnServer(ctx context.Context, command *cobra.Command, at resolved, anonymous *bool, noWait bool) error {
	started, answer, err := s.createInventory(ctx, string(at.storage.ID), apiv1.CreateInventoryRequest{Anonymous: anonymous})
	if err != nil {
		return err
	}
	if !started.Inventory.Anonymous {
		s.noteCredentialedUse(at.storage)
	}
	switch {
	case noWait && s.app.format == formatTSV:
		return s.writeInventoryListRow(ctx, command.OutOrStdout(), started.Inventory)
	case noWait:
		return s.writeStarted(command.OutOrStdout(), answer, *started)
	default:
		return s.waitRefreshedRoot(ctx, command.OutOrStdout(), at, answer, *started)
	}
}

// refreshReadOnServer refreshes at, which is not a root, with refreshPath.
func (s *session) refreshReadOnServer(ctx context.Context, command *cobra.Command, at resolved, body apiv1.RefreshRequest, flags refreshFlags) error {
	params := &apiv1.RefreshPathParams{Path: at.path}
	response, err := s.client.RefreshPathWithResponse(ctx, string(at.storage.ID), params, body)
	if !flags.anonymous && sentCredentials(at, body, response, err) {
		s.noteCredentialedUse(at.storage)
	}
	if err != nil {
		return err
	}

	if _, err := answered(response.JSON200, response.Status()); err != nil {
		return err
	}
	return s.writeRefreshAnswer(ctx, at, *response.JSON200, response.Body)
}

// refreshesOnClient returns the reader when refresh reads at itself, nil when
// the server does. The server reads a listing named from its own store.
func (s *session) refreshesOnClient(ctx context.Context, at resolved, body apiv1.RefreshRequest) (clientReader, error) {
	if at.public != nil || body.InventoryID != nil || at.path != "" && !at.storage.LiveListing {
		return nil, nil
	}
	return s.hereReaderFor(ctx, at.storage, body.Anonymous != nil && *body.Anonymous)
}

// noteClientRead notes the plain HTTP endpoint that a read on the client sent
// its credentials to. A read that failed after it sent them counts.
func (s *session) noteClientRead(reader clientReader, err error) {
	bucket, ok := reader.(*clientBucket)
	if !ok || bucket.binding.Anonymous {
		return
	}
	if err == nil || liveReadFailed(err) || isCode(err, apierr.CodeIncompleteCoverage) || isCode(err, apierr.CodePathRefreshConflict) {
		s.noteCredentialedUse(bucket.storage)
	}
}

// clientLimitsOf returns the limits in a refresh's body. Its time limit runs
// from now.
func clientLimitsOf(body apiv1.RefreshRequest) clientLimits {
	var limits clientLimits
	if body.MaxEntryCount != nil {
		limits.maxEntries = *body.MaxEntryCount
	}
	if body.MaxDurationSeconds != nil {
		limits.deadline = time.Now().Add(time.Duration(*body.MaxDurationSeconds) * time.Second)
	}
	limits.requireFull = body.RequireFull != nil && *body.RequireFull
	return limits
}

// writeRefreshAnswer prints a refresh answered 200. raw is the answer as it
// came.
func (s *session) writeRefreshAnswer(ctx context.Context, at resolved, result apiv1.RefreshResult, raw []byte) error {
	writer := s.command.OutOrStdout()
	switch s.app.format {
	case formatJSON:
		return writeJSON(writer, raw)
	case formatTSV:
		if result.Registration == nil {
			return s.writeRefreshedSubtreeTSV(writer, at, result)
		}
		return s.writePathTSV(ctx, writer, result.Registration)
	default:
		return s.writeRefreshed(writer, at, result)
	}
}

// sentCredentials reports whether the refresh that got this answer sent,
// or tried to send, a request to the storage: a read answered 200 whose
// source is live, or a live read that failed (liveReadFailed) or, with
// --require-full, as INCOMPLETE_COVERAGE. Those errors do not say the
// source, so it is the one refreshPath chooses for body: live when the
// request names no inventory and the storage's live listing is on. A read
// of an inventory, and a refusal before any read, send nothing.
func sentCredentials(at resolved, body apiv1.RefreshRequest, response *apiv1.RefreshPathResponse, err error) bool {
	if err != nil {
		readLive := body.InventoryID == nil && at.storage.LiveListing
		return readLive && (liveReadFailed(err) || isCode(err, apierr.CodeIncompleteCoverage) || isCode(err, apierr.CodeInventoryConflict))
	}
	return response.JSON200 != nil && response.JSON200.Source == apiv1.SourceLive
}

// liveReadFailed reports whether err, the answer to a live read, is a
// failure of the read itself rather than a refusal before it: the storage
// could not be reached (STORAGE_UNREACHABLE), or the provider's request
// failed (UNAVAILABLE), as an S3 endpoint answering 400 does. Either way
// the read was tried, with the Bucket's credentials.
func liveReadFailed(err error) bool {
	return isCode(err, apierr.CodeStorageUnreachable) || isCode(err, apierr.CodeUnavailable)
}

// request is the body the flags send: a member for each flag given, and
// none for a flag left out.
func (f refreshFlags) request(command *cobra.Command) (apiv1.RefreshRequest, error) {
	var body apiv1.RefreshRequest
	if command.Flags().Changed("inventory") {
		body.InventoryID = &f.inventory
	}
	if command.Flags().Changed("max-entries") {
		count, err := parseN(f.maxEntries)
		if err != nil {
			return body, mistakef("--max-entries needs N, got %q", displayWord(f.maxEntries))
		}
		body.MaxEntryCount = &count
	}
	if command.Flags().Changed("max-duration") {
		limit, err := parseDuration(f.maxDuration)
		if err != nil {
			return body, durationMistake("max-duration", f.maxDuration)
		}
		seconds := int(limit.Seconds())
		body.MaxDurationSeconds = &seconds
	}
	if f.requireFull {
		body.RequireFull = &f.requireFull
	}
	if f.anonymous {
		body.Anonymous = &f.anonymous
	}

	return body, nil
}

// unchangedWords are the reasons of refreshPath's unchanged paths in
// words (cli.yaml, refresh's `prints`); a reason not here prints as the
// word itself.
var unchangedWords = map[apiv1.UnchangedReason]string{
	"superseded":       "a later read has refreshed it",
	"not_reached":      "nothing was found there, and the read left something out",
	"registered_later": "nothing was found there, and it was registered after the read began",
}

// writeRefreshed writes the receipt of a read answered 200: "Refreshed
// slug:path" with what the read found, or "Kept slug:path as it was: "
// and why, when the first unchanged path is the path named; then the note
// that a partial reading replaced a complete one, when the answer says so,
// and the note of the paths under it that kept what they had.
func (s *session) writeRefreshed(writer io.Writer, at resolved, result apiv1.RefreshResult) error {
	if result.Registration == nil {
		return s.writeRefreshedSubtree(writer, at, result)
	}
	named := printableTarget(at.at(result.Registration.Path))
	kept := len(result.Unchanged) > 0 && result.Unchanged[0].Path == result.Registration.Path

	var line string
	under := result.UnchangedCount
	if kept {
		reason := result.Unchanged[0].Reason
		words, known := unchangedWords[reason]
		if !known {
			words = string(reason)
		}
		line = "Kept " + named + " as it was: " + printable(words)
		under--
	} else {
		line = "Refreshed " + named + observationBrackets(*result.Registration)
	}
	if _, err := fmt.Fprintln(writer, line); err != nil {
		return err
	}

	if replaced := result.ReplacedFullObservedAt; replaced != nil {
		s.app.note(s.command, "the earlier complete reading of "+lineTime(*replaced)+" was replaced by a partial one")
	}
	if under > 0 {
		s.app.note(s.command, plural(under, "registered path")+" under it kept what they had")
	}

	return s.writeReceiptPathFields(writer, at, *result.Registration)
}

// writeRefreshedSubtree prints the receipt for a folder that is not
// registered: its figures, read as an observation's with the answer's
// coverage, the count of registered paths under it that were updated,
// then the notes of paths kept, of entries left unread with their reason,
// and of other disks. An answer without coverage, from an earlier server,
// prints as a full one.
func (s *session) writeRefreshedSubtree(writer io.Writer, at resolved, result apiv1.RefreshResult) error {
	observation := &apiv1.Observation{
		Kind: apiv1.ObservedKindDirectory, Coverage: apiv1.CoverageFull, Subtree: result.Subtree,
		UnreadEntriesOnly: result.UnreadEntriesOnly, Exclusions: result.Exclusions,
	}
	if result.Coverage != nil {
		observation.Coverage = *result.Coverage
	}
	updated := plural(result.UpdatedCount, "registered path") + " under it updated"
	if result.UpdatedCount == 0 && result.UnchangedCount == 0 {
		updated = "no registered path under it"
	}
	brackets := observationBrackets(apiv1.Path{StorageID: at.storage.ID, Observation: observation})
	if _, err := fmt.Fprintln(writer, "Refreshed "+printableTarget(at.at(at.path))+brackets); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(writer, updated); err != nil {
		return err
	}
	if result.UnchangedCount > 0 {
		s.app.note(s.command, plural(result.UnchangedCount, "registered path")+" under it kept what they had")
	}
	if observation.Coverage == apiv1.CoverageTruncated && result.UnreadEntriesOnly != nil {
		count := *result.UnreadEntriesOnly
		s.app.note(s.command, unreadEntriesText(count)+unreadReason(count, result.Exclusions))
	}
	if result.Exclusions != nil {
		s.app.noteOtherDisks(s.command, result.Exclusions.NestedMount)
	}
	return nil
}

// unreadReason is why a refresh of a folder that is not registered could
// not read its count of entries, from the answer's exclusions:
// " (permission denied)", " (read errors)", both with their counts, or
// nothing when the exclusions do not account for exactly that count.
func unreadReason(count int64, exclusions *apiv1.Exclusions) string {
	if exclusions == nil {
		return ""
	}
	denied, failed := exclusions.PermissionDenied, exclusions.IoError
	switch {
	case denied == count:
		return " (permission denied)"
	case failed == count:
		return " (read errors)"
	case denied > 0 && failed > 0 && denied+failed == count:
		return " (" + FormatCount(denied) + " permission denied, " + FormatCount(failed) + " read errors)"
	default:
		return ""
	}
}

func (s *session) writeRefreshedSubtreeTSV(writer io.Writer, at resolved, result apiv1.RefreshResult) error {
	columns := []column[apiv1.RefreshResult]{{
		tsvNames: []string{"storage_id", "path", "inventory_id", "updated_count", "unchanged_count"},
		tsv: func(receipt apiv1.RefreshResult) []string {
			return []string{tsvValue(string(at.storage.ID)), tsvValue(at.path), tsvValue(receipt.InventoryID),
				tsvValue(receipt.UpdatedCount), tsvValue(receipt.UnchangedCount)}
		},
	}}
	return writeOneTSV(s.app, writer, columns, result)
}

// waitRefreshedRoot waits for the listing a refresh of a root started or
// joined, then writes the inventory's line and, when it was put in use,
// "Refreshed slug:". With -o json it writes body, the answer as it came, with
// its inventory replaced by the last getInventory answer.
func (s *session) waitRefreshedRoot(ctx context.Context, writer io.Writer, at resolved, body []byte, started apiv1.CreateInventoryResult) error {
	label := at.label()
	ended, endedBody, err := s.waitListing(ctx, started.Inventory, label)
	if err != nil {
		return err
	}

	if s.app.format == formatJSON {
		if endedBody != nil {
			if body, err = withMembers(body, map[string]json.RawMessage{"inventory": endedBody}); err != nil {
				return err
			}
		}
		if err := writeJSON(writer, body); err != nil {
			return err
		}
		return listingEnd(ended)
	}

	if s.app.format == formatTSV {
		if err := s.writeInventoryListRow(ctx, writer, ended); err != nil {
			return err
		}
		return listingEnd(ended)
	}

	if _, err := fmt.Fprintln(writer, inventoryLine(ended)); err != nil {
		return err
	}
	if putInUse(ended) {
		root := at.at("")
		_, err := fmt.Fprintln(writer, "Refreshed "+printable(root))
		s.noteFiguresToCount(ended, label)
		return err
	}

	return s.reportListingEnd(ctx, ended, label)
}
