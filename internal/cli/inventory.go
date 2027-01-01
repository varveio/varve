// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
)

func (a *app) newInventoryGroup() *cobra.Command {
	return groupCommand("inventory COMMAND", "List a whole storage, or attach a listing made elsewhere",
		a.newInventoryCreate(),
		a.newInventoryImport(),
		a.newInventoryList(),
		a.newInventoryShow(),
		a.newInventoryUse(),
		a.newInventoryAnalyze(),
		a.newInventoryCancel(),
		a.newInventoryResume(),
		a.newInventoryRemove(),
	)
}

// inventoryOperand reads an INVENTORY operand: an inventory has no slug,
// so it is named by its ID alone, of the type inv_, in either letter case
// as InventoryID reads it. It returns the ID's canonical spelling, which is
// what the request sends.
func inventoryOperand(word string) (string, error) {
	id, err := extid.ParseInventoryID(word)
	if err != nil {
		return "", mistakef("%q is not an INVENTORY (inv_…)", displayOperand(word))
	}

	return id.String(), nil
}

// lastAnswer is the last answer about an inventory as it came: ended, the
// last getInventory a wait asked, or first when the wait asked none.
func lastAnswer(first, ended []byte) []byte {
	if ended == nil {
		return first
	}

	return ended
}

// inventoryColumns are the columns of inventory list. STORAGE is, in a
// table, the slug of the storage listed; PREFIX is the folder a listing of
// one prefix lists, empty in a table for a listing of the whole storage.
// The size columns are headed for list (figureColumns); tsv has
// result.size_bytes alone.
func inventoryColumns(ctx context.Context, s *session, list listFigures) []column[apiv1.Inventory] {
	now := s.app.now()
	bounded := func(v apiv1.Inventory) bool {
		return inventoryResultIsLowerBound(v.Result)
	}
	size, other := figureColumns(list, func(v apiv1.Inventory) bool { return s.onDisk(ctx, v.StorageID) },
		func(v apiv1.Inventory) (*int64, *int64, bool) {
			if v.Result == nil {
				return nil, nil, false
			}
			return v.Result.SizeBytes, v.Result.AllocatedBytes, bounded(v)
		})
	size.tsvNames = []string{"result.size_bytes"}
	other.tsvNames, other.tsv = nil, func(apiv1.Inventory) []string { return nil }

	return []column[apiv1.Inventory]{
		textColumn("ID", "id", everywhere,
			func(v apiv1.Inventory) string { return v.ID },
			func(v apiv1.Inventory) any { return v.ID }),
		textColumn("STORAGE", "storage_id", everywhere,
			func(v apiv1.Inventory) string { return s.displayInventoryStorage(ctx, v.StorageID) },
			func(v apiv1.Inventory) any { return v.StorageID }),
		textColumn("PREFIX", "scope_prefix", everywhere,
			func(v apiv1.Inventory) string { return cellText(v.ScopePrefix) },
			func(v apiv1.Inventory) any { return v.ScopePrefix }),
		textColumn("STATUS", "status", everywhere,
			func(v apiv1.Inventory) string { return string(v.Status) },
			func(v apiv1.Inventory) any { return string(v.Status) }),
		textColumn("ORIGIN", "origin", everywhere,
			func(v apiv1.Inventory) string { return string(v.Origin) },
			func(v apiv1.Inventory) any { return string(v.Origin) }),
		textColumn("IN-USE", "in_use", everywhere,
			func(v apiv1.Inventory) string { return yesOrEmpty(v.InUse) },
			func(v apiv1.Inventory) any { return v.InUse }),
		textColumn("FILES", "result.file_count", everywhere,
			func(v apiv1.Inventory) string { return countCell(resultCount(v.Result), bounded(v)) },
			func(v apiv1.Inventory) any { return resultCount(v.Result) }),
		size,
		other,
		textColumn("ENDED", "finished_at", everywhere,
			func(v apiv1.Inventory) string { return endedCell(now, v.FinishedAt) },
			func(v apiv1.Inventory) any { return v.FinishedAt }),
		textColumn("COVERAGE", "result.coverage", wideOnly,
			func(v apiv1.Inventory) string { return cellText(resultCoverage(v.Result)) },
			func(v apiv1.Inventory) any { return resultCoverage(v.Result) }),
		textColumn("CREATED", "created_at", wideOnly,
			func(v apiv1.Inventory) string { return age(now, v.CreatedAt) },
			func(v apiv1.Inventory) any { return v.CreatedAt }),
		textColumn("LOCATION", "location", wideOnly,
			func(v apiv1.Inventory) string { return cellText(v.Location) },
			func(v apiv1.Inventory) any { return v.Location }),
		resultLeftOutColumn("UNSIZED", "result.unsized_files", false),
		resultLeftOutColumn("UNMEASURED", "result.unmeasured_entries", true),
	}
}

