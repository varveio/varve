// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
)

// The commands that start, import or carry on a listing. create and
// resume wait for it unless --no-wait is given
// (api/v1/spec/cli/waiting-for-a-listing.md); import waits until the server
// has read one that exists already.

func (a *app) newInventoryCreate() *cobra.Command {
	var anonymous, noWait bool
	command := &cobra.Command{
		Use:   "create STORAGE",
		Short: "List everything a storage holds, as a new inventory",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&anonymous, "anonymous", false, "List a public Bucket without credentials")
	command.Flags().BoolVar(&noWait, "no-wait", false, "Do not wait for the listing; needs a server")

	command.RunE = func(command *cobra.Command, args []string) error {
		if noWait && a.endpointValue(command) == "" {
			return mistake("--no-wait needs a server (--endpoint)")
		}
		storage, err := inventoryStorageOperand(a.host, args[0])
		if err != nil {
			return err
		}
		var body apiv1.CreateInventoryRequest
		if anonymous {
			body.Anonymous = &anonymous
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			storage, err := s.inventoryStorageName(ctx, storage)
			if err != nil {
				return err
			}
			reader, err := s.listsOnClient(ctx, storage, anonymous)
			if err != nil {
				return err
			}
			return s.listWholeStorage(ctx, command.OutOrStdout(), storage, reader, body, noWait)
		})
	}

	return command
}

// listWholeStorage starts or joins a listing of the storage name, made by
// reader or, when it is nil, by the server, and waits for it unless noWait.
func (s *session) listWholeStorage(ctx context.Context, writer io.Writer, name string, reader clientReader, request apiv1.CreateInventoryRequest, noWait bool) error {
	if reader != nil {
		inventory, body, err := s.listOnClient(ctx, reader, noWait)
		if err != nil {
			return err
		}
		return s.waitListingReceipt(ctx, writer, body, inventory, "")
	}

	response, err := s.client.CreateInventoryWithResponse(ctx, name, request)
	if err != nil {
		return err
	}
	started := response.JSON201
	if started == nil {
		started = response.JSON200
	}
	if _, err := answered(started, response.Status()); err != nil {
		return err
	}
	s.noteListingUse(ctx, started.Inventory)

	if noWait {
		if s.app.format == formatTSV {
			return s.writeInventoryListRow(ctx, writer, started.Inventory)
		}
		return s.writeListingReceipt(ctx, writer, response.Body, started.Inventory)
	}
	if err := s.waitListingReceipt(ctx, writer, response.Body, started.Inventory, ""); err != nil {
		return err
	}
	s.noteInventoryRetention(ctx, started.Inventory)
	return nil
}

// listsOnClient returns the reader when inventory create lists the storage
// name itself, nil when the server does. A storage that cannot be read is left
// to createInventory to refuse.
func (s *session) listsOnClient(ctx context.Context, name string, anonymous bool) (clientReader, error) {
	named, err := s.getStorage(ctx, name)
	if err != nil {
		return nil, ctx.Err()
	}
	return s.hereReaderFor(ctx, *named, anonymous)
}

func (s *session) noteInventoryRetention(ctx context.Context, inventory apiv1.Inventory) {
	if s.app.format != formatTable || inventory.Origin != apiv1.InventoryOriginServer || inventory.ScopePrefix != nil {
		return
	}

	// The slug or retention policy cached for progress may have changed during the wait.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	response, err := s.client.GetStorageWithResponse(ctx, inventory.StorageID)
	if err != nil || response.JSON200 == nil {
		return
	}
	storage := response.JSON200
	var keeps string
	switch storage.InventoryRetention {
	case apiv1.InventoryRetentionTwo:
		keeps = "keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended"
	case apiv1.InventoryRetentionLatest:
		keeps = "keeps only this listing, and deletes the other whole-storage listings Varve made that have ended"
	default:
		return
	}

	name := cmp.Or(slugText(*storage), storage.ID)
	edit := s.app.commandLine(programName+" storage edit", name, "--inventory-retention", "all")
	edit = s.app.connected(s.command, []step{{text: edit}})[0].text
	if edit == untypable {
		return
	}
	s.app.note(s.command, fmt.Sprintf("%s %s. To keep every listing: %s", name, keeps, edit))
}

