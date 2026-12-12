// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/storagepath"
)

const refreshReadHelp = "Refresh TARGET in the managed inventory in use, then read it"

func (a *app) refreshReadTarget(word string, refresh bool) (typedTarget, error) {
	if refresh {
		return a.readWriteTarget(word)
	}
	return a.readTarget(word)
}

func refreshReadAccess(refresh bool) access {
	if refresh {
		return writeRecord
	}
	return readRecord
}

// refreshBeforeRead refreshes at before a read (refreshPathBeforeRead)
// and returns the target the read is of: the folder of a Bucket key that
// is not registered, when the inventory in use has no such key and lists
// the folder (heldFolder), and at otherwise.
func (s *session) refreshBeforeRead(ctx context.Context, at resolved, word string) (resolved, error) {
	err := s.refreshPathBeforeRead(ctx, at, word)
	if _, ok := unregisteredFolder(at, err); ok {
		if folder, held, _ := s.heldFolder(ctx, at, nil, false, false); held {
			return s.useFolder(folder), s.refreshPathBeforeRead(ctx, folder, word)
		}
	}

	return at, err
}

// refreshPathBeforeRead accepts only a receipt for a live refresh written
// into the same inventory. A standalone refresh can also publish
// observations alone, which would leave an inventory answer unchanged.
func (s *session) refreshPathBeforeRead(ctx context.Context, at resolved, word string) error {
	if err := s.checkReadRefresh(ctx, at, word); err != nil {
		return err
	}

	if err := s.checkReadRefreshFolder(ctx, at); err != nil {
		return err
	}

	body := apiv1.RefreshRequest{RequireFull: new(true)}
	response, err := s.client.RefreshPathWithResponse(ctx, string(at.storage.ID), &apiv1.RefreshPathParams{Path: at.path}, body)
	if !at.storage.Anonymous && sentCredentials(at, body, response, err) {
		s.noteCredentialedUse(at.storage)
	}
	if err != nil {
		var failure *apierr.Error
		if errors.As(err, &failure) && (failure.Code() == apierr.CodeIncompleteCoverage ||
			failure.Code() == apierr.CodePathNotRegistered || failure.Code() == apierr.CodeInventoryConflict) {
			return explained(failure, failureText{sentence: failure.Error(), steps: []step{s.liveReadStep(at, word)}})
		}
		return err
	}

	result := response.JSON200
	switch {
	case result == nil:
		return unexpected(response.Status())
	case result.Source != apiv1.SourceLive:
		return newFailure(apierr.CodeInvalidRequest, nil,
			"the refresh read from an inventory and did not update it", s.liveReadStep(at, word))
	case result.InventoryID == nil:
		sentence := "the path was measured and its measurement saved, but the inventory in use was not updated"
		// The named path sorts before its descendants. If it kept its
		// observation, the receipt always includes it among the unchanged paths.
		if result.UpdatedCount == 0 || len(result.Unchanged) > 0 && result.Unchanged[0].Path == at.path {
			sentence = "the path was measured, but it kept its previous measurement and the inventory in use was not updated"
		}
		recovery := s.liveReadStep(at, word)
		if p := result.Registration; p != nil && p.Observation != nil &&
			at.storage.Kind == apiv1.StorageKindFilesystem && p.Observation.Kind != apiv1.ObservedKindDirectory {
			recovery = s.nonFolderReadStep(at, at.path)
		}
		return newFailure(apierr.CodeInvalidRequest, nil, sentence, recovery)
	case *result.InventoryID != *at.storage.InventoryID:
		return newFailure(apierr.CodeInvalidRequest, nil,
			"the path was measured and the refresh updated a different inventory", s.liveReadStep(at, word))
	default:
		return nil
	}
}

// checkRefreshedInventory catches a change of selection between refresh
// and the read before printing any figures.
func (s *session) checkRefreshedInventory(at resolved, inventory *apiv1.InventoryID, word string) error {
	refresh, _ := s.command.Flags().GetBool("refresh")
	if refresh && (inventory == nil || *inventory != *at.storage.InventoryID) {
		return newFailure(apierr.CodeInventoryConflict, map[string]any{
			"storage_id": at.storage.ID, "expected_inventory_id": at.storage.InventoryID, "inventory_id": inventory,
		}, "the inventory in use changed after the refresh",
			step{"to retry the refresh", s.readAgain(word, "--refresh")})
	}
	return nil
}

