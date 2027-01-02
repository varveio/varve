// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/wire"
)

// inventoryWire is an inventory as the contract shows it. The record does
// not tie its columns to the status, so the status decides here what is
// shown: result only when completed, use_error only when completed and
// not in use, error only when failed, finished_at exactly when ended,
// attempt_started_at never while pending, progress only while running or
// canceling, analysis only when completed. A row that lacks what its status requires, or that breaks a
// rule of the contract the schema does not hold (checkInventoryRow), is
// not shown at all: it is an INTERNAL failure, never a partial or invalid
// inventory. home holds the folder of a managed inventory
// (Backend.managedHome). Whether an interrupted managed inventory is resumable
// is read from its folder only when probe is set: a read-only server, which
// resumes none, looks at no folder of its machine and reports false.
func inventoryWire(record storage.InventoryRecord, home string, probe bool) (apiv1.Inventory, error) {
	location, err := inventoryLocation(record, home)
	if err != nil {
		return apiv1.Inventory{}, err
	}
	return inventoryWireWithLocation(record, location, probe, true)
}

func inventoryWireWithLocation(record storage.InventoryRecord, location string, probe, probeDisk bool) (apiv1.Inventory, error) {
	if err := checkInventoryRow(record); err != nil {
		return apiv1.Inventory{}, err
	}

	status := record.Status
	managed := record.Ownership == storage.InventoryManaged

	inventory := apiv1.Inventory{
		ID:                extid.NewInventoryID(record.ID).String(),
		StorageID:         record.StorageID.String(),
		Origin:            apiv1.InventoryOrigin(record.Origin),
		FilesKept:         inventoryFilesKept(record.Ownership),
		Refreshable:       status == storage.InventoryCompleted && record.ScopePrefix == nil && record.Ownership.InRecord() && !record.Result.FromReport(),
		Status:            apiv1.InventoryStatus(status),
		InUse:             record.InUse,
		ScopePrefix:       record.ScopePrefix,
		Location:          &location,
		Anonymous:         record.Anonymous,
		StoredBytes:       record.StoredBytes,
		CreatedAt:         wire.Time{Time: record.CreatedAt},
		CancelRequestedAt: optionalWireTime(record.CancelRequestedAt),
		Resumable:         probe && probeDisk && managed && !record.IsReport() && status == storage.InventoryInterrupted && isFolder(location),
	}
	if record.StorageMatch != "" {
		match := apiv1.StorageMatch(record.StorageMatch)
		inventory.StorageMatch = &match
	}
	if managed {
		inventory.Attempt = optionalInt(record.Attempt)
		if status != storage.InventoryPending {
			inventory.AttemptStartedAt = optionalWireTime(record.AttemptStartedAt)
		}
	}

	if status == storage.InventoryPending {
		stage := apiv1.InventoryStageRequested
		if record.Stage == storage.InventoryStageStarting {
			stage = apiv1.InventoryStageStarting
		}
		inventory.Stage = &stage
	} else if status.Listing() && record.Stage == storage.InventoryStageImporting {
		stage := apiv1.InventoryStageImporting
		inventory.Stage = &stage
	}
	if status.Active() {
		inventory.Supervised = record.Supervised
	}
	if status == storage.InventoryInterrupted {
		reason := apiv1.InventoryInterruptionReason(record.InterruptionReason)
		inventory.InterruptionReason = &reason
		if managed && !record.IsReport() {
			if reason := apiv1.InventoryResumeReason(record.ResumeReason); reason.Valid() {
				inventory.ResumeReason = &reason
				inventory.Resumable = probe && record.ResumeReason != storage.InventoryResumeMissing
			}
		}
	}

	if record.Deleted != nil {
		deleted := make([]apiv1.InventoryID, len(record.Deleted))
		for index, id := range record.Deleted {
			deleted[index] = extid.NewInventoryID(id).String()
		}
		slices.Sort(deleted)
		inventory.DeletedInventoryIDs = &deleted
	}

	if err := showSettlement(&inventory, record); err != nil {
		return apiv1.Inventory{}, err
	}
	if record.Analysis != nil && status == storage.InventoryCompleted {
		inventory.Analysis = analysisWire(record.StorageID, *record.Analysis)
	}
	if status.Listing() && record.Progress != nil {
		inventory.Progress = progressWire(*record.Progress)
	}
	return inventory, nil
}