// waitListingReceipt waits for the listing the command started or joined,
// then writes the answer with the inventory as getInventory last gave it:
// its line, and why it was not put in use when it was not. With -o json it
// writes body, the answer as it came, with that last getInventory answer
// in place of its inventory. It does not wait for a listing the client
// sent, whose commit has ended (commitListing).
func (s *session) waitListingReceipt(ctx context.Context, writer io.Writer, body []byte, inventory apiv1.Inventory, receipt string) error {
	slug := s.storageLabel(ctx, inventory.StorageID)
	ended, endedBody, err := s.waitListing(ctx, inventory, slug)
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

	if receipt != "" {
		if _, err := fmt.Fprintln(writer, receipt); err != nil {
			return err
		}
	}
	if err := s.writeListingReceipt(ctx, writer, nil, ended); err != nil {
		return err
	}
	s.noteStorageMatch(ctx, s.command, ended)
	s.noteFiguresToCount(ended, slug)
	return s.reportListingEnd(ctx, ended, slug)
}

// noteFiguresToCount writes, for a listing of a whole Bucket that was put
// in use, the note that its grouped totals wait for an inventory analysis of
// it, with the count as the step: putting another inventory in use clears
// the stored totals, and nothing counts them but a count (analyzeInventory).
func (s *session) noteFiguresToCount(inventory apiv1.Inventory, label string) {
	if !putInUse(inventory) || inventory.ScopePrefix != nil || !strings.HasPrefix(string(inventory.StorageID), string(extid.Bucket)+"_") {
		return
	}
	s.app.note(s.command, "grouped totals of "+printable(label)+" need an inventory analysis of the inventory now in use",
		step{"to store its totals", s.app.commandLine(programName+" inventory analyze", label)})
}

func (a *app) newInventoryImport() *cobra.Command {
	var (
		noUse        bool
		noWait       bool
		digest       string
		reportFormat string
		options      []string
	)
	command := &cobra.Command{
		Use:   "import STORAGE LOCATION",
		Short: "Import a listing or a provider's report into the record",
		Args:  operands([]string{"STORAGE", "LOCATION"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&noUse, "no-use", false, "Record it without putting it in use")
	stringFlag(command, &digest, "expected-digest", "", "DIGEST", "Refuse a listing whose manifest is not sha256:…")
	wordFlag(command, &reportFormat, "format", "FORMAT", reportFormatNames(), "Convert a provider report and import it")
	arrayFlag(command, &options, "option", "", formKeyValue, "Pass a format-specific option with --format")
	command.Flags().BoolVar(&noWait, "no-wait", false, "Do not wait for a server-side report conversion; needs --format and --endpoint")

	command.RunE = func(command *cobra.Command, args []string) error {
		if reportFormat == "" {
			if len(options) > 0 {
				return mistake("--option needs --format")
			}
			if noWait {
				return mistake("--no-wait needs --format")
			}
			storage, err := inventoryStorageOperand(a.host, args[0])
			if err != nil {
				return err
			}
			location, remote, err := importLocation(a.host, args[1])
			if err != nil {
				return err
			}
			imported := listingImport{typed: args[1], location: location, digest: digest}
			if noUse {
				imported.use = new(false)
			}

			return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
				storage, err := s.inventoryStorageName(ctx, storage)
				if err != nil {
					return err
				}
				send := s.importFolder
				if remote {
					send = s.importAddress
				}
				recorded, body, err := send(ctx, storage, imported)
				if err != nil {
					return err
				}
				// A folder is recorded anew each time: created is false there when the
				// commit was sent again after its answer was lost.
				repeat := remote && !recorded.Created
				if err := s.writeRecordedInventory(ctx, command, body, recorded.Inventory, !noUse && !repeat); err != nil || !repeat {
					return err
				}
				s.noteRepeatedImport(ctx, command, recorded.Inventory)
				return nil
			})
		}

		if command.Flags().Changed("expected-digest") {
			return mistake("--expected-digest cannot be used with --format")
		}
		if noWait && a.endpointValue(command) == "" {
			return mistake("--no-wait needs a server (--endpoint)")
		}
		format, _ := storage.LookupReportFormat(reportFormat) // one of the catalog, as the flag takes no other
		parsedOptions, err := parseReportOptions(format, options)
		if err != nil {
			return err
		}
		storageOperand, err := inventoryStorageOperand(a.host, args[0])
		if err != nil {
			return err
		}
		location, remote, err := reportImportLocation(a.host, args[1])
		if err != nil {
			return err
		}
		reportArgs := reportImportArgs{
			format:  format,
			typed:   args[1],
			loc:     location,
			remote:  remote,
			options: parsedOptions,
			noUse:   noUse,
			noWait:  noWait,
		}
		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			name, err := s.inventoryStorageName(ctx, storageOperand)
			if err != nil {
				return err
			}
			return s.importReport(ctx, command, name, reportArgs)
		})
	}

	return command
}