// checkReadRefresh checks settings and inventory eligibility before probing storage.
func (s *session) checkReadRefresh(ctx context.Context, at resolved, word string) error {
	st := at.storage
	settings := readStorageSettings(st)
	if s3 := settings.s3; s3 != nil && storage.IsDirectoryBucket(storage.BucketProviderS3, s3.Bucket) {
		return newFailure(apierr.CodeStorageNotListable, map[string]any{"storage_id": st.ID, "protocol": *st.Protocol},
			"Varve cannot list "+at.label()+": it is an S3 directory bucket, which Varve does not read live",
			step{"to import a fresh listing", commandLine(programName+" inventory import", at.label(), "LOCATION")})
	}

	if fs := settings.filesystem; fs != nil {
		record, err := s.getRecord(ctx)
		if err != nil {
			return err
		}
		if record.OwnMachine == nil || record.OwnMachine.ID != fs.MachineID {
			return newFailure(apierr.CodeOnOtherMachine, map[string]any{"storage_id": st.ID, "machine_id": fs.MachineID}, "the disk is on another machine",
				step{"to read it live", "run " + s.readAgain(at.address(), "--live") + " on " + printable(s.machineSlug(ctx, string(fs.MachineID)))})
		}
	}
	create := step{"to take an inventory", commandLine(programName+" inventory create", at.label())}
	if at.path == "" {
		return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a folder or prefix below the storage root", create)
	}
	if !st.LiveListing {
		return newFailure(apierr.CodeInventoryRequired, map[string]any{"storage_id": st.ID, "reason": storage.ReasonLiveListingOff}, at.label()+" is not read live",
			step{"to allow live reads", commandLine(programName+" storage edit", at.label()) + " --live-listing"})
	}
	given := typedFlags(s.command.Flags())
	if given("max-duration") || given("live") {
		return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a full read without --live or --max-duration", s.liveReadStep(at, word))
	}
	if st.InventoryID == nil {
		return newFailure(apierr.CodeInventoryRequired, map[string]any{"storage_id": st.ID, "reason": storage.ReasonNoInventory}, at.label()+" has no inventory in use", s.liveReadStep(at, word))
	}
	if st.Kind == apiv1.StorageKindBucket && !strings.HasSuffix(at.path, "/") {
		return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a Bucket prefix ending in /", s.liveReadStep(at, word))
	}
	if settings.r2Endpoint() {
		return newFailure(apierr.CodeInvalidRequest, nil, "this Bucket cannot write a refreshed prefix into its inventory", s.liveReadStep(at, word))
	}

	response, err := s.client.GetInventoryWithResponse(ctx, *st.InventoryID)
	if err != nil {
		return err
	}
	if response.JSON200 == nil {
		return unexpected(response.Status())
	}
	if response.JSON200.Ownership != apiv1.InventoryOwnershipManaged {
		return newFailure(apierr.CodeInvalidRequest, nil, "the inventory in use was imported", s.liveReadStep(at, word))
	}
	if !response.JSON200.InUse {
		return newFailure(apierr.CodeInvalidRequest, nil, "the selected inventory is no longer in use", s.liveReadStep(at, word))
	}

	return nil
}

// checkReadRefreshFolder probes a Filesystem without writing to the record.
// A missing path is left to the refresh so it can remove the old listing.
func (s *session) checkReadRefreshFolder(ctx context.Context, at resolved) error {
	if s.endpoint == "" {
		return s.checkLocalReadRefreshFolder(ctx, at)
	}

	if readStorageSettings(at.storage).filesystem == nil {
		return nil
	}

	source, limit := apiv1.SourceLive, 1
	response, err := s.client.ListEntriesWithResponse(ctx, string(at.storage.ID), &apiv1.ListEntriesParams{
		Path: &at.path, Source: &source, Limit: &limit,
	})
	if err == nil {
		if response.JSON200 == nil {
			return unexpected(response.Status())
		}
		return nil
	}

	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeInvalidPath {
		return err
	}

	blocked := at.path
	reason := failure.Details()["reason"]
	if reason != "not_a_folder" {
		// An older endpoint can report apparent absence behind a file.
		if reason == nil && failure.Message() == localfs.ListingMissingPathMessage {
			return nil
		}
		blocked = localfs.ListingFileAncestor(at.path, failure.Message())
		if blocked == "" {
			return newFailure(apierr.CodeInvalidRequest, nil, "--refresh could not verify a folder on this Filesystem",
				step{"to list the Filesystem root live", commandLine(programName+" ls --live", at.at(""))})
		}
	}

	return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a folder on this Filesystem", s.nonFolderReadStep(at, blocked))
}