func inventoryFilesKept(ownership storage.InventoryOwnership) apiv1.InventoryFilesKept {
	if ownership.InRecord() {
		return apiv1.InventoryFilesKeptInRecord
	}
	return apiv1.InventoryFilesKeptInPlace
}

// checkInventoryRow refuses a row whose ownership, origin, status, use and
// scope the contract cannot show together. Only an imported inventory can
// have a Bucket scope or be in use with a scope, and one a client listed
// has none.
func checkInventoryRow(record storage.InventoryRecord) error {
	managed := record.Ownership == storage.InventoryManaged
	received := record.Ownership == storage.InventoryReceived
	imported := record.Origin == storage.OriginImported
	switch {
	case !record.Status.Valid():
		return invalidInventoryRow(record, "an unknown status")
	case !managed && !received && record.Ownership != storage.InventoryExternal:
		return invalidInventoryRow(record, "an unknown ownership")
	case managed != (record.Origin == storage.OriginServer), !managed && !imported && (!received || record.Origin != storage.OriginClient):
		return invalidInventoryRow(record, "an origin that its ownership does not have")
	case record.InUse && record.Status != storage.InventoryCompleted:
		return invalidInventoryRow(record, "an inventory in use that is not completed")
	case record.ScopePrefix != nil && (*record.ScopePrefix == "" || received && !imported || managed && (record.InUse || record.StorageID.Type == extid.Bucket)):
		return invalidInventoryRow(record, "a scope prefix the contract does not allow")
	case record.Anonymous && (!managed || record.StorageID.Type != extid.Bucket):
		return invalidInventoryRow(record, "an anonymous listing of what is never listed so")
	case managed && (record.Attempt == nil || *record.Attempt < 1):
		return invalidInventoryRow(record, "no attempt for a managed inventory")
	case record.StorageMatch != "" && ((managed && !record.IsReport()) || record.StorageID.Type != extid.Bucket || !apiv1.StorageMatch(record.StorageMatch).Valid()):
		return invalidInventoryRow(record, "a storage match the contract does not show")
	}
	return nil
}

// showSettlement shows what an inventory's end left: when it ended, and the
// result, the listing's error or the use error its status admits.
func showSettlement(inventory *apiv1.Inventory, record storage.InventoryRecord) error {
	if record.Status.Active() {
		return nil
	}
	if record.FinishedAt == nil {
		return invalidInventoryRow(record, "no finish time for an inventory that has ended")
	}
	inventory.FinishedAt = optionalWireTime(record.FinishedAt)

	var err error
	switch record.Status {
	case storage.InventoryCompleted:
		if inventory.Result, err = resultWire(record); err != nil {
			return err
		}
		if record.UseError != nil && !record.InUse {
			inventory.UseError, err = useErrorSlot.body(record, *record.UseError)
		}
	case storage.InventoryFailed:
		if record.ListingError == nil {
			return invalidInventoryRow(record, "no error for an inventory that failed")
		}
		inventory.Error, err = listingErrorWire(record, *record.ListingError)
	}
	return err
}