// listingImport is the listing that inventory import names: its LOCATION as
// typed, and as importLocation reads it. An empty digest takes any manifest; a
// nil use puts the listing in use.
type listingImport struct {
	typed, location, digest string
	use                     *bool
}

// importAddress names a listing in an object store to the server, which reads
// it there.
func (s *session) importAddress(ctx context.Context, name string, imported listingImport) (*apiv1.CreateInventoryResult, []byte, error) {
	request := apiv1.CommitInventoryRequest{Location: &imported.location, Use: imported.use}
	if imported.digest != "" {
		request.ManifestDigest = &imported.digest
	}
	response, err := s.client.CommitInventoryWithResponse(ctx, name, request)
	if err != nil {
		return nil, nil, s.addressRefused(ctx, err, imported)
	}
	committed, body, err := s.commitListing(ctx, response, name)
	if err != nil {
		return nil, nil, s.addressRefused(ctx, err, imported)
	}
	return committed, body, nil
}

// addressRefused is err, the refusal of the listing at an address, with the
// words and steps that name the address.
func (s *session) addressRefused(ctx context.Context, err error, imported listingImport) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}
	details := failureDetails(failure.Details())
	location := displayWord(imported.typed)
	copied := step{"to import a copy", "download the listing and give its folder"}
	switch details.text("reason") {
	case storage.ReasonLocationNotAllowed:
		serve := s.app.commandLine(programName+" serve", "--allow-import-from", location)
		return explained(failure, failureText{
			sentence: "this server does not read listings at " + location,
			steps:    []step{{"to let it read there", "start the server with " + serve}, copied},
		})
	case storage.ReasonClientReader:
		return explained(failure, failureText{
			sentence: location + " is in " + s.storageLabel(ctx, details.text("storage_id")) + ", which only the client reads",
			steps:    []step{copied},
		})
	case string(storage.InventoryLocationUnreadable):
		return explained(failure, failureText{
			sentence: failure.Message(),
			steps:    []step{{"to let the server read it", "give the server's account read access to " + location}},
		})
	}
	return err
}

// importFolder sends the listing in a folder of this machine to the server,
// which keeps a copy.
func (s *session) importFolder(ctx context.Context, name string, imported listingImport) (*apiv1.CreateInventoryResult, []byte, error) {
	offered, err := s.listingDropOffs(ctx, "it takes no listing")
	if err != nil {
		return nil, nil, err
	}
	named, err := s.getStorage(ctx, name)
	if err != nil {
		return nil, nil, err
	}

	shown, place := imported.shown()
	refuse := func(reason storage.InvalidInventoryReason, sentence string) error {
		return newFailure(apierr.CodeInvalidInventory, map[string]any{"storage_id": string(named.ID), "location": place, "reason": string(reason)}, printable(sentence))
	}
	unreadable := func(err error) error {
		return refuse(storage.InventoryLocationUnreadable, shown+" cannot be read: "+systemReason(err))
	}
	folder, err := localfs.OpenUnlinkedFolder(ctx, imported.location)
	if err != nil {
		return nil, nil, unreadable(err)
	}
	listing, err := swathlist.HoldListing(folder)
	if missing, ok := errors.AsType[*swathlist.NoListingError](err); ok {
		return nil, nil, refuse(storage.InventoryNotAListing, shown+" holds no listing: "+missing.Found)
	}
	if err != nil {
		return nil, nil, unreadable(err)
	}
	defer listing.Close()
	if found := storage.ManifestDigest(listing.ManifestSHA256); imported.digest != "" && imported.digest != found {
		return nil, nil, refuse(storage.InventoryDigestMismatch, fmt.Sprintf("the manifest at %s has the digest %s, not %s", shown, found, imported.digest))
	}
	sent := sentListing{origin: apiv1.DropOffOriginImported, importedFrom: &imported.location, use: imported.use}
	return s.sendHeld(ctx, string(named.ID), cmp.Or(slugText(*named), string(named.ID)), listing, offered, sent)
}