func (s *session) checkLocalReadRefreshFolder(ctx context.Context, at resolved) error {
	fs := readStorageSettings(at.storage).filesystem
	if fs == nil {
		return nil
	}

	id, err := extid.ParseStorageID(at.storage.ID)
	if err != nil {
		return err
	}
	if !storagepath.Valid(id, at.path) {
		return nil
	}

	blocked, err := (localfs.Inspector{}).CheckRefreshFolder(ctx, fs.Path, at.path)
	var failure *apierr.Error
	if errors.As(err, &failure) {
		if blocked == "" {
			blocked = at.path
		}
		return explained(failure, failureText{sentence: failure.Error(), steps: []step{s.nonFolderReadStep(at, blocked)}})
	}
	return err
}

func (s *session) nonFolderReadStep(at resolved, path string) step {
	if s.command.Name() == "du" {
		parent := at.at(duParent(at.storage.Kind, path))
		return step{"to list the parent folder live", commandLine(programName+" ls --live", parent)}
	}
	return step{"to take an inventory", commandLine(programName+" inventory create", at.label())}
}

func (s *session) liveReadStep(at resolved, word string) step {
	if s.command.Name() != "ls" && readStorageSettings(at.storage).r2Endpoint() {
		return step{"to take an inventory", commandLine(programName+" inventory create", at.label())}
	}
	return step{"to read it live", s.readAgain(word, "--live")}
}

// readAgain keeps the options of the original read and replaces its
// source selection. Connection flags are added by the diagnostic writer.
func (s *session) readAgain(word, source string) string {
	words := []string{source}
	s.command.Flags().Visit(func(flag *pflag.Flag) {
		switch flag.Name {
		case "live", "refresh", "endpoint", "token-file", "allow-http-host":
			return
		case "max-duration", "anonymous":
			if source == "--refresh" {
				return
			}
		}
		for _, value := range flagValues(flag) {
			words = append(words, "--"+flag.Name+"="+value)
		}
	})
	if _, kept := redacted(word); kept != len(word) {
		return untypable
	}
	if strings.HasPrefix(word, "-") {
		words = append(words, "--")
	}

	return commandLine(programName+" "+s.command.Name(), append(words, word)...)
}

// inventoryAgeNote prepares a fresh-read note when the source line is at least
// seven days old and both streams are on the same terminal.
func (s *session) inventoryAgeNote(ctx context.Context, at resolved, word string, elapsed time.Duration) func() {
	if s.app.format == formatJSON || s.app.format == formatTSV || !s.app.screen.sameTerminal ||
		elapsed < 7*24*time.Hour {
		return func() {}
	}

	steps := []step{s.liveReadStep(at, word)}
	err := s.checkReadRefresh(ctx, at, word)
	var refusal *madeFailure
	switch {
	case err == nil:
		var folderErr error
		if s.endpoint == "" {
			folderErr = s.checkLocalReadRefreshFolder(ctx, at)
		}
		switch {
		case folderErr == nil:
			steps = []step{{"to refresh and read it", s.readAgain(word, "--refresh")}}
		case errors.As(folderErr, &refusal):
			steps = refusal.text.steps
		}
	case errors.As(err, &refusal) &&
		(refusal.err.Code() == apierr.CodeOnOtherMachine || refusal.err.Code() == apierr.CodeStorageNotListable):
		steps = refusal.text.steps
	case !at.storage.LiveListing:
		steps = []step{{"to take an inventory", commandLine(programName+" inventory create", at.label())}}
	}

	return func() { s.app.note(s.command, "the inventory is at least 7 days old", steps...) }
}