// resultLeftOutColumn is a tsv column of what a result's sizes leave out,
// `\N` without a result.
func resultLeftOutColumn(header, name string, unmeasured bool) column[apiv1.Inventory] {
	c := valueColumn(header, name, func(v apiv1.Inventory) any { return resultLeftOut(v.Result, unmeasured) })
	c.show = tsvOnly
	return c
}

// resultLeftOut is a result's unsized files, or its unmeasured entries,
// nil without a result, and for unsized files where its lengths are not
// summed yet.
func resultLeftOut(result *apiv1.InventoryResult, unmeasured bool) *int64 {
	switch {
	case result == nil:
		return nil
	case unmeasured:
		return &result.UnmeasuredEntries
	}
	return result.UnsizedFiles
}

// knownUnsized is the files a result's size leaves out, 0 where its
// lengths are not summed yet: its size is then unknown, and no count
// says what it leaves out.
func knownUnsized(result *apiv1.InventoryResult) int64 {
	if result.UnsizedFiles == nil {
		return 0
	}
	return *result.UnsizedFiles
}

func yesOrEmpty(value bool) string {
	if value {
		return "yes"
	}

	return ""
}

// endedCell is when an inventory ended, as an age; empty while it is
// active.
func endedCell(now time.Time, at *apiv1.Timestamp) string {
	if at == nil {
		return ""
	}

	return age(now, *at)
}

func resultCount(result *apiv1.InventoryResult) *int64 {
	if result == nil {
		return nil
	}

	return &result.FileCount
}

func resultCoverage(result *apiv1.InventoryResult) *string {
	if result == nil {
		return nil
	}
	coverage := string(result.Coverage)

	return &coverage
}

func (a *app) newInventoryList() *cobra.Command {
	var (
		statuses []string
		paging   pageFlags
	)
	command := &cobra.Command{
		Use:   "list [STORAGE]",
		Short: "List inventories, of one storage or of all",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	arrayFlag(command, &statuses, "status", "", "STATUS", "Only: pending, running, canceling, completed, failed, canceled or interrupted; given more than once, any of them")
	paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (rules{excludes: [][2]string{{"limit", "all"}}}).check(command); err != nil {
			return err
		}
		params := apiv1.ListInventoriesParams{Limit: paging.limitValue()}
		if len(args) == 1 {
			storage, err := inventoryStorageOperand(a.host, args[0])
			if err != nil {
				return err
			}
			params.Storage = &storage
		}
		if len(statuses) > 0 {
			values := make(apiv1.InventoryStatusParam, len(statuses))
			for i, status := range statuses {
				values[i] = apiv1.InventoryStatus(status)
			}
			params.Status = &values
		}

		return a.run(command, readRecord, pagesLimit(paging.all, thingLimit), func(ctx context.Context, s *session) error {
			hintStorage := "STORAGE"
			if params.Storage != nil {
				storage, err := s.inventoryStorageName(ctx, *params.Storage)
				if err != nil {
					return err
				}
				params.Storage = &storage
				if shown, kept := redacted(storage); kept == len(storage) {
					if word, ok := typedWord(shown, a.windows); ok {
						hintStorage = word
					}
				}
			}
			stream := newRowStream(a, command, paging.all, inventoryColumns(ctx, s, listFigures{}))
			defer stream.end()

			result, err := readEachPage[apiv1.Inventory](paging.all, func(cursor *string) ([]byte, error) {
				params.Cursor = cursor
				response, err := s.client.ListInventoriesWithResponse(ctx, &params)
				if err != nil {
					return nil, err
				}
				if _, err := answered(response.JSON200, response.Status()); err != nil {
					return nil, err
				}
				return response.Body, nil
			}, stream.page)
			if err != nil {
				return err
			}
			list := figuresOfRows(ctx, s, result.items, func(v apiv1.Inventory) string { return v.StorageID })
			list.wide = a.format == formatWide
			stream.columns = inventoryColumns(ctx, s, list)
			if err := stream.print(result); err != nil {
				return err
			}
			list.note(a, command)
			shownSizes := shownSizeColumns(a.format, stream.columns)
			var leftOut rowsLeftOut
			for _, item := range result.items {
				if item.Result != nil {
					leftOut.countShown(shownSizes, list, s.onDisk(ctx, item.StorageID), knownUnsized(item.Result), item.Result.UnmeasuredEntries)
				}
			}
			s.noteRowsLeftOut(leftOut)
			if len(result.items) == 0 && result.info().nextCursor == nil {
				a.note(command, "no inventories",
					step{"to request one", "varve inventory create " + hintStorage},
					step{"to import one", "varve inventory import " + hintStorage + " LOCATION"})
			}
			return nil
		})
	}

	return command
}