func resultWire(record storage.InventoryRecord) (*apiv1.InventoryResult, error) {
	result := record.Result
	if result == nil || result.FileCount == nil || result.ListingStartedAt == nil {
		return nil, invalidInventoryRow(record, "no whole result for an inventory that completed")
	}
	coverage := apiv1.Coverage(result.Coverage)
	digest := storage.ManifestDigest(result.ManifestSHA256)
	switch _, valid := storage.ManifestSHA256(digest); {
	case !coverage.Valid():
		return nil, invalidInventoryRow(record, "an unknown coverage")
	case !valid:
		return nil, invalidInventoryRow(record, "a manifest digest that is not a SHA-256")
	case *result.FileCount < 0 || result.SizeBytes != nil && *result.SizeBytes < 0 || result.AllocatedBytes != nil && *result.AllocatedBytes < 0:
		return nil, invalidInventoryRow(record, "a negative figure")
	}

	shown := &apiv1.InventoryResult{
		Coverage:          coverage,
		UnreadEntriesOnly: result.UnreadEntriesOnly,
		FileCount:         *result.FileCount,
		SizeBytes:         result.SizeBytes,
		AllocatedBytes:    result.AllocatedBytes,
		UnmeasuredEntries: result.UnmeasuredEntries,
		CurrentThrough:    timestamp(result.CurrentThrough()),
		ArtifactState:     new(apiv1.InventoryResultArtifactStateAvailable),
		ManifestDigest:    digest,
	}
	if result.FromReport() {
		shown.Report = &apiv1.InventoryReport{Format: result.ReportFormat, ReportedAt: timestamp(result.ListingFinishedAt)}
	} else {
		shown.ListingStartedAt = optionalTimestamp(result.ListingStartedAt)
		shown.ListingFinishedAt = optionalTimestamp(&result.ListingFinishedAt)
	}
	if result.SizesSummed() {
		shown.UnsizedFiles = &result.UnsizedFiles
	}
	return shown, nil
}

func progressWire(progress storage.InventoryProgress) *apiv1.InventoryProgress {
	shown := &apiv1.InventoryProgress{
		EntryCount:     progress.EntryCount,
		AllocatedBytes: progress.AllocatedBytes,
		UpdatedAt:      wire.Time{Time: progress.UpdatedAt},
	}
	if progress.RetainedEntryCount != nil && *progress.RetainedEntryCount >= 0 {
		shown.RetainedEntryCount = progress.RetainedEntryCount
	}
	if progress.Phase.Valid() {
		phase := apiv1.InventoryProgressPhase(progress.Phase)
		shown.Phase = &phase
	}
	if progress.SizeBytes != nil {
		shown.SizeBytes = *progress.SizeBytes
	}
	return shown
}

// inventoryErrorSlot is what one error member of an inventory holds: the
// code it admits and the default message for each admitted reason.
// The server supplies the messages so provider output never reaches them.
type inventoryErrorSlot struct {
	code     apiv1.ErrorCode
	messages map[string]string

	// ids is true when the details also name the storage and the
	// inventory, which are the row's own.
	ids bool
}

// commitUnavailableMessage is the message of a commit whose listing the server
// could not copy or read then.
const commitUnavailableMessage = "the server could not copy or read the listing then; commit it again"

// listingErrorWire is the error of record, which failed: recorded, by the slot
// of a listing, or for a listing that a client committed one of the two codes
// that a commit adds.
func listingErrorWire(record storage.InventoryRecord, recorded storage.InventoryError) (*apiv1.ErrorBody, error) {
	if record.Ownership != storage.InventoryManaged {
		if refusal, found := storage.CommitRefusal(record); found {
			body := apiv1.ErrorBodyOf(refusal)
			return &body, nil
		}
		if recorded.Code == string(apierr.CodeUnavailable) && len(recorded.Details) == 0 {
			return &apiv1.ErrorBody{Code: apiv1.ErrorCodeUNAVAILABLE, Message: commitUnavailableMessage, Details: map[string]any{}}, nil
		}
	}
	return listingErrorSlot.body(record, recorded)
}

// listingErrorSlot is an inventory's error: why the listing failed.
var listingErrorSlot = inventoryErrorSlot{
	code: apiv1.ErrorCodeLISTINGFAILED,
	messages: map[string]string{
		"access_denied":   "access to storage was denied or credentials were unavailable",
		"not_found":       "the storage to list could not be found",
		"network":         "the listing could not reach storage over the network",
		"region_redirect": storage.RegionRedirectMessage(""),
		"configuration":   "the listing failed because of its configuration",
		"timeout":         "the listing timed out",
		"disk":            "the disk ran out of space while writing the listing",
		"memory":          "the listing ran out of memory",
		"incomplete":      storage.ErrListingIncomplete.Error(),
		"not_listable":    "the lister cannot list this storage",
		"host_not_found":  "the host of the storage was not found",
		"unknown":         "the listing failed for an unknown reason",
	},
}

