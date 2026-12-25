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
// (api/v1/spec/cli/waiting-for-a-listing.md); import takes one that
// is complete already.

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
			if reader, err := s.listsOnClient(ctx, storage, anonymous); err != nil || reader != nil {
				if err != nil {
					return err
				}
				inventory, body, err := s.listOnClient(ctx, reader, noWait)
				s.noteClientRead(reader, err)
				if err != nil {
					return err
				}
				return s.waitListingReceipt(ctx, command.OutOrStdout(), body, inventory, "")
			}
			started, answer, err := s.createInventory(ctx, storage, body)
			if err != nil {
				return err
			}
			s.noteListingUse(ctx, started.Inventory)

			if noWait {
				if a.format == formatTSV {
					return s.writeInventoryListRow(ctx, command.OutOrStdout(), started.Inventory)
				}
				return s.writeListingReceipt(command.OutOrStdout(), answer, started.Inventory)
			}
			if err := s.waitListingReceipt(ctx, command.OutOrStdout(), answer, started.Inventory, ""); err != nil {
				return err
			}
			s.noteInventoryRetention(ctx, started.Inventory)
			return nil
		})
	}

	return command
}

// createInventory has the server start or join a listing of the storage name,
// and returns its answer, decoded and as it came.
func (s *session) createInventory(ctx context.Context, name string, request apiv1.CreateInventoryRequest) (*apiv1.CreateInventoryResult, []byte, error) {
	response, err := s.client.CreateInventoryWithResponse(ctx, name, request)
	if err != nil {
		return nil, nil, err
	}
	started := response.JSON201
	if started == nil {
		started = response.JSON200
	}
	if _, err := answered(started, response.Status()); err != nil {
		return nil, nil, err
	}
	return started, response.Body, nil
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
// sent, which has ended.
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
	if err := s.writeListingReceipt(writer, nil, ended); err != nil {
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
		noUse  bool
		digest string
	)
	command := &cobra.Command{
		Use:   "import STORAGE LOCATION",
		Short: "Import a Swath listing into the record",
		Args:  operands([]string{"STORAGE", "LOCATION"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&noUse, "no-use", false, "Record it without putting it in use")
	stringFlag(command, &digest, "expected-digest", "", "DIGEST", "Refuse a listing whose manifest is not sha256:…")

	command.RunE = func(command *cobra.Command, args []string) error {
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
			return s.writeRecordedInventory(ctx, command, body, recorded.Inventory, !noUse)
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
	return committedInventory(response)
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

// writeRecordedInventory prints the inventory that commitInventory answered in
// body, and whether it was put in use. A failed use exits 1 (errReported). A
// use asked for but not tried is only noted.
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
		line := inventoryLine(inventory)
		if inventory.ScopePrefix != nil {
			slug := s.displayInventoryStorage(ctx, inventory.StorageID)
			line += ", of " + printableTarget(slug+":"+*inventory.ScopePrefix)
		}
		if _, err = fmt.Fprintln(writer, line); err == nil {
			err = writeFields(writer, inventoryDetailFields(ctx, s, inventory, false))
		}
	}
	if err != nil {
		return err
	}
	s.noteInventoryLeftOut(ctx, inventory)
	s.noteStorageMatch(ctx, command, inventory)
	if inventory.UseError == nil {
		if use && inventory.ScopePrefix != nil && !inventory.InUse && a.format != formatJSON && a.format != formatTSV {
			slug := s.displayInventoryStorage(ctx, inventory.StorageID)
			a.note(command, inventory.ID+" was not put in use: "+slug+" has a listing of the whole storage in use",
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
			return s.writeListingReceipt(stdout, nil, inventory)
		})
	}

	return command
}

// writeListingReceipt writes the inventory started or settled by create or resume.
func (s *session) writeListingReceipt(writer io.Writer, body []byte, inventory apiv1.Inventory) error {
	if err := s.writeInventoryLine(writer, body, inventory); err != nil {
		return err
	}
	s.noteInventoryUnreadEntries(inventory)
	return nil
}

// writeInventoryLine writes an answer that is one inventory: the body as
// it came with -o json, otherwise the inventory's line.
func (s *session) writeInventoryLine(writer io.Writer, body []byte, inventory apiv1.Inventory) error {
	if s.app.format == formatJSON {
		return writeJSON(writer, body)
	}

	_, err := fmt.Fprintln(writer, inventoryLine(inventory))
	return err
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
	}[details.text("reason")]
	if reason == "" {
		return err
	}

	slug := "SLUG"
	if response, readErr := s.client.GetInventoryWithResponse(ctx, id); readErr == nil && response.JSON200 != nil {
		slug = s.storageLabel(ctx, response.JSON200.StorageID)
	}

	return explained(failure, failureText{
		sentence: id + " cannot be resumed: " + reason,
		steps:    []step{{"to list the storage anew", s.app.commandLine(programName+" inventory create", slug)}},
	})
}
