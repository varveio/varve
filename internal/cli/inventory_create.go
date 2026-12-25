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
)

// The commands that start, attach or carry on a listing: create and
// resume wait for it unless --no-wait is given
// (api/v1/spec/cli/waiting-for-a-listing.md); import attaches one that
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
			response, err := s.client.CreateInventoryWithResponse(ctx, storage, body)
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
				if a.format == formatTSV {
					return s.writeInventoryListRow(ctx, command.OutOrStdout(), started.Inventory)
				}
				return s.writeListingReceipt(command.OutOrStdout(), response.Body, started.Inventory)
			}
			if err := s.waitListingReceipt(ctx, command.OutOrStdout(), response.Body, started.Inventory, ""); err != nil {
				return err
			}
			s.noteInventoryRetention(ctx, started.Inventory)
			return nil
		})
	}

	return command
}

func (s *session) noteInventoryRetention(ctx context.Context, inventory apiv1.Inventory) {
	if s.app.format != formatTable || inventory.Ownership != apiv1.InventoryOwnershipManaged || inventory.ScopePrefix != nil {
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
// in place of its inventory.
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
	s.noteFiguresToCount(ended, slug)
	return s.reportListingEnd(ended, slug)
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
		Short: "Attach a listing that was made elsewhere",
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
		location, err := importLocation(a.host, args[1])
		if err != nil {
			return err
		}
		body := apiv1.ImportInventoryRequest{Location: location}
		if noUse {
			use := false
			body.Use = &use
		}
		if command.Flags().Changed("expected-digest") {
			body.ExpectedManifestDigest = &digest
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			storage, err := s.inventoryStorageName(ctx, storage)
			if err != nil {
				return err
			}
			response, err := s.client.ImportInventoryWithResponse(ctx, storage, body)
			if err != nil {
				return hideTypedLocation(a.host, err, args[1], location)
			}
			imported := response.JSON201
			if imported == nil {
				imported = response.JSON200
			}
			if _, err := answered(imported, response.Status()); err != nil {
				return err
			}

			inventory := imported.Inventory
			writer := command.OutOrStdout()
			switch a.format {
			case formatJSON:
				err = writeJSON(writer, response.Body)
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
				if !noUse && inventory.ScopePrefix != nil && !inventory.InUse && a.format != formatJSON && a.format != formatTSV {
					slug := s.displayInventoryStorage(ctx, inventory.StorageID)
					a.note(command, inventory.ID+" was not put in use: "+slug+" has a listing of the whole storage in use",
						step{"to browse it", s.app.commandLine("varve inventory use", inventory.ID)})
				}
				return nil
			}
			if a.format != formatJSON && a.format != formatTSV {
				failure := failureText{sentence: inventory.ID + " was not put in use: " + inventory.UseError.Message}
				if inventory.UseError.Code == "INVENTORY_NOT_USABLE" && inventory.UseError.Details["reason"] == "not_one_filesystem" {
					failure.steps = oneFilesystemStep(s.app.host, s.storageLabel(ctx, inventory.StorageID))
				}
				a.writeDiagnostic(command.ErrOrStderr(), "error", false, "", failure, nil, nil)
			}
			return errReported
		})
	}

	return command
}

// hideTypedLocation applies import's privacy rule when path cleaning can
// erase the delimiters that identify user information in the typed location.
func hideTypedLocation(h host, err error, typed, sent string) error {
	_, kept := redacted(typed)
	if kept == len(typed) && !importNetworkPathWithPassword(typed) {
		return err
	}

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidInventory {
		return err
	}

	details := failure.Details()
	sentence := failure.Message()
	if canonical, ok := details["location"].(string); ok && canonical != "" {
		sentence = strings.ReplaceAll(sentence, canonical, "the location")
	}
	sentence = strings.ReplaceAll(sentence, sent, "the location")
	if _, ok := details["location"]; ok {
		details["location"] = "[redacted]"
	}

	hidden := apierr.New(failure.Code(), sentence, details).WithHTTPStatus(failure.HTTPStatus())
	if id := failure.RequestID(); id != nil {
		hidden = hidden.WithRequestID(*id)
	}

	return explained(hidden, failureText{sentence: sentence, steps: importAgainSteps(h, details)})
}

// importNetworkPathWithPassword recognizes the scheme-less location
// spellings whose user information can lose its delimiters during cleaning.
func importNetworkPathWithPassword(word string) bool {
	return (strings.HasPrefix(word, "//") || strings.HasPrefix(word, `\\`)) && strings.Contains(word, "@")
}

// importLocation is LOCATION as importInventory takes it: a word that
// begins s3://, gs:// or az:// exactly as typed; any other word as a path
// on the server's machine, made absolute as a PATH is.
func importLocation(h host, word string) (string, error) {
	if err := h.grammar().refuseSignature(word); err != nil {
		return "", err
	}

	for _, scheme := range []string{"s3://", "gs://", "az://"} {
		if strings.HasPrefix(word, scheme) {
			return word, nil
		}
	}

	return serverPath(h, "LOCATION", word)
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