// coverageCauses are the errors of the causes that a listing refused for what it
// covers has (storage.CoverageCause).
var coverageCauses = map[any]error{
	storage.UseCauseIncomplete:    storage.ErrListingIncomplete,
	storage.UseCauseUnreadEntries: storage.ErrListingUnreadEntries,
}

const inventoryUseFailureMessage = "the inventory could not be put in use"

// useErrorSlot is an inventory's use_error: why it was not put in use.
var useErrorSlot = inventoryErrorSlot{
	code: apiv1.ErrorCodeINVENTORYNOTUSABLE,
	messages: map[string]string{
		"other_storage":                    inventoryUseFailureMessage,
		"not_completed":                    inventoryUseFailureMessage,
		"unreadable":                       inventoryUseFailureMessage,
		"volume_changed":                   inventoryUseFailureMessage,
		storage.UseRefusedNotOneFilesystem: inventoryUseFailureMessage,
		storage.UseRefusedEmptyListing:     "it lists no files, and the inventory in use has some",
		storage.UseRefusedSettledByList:    inventoryUseFailureMessage,
		storage.UseRefusedNotFinished:      inventoryUseFailureMessage,
		storage.UseRefusedIndexLimit:       inventoryUseFailureMessage,
	},
	ids: true,
}

// body checks the recorded code, reason and details against this slot and
// the row's IDs. It selects a message for the reason and listing mode.
// An invalid error prevents the row from being shown.
func (slot inventoryErrorSlot) body(record storage.InventoryRecord, recorded storage.InventoryError) (*apiv1.ErrorBody, error) {
	if apiv1.ErrorCode(recorded.Code) != slot.code {
		return nil, invalidInventoryRow(record, "an error of a code that member never holds")
	}
	reason, _ := recorded.Details["reason"].(string)
	message, admitted := slot.messages[reason]
	if !admitted {
		return nil, invalidInventoryRow(record, "an error of an unknown reason")
	}

	if reason == "access_denied" && record.StorageID.Type == extid.Bucket {
		if record.Anonymous {
			message = "anonymous listing was denied, so check that this bucket allows public listing."
		} else {
			message = "access was denied or credentials were unavailable, so give the Varve server (or the command when no server is used) credentials that can list this bucket or list it anonymously if the bucket allows public listing."
		}
	}

	if reason == "unknown" && record.ReportFormat != "" {
		message = "the report could not be converted; the lister's log on the server's machine may say why"
	}

	if result := record.Result; reason == storage.UseRefusedEmptyListing && result != nil && result.FileCount != nil && *result.FileCount > 0 {
		message = "it lists no files of your own, and the inventory in use has some"
	}

	details := map[string]any{"reason": reason}
	if host, ok := recorded.Details["host"].(string); ok && reason == "host_not_found" {
		details["host"] = host
	}
	if region, ok := recorded.Details["region"].(string); ok && reason == "region_redirect" {
		details["region"] = region
		message = storage.RegionRedirectMessage(region)
	}
	if setting, ok := recorded.Details["setting"].(string); ok && reason == "configuration" {
		details["setting"] = setting
		message = storage.ListingSettingMessage(setting)
	}
	if cause := recorded.Details["cause"]; cause == storage.ReasonClientReader && reason == storage.UseRefusedUnreadable {
		details["cause"], details["bucket_storage_id"] = cause, recorded.Details["bucket_storage_id"]
	} else if said, ok := coverageCauses[cause]; ok && reason == storage.UseRefusedUnreadable {
		details["cause"] = cause
		message = said.Error()
	}
	if slot.ids {
		details["storage_id"] = record.StorageID.String()
		details["inventory_id"] = extid.NewInventoryID(record.ID).String()
	}
	for key, value := range recorded.Details {
		if shown, admitted := details[key]; !admitted || value != shown {
			return nil, invalidInventoryRow(record, "an error with details the contract does not give it")
		}
	}

	return &apiv1.ErrorBody{Code: slot.code, Message: message, Details: details}, nil
}

// managedHome is the home a managed or received inventory's folder is in
// (inventoryLocation), and is shown under unless the backend has NoHome. It
// is the record's home, or, for a record kept on no machine's disk, the
// home its listings are kept in (ListingHome).
func (backend Backend) managedHome() string {
	if backend.NoHome {
		return backend.ListingHome
	}
	return backend.Home
}