// shown is how a refusal names the folder, and its place in the details. A
// word that can hold a password is not echoed.
func (imported listingImport) shown() (name, place string) {
	if _, kept := redacted(imported.typed); kept != len(imported.typed) || importNetworkPathWithPassword(imported.typed) {
		return "the location", "[redacted]"
	}
	return imported.typed, imported.location
}

// writeRecordedInventory prints the inventory of a commit that ended, in body as
// -o json prints it, and whether it was put in use. A failed use exits 1
// (errReported), and so does a commit that was stopped. A use asked for but not
// tried is only noted.
func (s *session) writeRecordedInventory(ctx context.Context, command *cobra.Command, body []byte, inventory apiv1.Inventory, use bool) error {
	a := s.app
	writer := command.OutOrStdout()
	var err error
	switch a.format {
	case formatJSON:
		err = writeJSON(writer, body)
	case formatTSV:
		err = s.writeInventoryListRow(ctx, writer, inventory)
	default:
		line := inventoryLine(inventory, s.onDisk(ctx, inventory.StorageID))
		if inventory.ScopePrefix != nil {
			slug := s.displayInventoryStorage(ctx, inventory.StorageID)
			line += ", of " + printableTarget(slug+":"+*inventory.ScopePrefix)
		}
		if _, err = fmt.Fprintln(writer, line); err == nil {
			err = writeDeletedLine(writer, "", inventory)
		}
		if err == nil {
			err = writeFields(writer, inventoryDetailFields(ctx, s, inventory, false))
		}
	}
	if err != nil {
		return err
	}
	if inventory.Status != apiv1.InventoryStatusCompleted {
		if a.format == formatTable {
			return s.reportListingEnd(ctx, inventory, s.storageLabel(ctx, inventory.StorageID))
		}
		return errReported
	}
	s.noteInventoryLeftOut(ctx, inventory)
	s.noteStorageMatch(ctx, command, inventory)
	if inventory.UseError == nil {
		if use && !inventory.InUse && a.format != formatJSON && a.format != formatTSV {
			kept := " has a newer listing in use"
			if inventory.ScopePrefix != nil {
				kept = " has a listing of the whole storage in use"
			}
			slug := s.displayInventoryStorage(ctx, inventory.StorageID)
			a.note(command, inventory.ID+" was not put in use: "+slug+kept,
				step{"to browse it", s.app.commandLine("varve inventory use", inventory.ID)})
		}
		return nil
	}
	if a.format != formatJSON && a.format != formatTSV {
		failure := s.notPutInUse(ctx, inventory, s.storageLabel(ctx, inventory.StorageID))
		a.writeDiagnostic(command.ErrOrStderr(), "error", false, "", failure, nil, nil)
	}
	return errReported
}

// noteRepeatedImport notes that inventory was imported before, and whether it is
// in use. A repeat puts nothing in use, so why it is not is known only of a
// newer listing that is.
func (s *session) noteRepeatedImport(ctx context.Context, command *cobra.Command, inventory apiv1.Inventory) {
	if s.app.format != formatTable {
		return
	}
	if inventory.InUse {
		s.app.note(command, inventory.ID+" is already imported and in use; nothing changed")
		return
	}
	kept := ""
	if named, err := s.getStorage(ctx, inventory.StorageID); err == nil && inventory.Result != nil {
		if used, _, _ := s.inventoryCurrentThrough(ctx, *named); used.After(inventory.Result.CurrentThrough.Time) {
			kept = ": " + s.displayInventoryStorage(ctx, inventory.StorageID) + " has a newer listing in use"
		}
	}
	s.app.note(command, inventory.ID+" is already imported but not in use"+kept+"; nothing changed",
		step{"to browse it", s.app.commandLine("varve inventory use", inventory.ID)})
}

// importNetworkPathWithPassword recognizes the scheme-less location
// spellings whose user information can lose its delimiters during cleaning.
func importNetworkPathWithPassword(word string) bool {
	return (strings.HasPrefix(word, "//") || strings.HasPrefix(word, `\\`)) && strings.Contains(word, "@")
}