func (a *app) newInventoryShow() *cobra.Command {
	var wait bool
	command := &cobra.Command{
		Use:   "show INVENTORY",
		Short: "Show one inventory",
		Args:  operands([]string{"INVENTORY"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	command.Flags().BoolVar(&wait, "wait", false, "Wait until its listing has ended")

	command.RunE = func(command *cobra.Command, args []string) error {
		id, err := inventoryOperand(args[0])
		if err != nil {
			return err
		}
		limit := thingLimit
		if wait {
			limit = 0
		}

		return a.run(command, readRecord, limit, func(ctx context.Context, s *session) error {
			response, err := s.client.GetInventoryWithResponse(ctx, id, nil)
			if err != nil {
				return err
			}
			shown, err := answered(response.JSON200, response.Status())
			if err != nil {
				return err
			}
			if !wait {
				err := s.writeInventory(ctx, command.OutOrStdout(), response.Body, *shown)
				if err == nil {
					s.noteStorageMatch(ctx, command, *shown)
				}
				return err
			}

			ended, endedBody, err := s.waitListing(ctx, *shown, s.displayInventoryStorage(ctx, shown.StorageID))
			if err != nil {
				return err
			}
			if err := s.writeInventory(ctx, command.OutOrStdout(), lastAnswer(response.Body, endedBody), ended); err != nil {
				return err
			}
			s.noteStorageMatch(ctx, command, ended)
			return listingEnd(ended)
		})
	}

	return command
}

// writeInventory writes one inventory: body, the answer as it came, with
// -o json; otherwise its lines.
func (s *session) writeInventory(ctx context.Context, writer io.Writer, body []byte, inventory apiv1.Inventory) error {
	if s.app.format == formatJSON {
		return writeJSON(writer, body)
	}

	if s.app.format == formatTSV {
		return s.writeInventoryListRow(ctx, writer, inventory)
	}

	if err := writeFields(writer, inventoryFields(ctx, s, inventory)); err != nil {
		return err
	}
	s.noteInventoryLeftOut(ctx, inventory)
	s.noteInventoryUnreadEntries(inventory)
	return nil
}

// noteInventoryLeftOut writes the note of what the Size and On disk of a
// completed inventory's result leave out (noteMeasureLeftOut), under the
// storage or the prefix it lists.
func (s *session) noteInventoryLeftOut(ctx context.Context, inventory apiv1.Inventory) {
	result := inventory.Result
	if result == nil {
		return
	}

	listed := s.displayInventoryStorage(ctx, inventory.StorageID) + ":"
	if inventory.ScopePrefix != nil {
		listed += *inventory.ScopePrefix
	}
	s.noteMeasureLeftOut(printableTarget(listed), knownUnsized(result), result.UnmeasuredEntries, s.onDisk(ctx, inventory.StorageID))
}

// noteStorageMatch writes, for an inventory whose listing was matched to
// its Bucket by name, the note inventory import and inventory show print
// after the inventory; nothing with -o json, whose answer carries
// storage_match.
func (s *session) noteStorageMatch(ctx context.Context, command *cobra.Command, inventory apiv1.Inventory) {
	if s.app.format == formatJSON || s.app.format == formatTSV {
		return
	}
	if inventory.StorageMatch == nil || *inventory.StorageMatch != apiv1.StorageMatchNameOnly {
		return
	}

	slug := s.displayInventoryStorage(ctx, inventory.StorageID)
	s.app.note(command, "this listing does not record which S3 partition or endpoint it was made against; it was matched to "+slug+" by name")
}

func (s *session) displayInventoryStorage(ctx context.Context, id string) string {
	return s.storageLabel(ctx, id)
}

// inventoryFields are the lines of inventory show, in the contract's
// order. A line whose value is null is left out.
func inventoryFields(ctx context.Context, s *session, inventory apiv1.Inventory) []field {
	return inventoryDetailFields(ctx, s, inventory, true)
}

func inventoryDetailFields(ctx context.Context, s *session, inventory apiv1.Inventory, showListingFacts bool) []field {
	slug := s.displayInventoryStorage(ctx, inventory.StorageID)
	disk := s.onDisk(ctx, inventory.StorageID)
	lines := []field{
		{"ID", printable(inventory.ID)},
		{"Storage", printable(slug)},
	}
	if inventory.ScopePrefix != nil {
		lines = append(lines, field{"Prefix", printableTarget(slug + ":" + *inventory.ScopePrefix)})
	}
	lines = append(lines,
		field{"Origin", printable(string(inventory.Origin))},
		field{"Files kept", printable(strings.ReplaceAll(string(inventory.FilesKept), "_", " "))},
	)
	if inventory.ImportedFrom != nil {
		lines = append(lines, field{"Imported from", printable(*inventory.ImportedFrom)})
	}
	lines = append(lines,
		field{"Refreshable", yesNo(inventory.Refreshable)},
		field{"Status", printable(string(inventory.Status))},
		field{"In use", yesNo(inventory.InUse)},
	)
	if inventory.Location != nil {
		lines = append(lines, field{"Location", printable(*inventory.Location)})
	}
	if showListingFacts && inventory.Anonymous {
		lines = append(lines, field{"Access", "anonymous"})
	}
	if inventory.Attempt != nil {
		lines = append(lines, field{"Attempt", fmt.Sprint(*inventory.Attempt)})
	}
	lines = append(lines, field{"Created", lineTime(inventory.CreatedAt)})
	if inventory.FinishedAt != nil {
		lines = append(lines, field{"Ended", lineTime(*inventory.FinishedAt)})
	}
	if showListingFacts && inventory.CancelRequestedAt != nil {
		lines = append(lines, field{"Stop requested", lineTime(*inventory.CancelRequestedAt)})
	}
	if progress := inventory.Progress; progress != nil {
		figure := formatBytes(progress.SizeBytes)
		if disk {
			figure = onDiskText(progress.AllocatedBytes)
		}
		lines = append(lines, field{"Progress", FormatCount(progress.EntryCount) + " entries, " + figure})
	}
	lines = append(lines, resultFields(inventory.Result, disk)...)

	if result := inventory.Result; showListingFacts && result != nil && result.ArtifactState != nil {
		lines = append(lines, field{"Artifact", printable(string(*result.ArtifactState))})
	}

	if inventory.Error != nil {
		lines = append(lines, field{"Error", printable(inventory.Error.Message)})
	}
	if inventory.UseError != nil {
		lines = append(lines, field{"Not in use because", printable(inventory.UseError.Message)})
	}
	if showListingFacts && inventory.InterruptionReason != nil {
		lines = append(lines, field{"Interrupted because", printable(string(*inventory.InterruptionReason))})
	}
	if showListingFacts && inventory.ResumeReason != nil {
		lines = append(lines, field{"Resume", printable(string(*inventory.ResumeReason))})
	}
	if showListingFacts && inventory.StoredBytes != nil {
		lines = append(lines, field{"Stored", formatBytes(*inventory.StoredBytes)})
	}

	return lines
}

func (s *session) noteInventoryUnreadEntries(inventory apiv1.Inventory) {
	if result := inventory.Result; inventory.Status == apiv1.InventoryStatusCompleted && result != nil && result.UnreadEntriesOnly != nil {
		s.app.noteUnreadEntries(s.command, *result.UnreadEntriesOnly, false)
	}
}

func inventoryResultIsLowerBound(result *apiv1.InventoryResult) bool {
	return result != nil && result.Coverage == apiv1.CoverageTruncated && result.UnreadEntriesOnly == nil
}

// resultFields are the lines of what a completed listing holds, none
// without a result; disk says that it is of a storage that shows space on
// disk (session.onDisk), which leads.
func resultFields(result *apiv1.InventoryResult, disk bool) []field {
	if result == nil {
		return nil
	}

	lines := []field{
		{"Coverage", printable(string(result.Coverage))},
		{"Files", lowerBound(FormatCount(result.FileCount), inventoryResultIsLowerBound(result))},
	}
	if disk {
		lines = append(lines, field{"On disk", sizeOrUnknown(result.AllocatedBytes)})
	}

	lines = append(lines, field{"Size", sizeOrUnknown(result.SizeBytes)})

	if report := result.Report; report != nil {
		return append(lines,
			field{"Report", printable(report.Format) + " from " + lineTime(report.ReportedAt)},
			field{"Current through", lineTime(result.CurrentThrough)})
	}
	if result.ListingStartedAt != nil && result.ListingFinishedAt != nil {
		lines = append(lines, field{"Listed", lineTime(*result.ListingStartedAt) + " to " + lineTime(*result.ListingFinishedAt)})
	}
	return lines
}

// sizeOrUnknown is an inventory result's size as it prints in a line or the
// words of a write: bare whatever the coverage, since its "at least"
// stands before the file count alone, and "—" when it is null
// (api/v1/spec/cli/output-human.md#lower-bounds, *Text for people*).
func sizeOrUnknown(size *int64) string {
	if size == nil {
		return unknownCell
	}

	return formatBytes(*size)
}