// showInventory is inventoryWire for this backend. A managed or received
// inventory is read in its folder under managedHome, probed there unless
// the backend is read-only. Only then is it shown at shownFolder, when the
// backend has NoHome. A read-only server does not say where the listing was
// before (Inventory.imported_from).
func (backend Backend) showInventory(record storage.InventoryRecord) (apiv1.Inventory, error) {
	var (
		inventory apiv1.Inventory
		err       error
	)
	if backend.NoHome && record.Ownership.InRecord() {
		home := backend.managedHome()
		if home != "" {
			inventory, err = inventoryWire(record, home, !backend.ReadOnly)
		} else {
			inventory, err = inventoryWireWithLocation(record, shownFolder(record.StorageID, record.ID), !backend.ReadOnly, false)
		}
	} else {
		inventory, err = inventoryWire(record, backend.managedHome(), !backend.ReadOnly)
	}
	if !backend.ReadOnly {
		inventory.ImportedFrom = record.ImportedFrom
	}
	if err != nil || !backend.NoHome || !record.Ownership.InRecord() {
		return inventory, err
	}
	shown := shownFolder(record.StorageID, record.ID)
	inventory.Location = &shown
	return inventory, nil
}

// resolveInventoryLocation returns the artifact location for a usable
// inventory, preferring Backend.InventoryLocation when supplied and otherwise
// falling back to inventoryLocation under Backend.ListingHome.
func (backend Backend) resolveInventoryLocation(ctx context.Context, record storage.InventoryRecord) (string, error) {
	if backend.InventoryLocation != nil {
		return backend.InventoryLocation(ctx, record)
	}
	return inventoryLocation(record, backend.ListingHome)
}

// shownFolder is where a backend with NoHome shows the managed or received
// inventory id of storageID: /inventories/<storage>/<inventory> on every OS,
// as it names no file of the machine serving it.
func shownFolder(storageID extid.StorageID, id extid.Payload) string {
	return "/" + filepath.ToSlash(storage.ManagedListingLocation(storageID, id))
}

// inventoryLocation is where an inventory's files are. A managed or
// received one is its folder in home, which its IDs name whatever the row
// holds; an external one is at the location it records.
func inventoryLocation(record storage.InventoryRecord, home string) (string, error) {
	switch {
	case record.Ownership.InRecord() && home != "":
		return storage.InventoryFolder(home, record.StorageID, record.ID), nil
	case record.Ownership == storage.InventoryExternal && record.Location != nil:
		return *record.Location, nil
	}
	return "", invalidInventoryRow(record, "no location")
}

// isFolder reports whether path is a folder, not following a symbolic
// link at its end.
func isFolder(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func invalidInventoryRow(record storage.InventoryRecord, problem string) error {
	return apierr.Wrap(apierr.CodeInternal, fmt.Sprintf("the record holds %s for inventory %s", problem, extid.NewInventoryID(record.ID)), nil, errors.New(problem))
}

func optionalWireTime(value *time.Time) *apiv1.Timestamp {
	if value == nil {
		return nil
	}
	return &wire.Time{Time: *value}
}

func optionalInt(value *int64) *int {
	if value == nil {
		return nil
	}
	converted := int(*value)
	return &converted
}

// inventoryKey is the cursor key of an inventory in listInventories'
// order: its creation time in the record's form, a space, and its ID.
func inventoryKey(inventory apiv1.Inventory) string {
	return inventory.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z") + " " + inventory.ID
}

// parseInventoryKey reads a key inventoryKey wrote; false for any other.
func parseInventoryKey(key string) (storage.InventoryKey, bool) {
	created, id, found := strings.Cut(key, " ")
	if !found {
		return storage.InventoryKey{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return storage.InventoryKey{}, false
	}
	parsed, err := extid.ParseInventoryID(id)
	if err != nil || parsed.String() != id {
		return storage.InventoryKey{}, false
	}

	return storage.InventoryKey{CreatedAt: at, ID: parsed.Payload}, true
}