// importLocation is LOCATION as inventory import reads it. A word that begins
// s3://, gs:// or az:// is remote, an address exactly as typed. Any other is a
// path on this machine, made absolute.
func importLocation(h host, word string) (location string, remote bool, err error) {
	if err := h.grammar().refuseSignature(word); err != nil {
		return "", false, err
	}

	for _, scheme := range []string{"s3://", "gs://", "az://"} {
		if strings.HasPrefix(word, scheme) {
			return word, true, nil
		}
	}

	location, err = serverPath(h, "LOCATION", word)
	return location, false, err
}

func (a *app) newInventoryResume() *cobra.Command {
	var noWait bool
	command := &cobra.Command{
		Use:   "resume INVENTORY",
		Short: "Carry on a listing that was interrupted",
		Args:  operands([]string{"INVENTORY"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&noWait, "no-wait", false, "Do not wait for the listing; needs a server")

	command.RunE = func(command *cobra.Command, args []string) error {
		if noWait && a.endpointValue(command) == "" {
			return mistake("--no-wait needs a server (--endpoint)")
		}
		id, err := inventoryOperand(args[0])
		if err != nil {
			return err
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			response, err := s.client.ResumeInventoryWithResponse(ctx, id)
			if isCode(err, apierr.Code("INVENTORY_NOT_RESUMABLE")) && a.format != formatJSON {
				return s.explainNotResumable(ctx, err, id)
			}
			if err != nil {
				return err
			}
			resumed, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			inventory := resumed.Inventory
			s.noteListingUse(ctx, inventory)

			stdout := command.OutOrStdout()
			receipt := "Resumed " + inventory.ID
			if !noWait {
				return s.waitListingReceipt(ctx, stdout, response.Body, inventory, receipt)
			}

			switch a.format {
			case formatTSV:
				return s.writeInventoryListRow(ctx, stdout, inventory)
			case formatJSON:
				return writeJSON(stdout, response.Body)
			}
			if _, err := fmt.Fprintln(stdout, receipt); err != nil {
				return err
			}
			return s.writeListingReceipt(ctx, stdout, nil, inventory)
		})
	}

	return command
}

// writeListingReceipt writes the inventory started or settled by create or resume.
func (s *session) writeListingReceipt(ctx context.Context, writer io.Writer, body []byte, inventory apiv1.Inventory) error {
	if err := s.writeInventoryLine(ctx, writer, body, inventory); err != nil {
		return err
	}
	s.noteInventoryUnreadEntries(inventory)
	return nil
}

// writeInventoryLine writes an answer that is one inventory: the body as
// it came with -o json, otherwise the inventory's line and that of the
// inventories deleted when it was recorded.
func (s *session) writeInventoryLine(ctx context.Context, writer io.Writer, body []byte, inventory apiv1.Inventory) error {
	if s.app.format == formatJSON {
		return writeJSON(writer, body)
	}

	if _, err := fmt.Fprintln(writer, inventoryLine(inventory, s.onDisk(ctx, inventory.StorageID))); err != nil {
		return err
	}
	return writeDeletedLine(writer, "", inventory)
}

// explainNotResumable prints INVENTORY_NOT_RESUMABLE by the table of
// errors: its details name no storage, so the step's slug comes from a
// read of the inventory; when that read is not answered, the step names
// SLUG.
func (s *session) explainNotResumable(ctx context.Context, err error, id string) error {
	var failure *apierr.Error
	if !errors.As(err, &failure) {
		return err
	}

	details := failureDetails(failure.Details())
	reason := map[string]string{
		"status":            "it is " + details.text("status"),
		"workspace_missing": "its files are gone",
		"report_conversion": "report conversions cannot be resumed",
	}[details.text("reason")]
	if details.text("reason") == "committed_listing" {
		return explained(failure, failureText{sentence: id + " cannot be resumed: its listing was sent or imported; run that command again"})
	}
	if reason == "" {
		return err
	}

	slug := "SLUG"
	if response, readErr := s.client.GetInventoryWithResponse(ctx, id, nil); readErr == nil && response.JSON200 != nil {
		slug = s.storageLabel(ctx, response.JSON200.StorageID)
	}

	return explained(failure, failureText{
		sentence: id + " cannot be resumed: " + reason,
		steps:    []step{{"to list the storage anew", s.app.commandLine(programName+" inventory create", slug)}},
	})
}
