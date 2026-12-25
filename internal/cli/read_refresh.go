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

const refreshReadHelp = "Refresh TARGET in the inventory in use, then read it"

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

// stepsContext is ctx for the reads that only choose steps. Through an
// endpoint, all of them together end after host.stepsWait.
func (s *session) stepsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if s.endpoint == "" {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, s.app.stepsWait)
}

// refreshTargetBeforeRead refreshes before a read (refreshBeforeRead)
// the target the read is of, and returns it with word, the target as
// typed: the folder of a Bucket key, and word with its final slash, when
// the inventory in use reads the key as its folder (meantFolder).
// It is chosen first, since a refresh takes a Bucket prefix alone.
// A read-only server refuses every step, so a refusal through one has none.
func (s *session) refreshTargetBeforeRead(ctx context.Context, at resolved, word string) (resolved, string, error) {
	if folder, held := s.meantFolder(ctx, at); held {
		at, word = s.useFolder(folder), word+"/"
	}

	err := s.refreshBeforeRead(ctx, at, word)
	var refusal *madeFailure
	if !errors.As(err, &refusal) {
		return at, word, err
	}
	ctx, cancel := s.stepsContext(ctx)
	defer cancel()
	if s.serverReadOnly(ctx) {
		return at, word, explained(refusal.err, failureText{sentence: refusal.text.sentence})
	}
	return at, word, err
}

// refreshBeforeRead accepts only a receipt for a live refresh written
// into the same inventory. A standalone refresh can also publish
// observations alone, which would leave an inventory answer unchanged.
func (s *session) refreshBeforeRead(ctx context.Context, at resolved, word string) error {
	reader, refusal, err := s.clientReaderFor(ctx, at.storage, false)
	if err != nil {
		return err
	}
	if err := s.checkReadRefresh(ctx, at, word, reader != nil, refusal); err != nil {
		return err
	}

	recovery := s.liveReadStep(ctx, at, word)
	var result *apiv1.RefreshResult
	if reader != nil {
		if disk, ok := reader.(*clientDisk); ok {
			if err := s.checkLocalRefreshFolder(ctx, at, disk.path); err != nil {
				return err
			}
		}
		result, _, err = s.refreshOnClient(ctx, at, reader, clientLimits{requireFull: true})
		s.noteClientRead(reader, err)
	} else {
		result, err = s.refreshOnServer(ctx, at)
	}
	if err != nil {
		var failure *apierr.Error
		if errors.As(err, &failure) && (failure.Code() == apierr.CodeIncompleteCoverage || failure.Code() == apierr.CodePathNotRegistered ||
			failure.Code() == apierr.CodeInventoryConflict || failure.Code() == apierr.CodePathRefreshConflict) {
			return explained(failure, failureText{sentence: failure.Error(), steps: []step{recovery}})
		}
		return err
	}

	switch {
	case result.Source != apiv1.SourceLive:
		return newFailure(apierr.CodeInvalidRequest, nil,
			"the refresh read from an inventory and did not update it", s.liveReadStep(ctx, at, word))
	case result.InventoryID == nil:
		sentence := "the path was measured and its measurement saved, but the inventory in use was not updated"
		// The named path sorts before its descendants. If it kept its
		// observation, the receipt always includes it among the unchanged paths.
		if result.UpdatedCount == 0 || len(result.Unchanged) > 0 && result.Unchanged[0].Path == at.path {
			sentence = "the path was measured, but it kept its previous measurement and the inventory in use was not updated"
		}
		recovery := s.liveReadStep(ctx, at, word)
		if p := result.Registration; p != nil && p.Observation != nil &&
			at.storage.Kind == apiv1.StorageKindFilesystem && p.Observation.Kind != apiv1.ObservedKindDirectory {
			recovery = s.nonFolderReadStep(ctx, at, at.path)
		}
		return newFailure(apierr.CodeInvalidRequest, nil, sentence, recovery)
	case *result.InventoryID != *at.storage.InventoryID:
		return newFailure(apierr.CodeInvalidRequest, nil,
			"the path was measured and the refresh updated a different inventory", s.liveReadStep(ctx, at, word))
	default:
		return nil
	}
}

// refreshOnServer refreshes at with require_full. It refuses a Filesystem path
// that is not a folder.
func (s *session) refreshOnServer(ctx context.Context, at resolved) (*apiv1.RefreshResult, error) {
	if err := s.checkReadRefreshFolder(ctx, at); err != nil {
		return nil, err
	}
	body := apiv1.RefreshRequest{RequireFull: new(true)}
	response, err := s.client.RefreshPathWithResponse(ctx, string(at.storage.ID), &apiv1.RefreshPathParams{Path: at.path}, body)
	if !at.storage.Anonymous && sentCredentials(at, body, response, err) {
		s.noteCredentialedUse(at.storage)
	}
	if err != nil {
		return nil, err
	}
	return answered(response.JSON200, response.Status())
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

// checkReadRefresh checks settings and inventory eligibility before probing
// storage. onClient is whether this command reads the storage itself. refusal
// is why it cannot read a disk of the machine VARVE_MACHINE names.
func (s *session) checkReadRefresh(ctx context.Context, at resolved, word string, onClient bool, refusal *diskRefusal) error {
	st := at.storage
	settings := readStorageSettings(st)
	if s3 := settings.s3; s3 != nil && storage.IsDirectoryBucket(storage.BucketProviderS3, s3.Bucket) {
		return newFailure(apierr.CodeStorageNotListable, map[string]any{"storage_id": st.ID, "protocol": *st.Protocol},
			"Varve cannot list "+at.label()+": it is an S3 directory bucket, which Varve does not read live",
			importStep(s.app.host, at))
	}

	if refusal != nil {
		return refusal.failure(s.app.host, at.label())
	}
	if fs := settings.filesystem; fs != nil && !onClient {
		record, err := s.getRecord(ctx)
		if err != nil {
			return err
		}
		if record.OwnMachine == nil || record.OwnMachine.ID != fs.MachineID {
			return newFailure(apierr.CodeOnOtherMachine, map[string]any{"storage_id": st.ID, "machine_id": fs.MachineID}, "the disk is on another machine",
				listOnMachineStep(s.app.host, s.machineSlug(ctx, string(fs.MachineID)), at.label()))
		}
	}
	create := step{"to take an inventory", s.app.commandLine(programName+" inventory create", at.label())}
	if at.path == "" {
		return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a folder or prefix below the storage root", create)
	}
	if !st.LiveListing {
		return newFailure(apierr.CodeInventoryRequired, map[string]any{"storage_id": st.ID, "reason": storage.ReasonLiveListingOff}, at.label()+" is not read live",
			step{"to allow live reads", s.app.commandLine(programName+" storage edit", at.label()) + " --live-listing"})
	}
	given := typedFlags(s.command.Flags())
	if given("max-duration") || given("live") {
		return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a full read without --live or --max-duration", s.liveReadStep(ctx, at, word))
	}
	if st.InventoryID == nil {
		return newFailure(apierr.CodeInventoryRequired, map[string]any{"storage_id": st.ID, "reason": storage.ReasonNoInventory}, at.label()+" has no inventory in use", s.liveReadStep(ctx, at, word))
	}
	if st.Kind == apiv1.StorageKindBucket && !strings.HasSuffix(at.path, "/") {
		return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a Bucket prefix ending in /", s.liveReadStep(ctx, at, word))
	}
	if settings.r2Endpoint() {
		return newFailure(apierr.CodeInvalidRequest, nil, "this Bucket cannot write a refreshed prefix into its inventory", s.liveReadStep(ctx, at, word))
	}

	response, err := s.client.GetInventoryWithResponse(ctx, *st.InventoryID)
	if err != nil {
		return err
	}
	if response.JSON200 == nil {
		return unexpected(response.Status())
	}
	if !response.JSON200.Refreshable {
		return newFailure(apierr.CodeInvalidRequest, nil, "the inventory in use was imported", s.liveReadStep(ctx, at, word))
	}
	if !response.JSON200.InUse {
		return newFailure(apierr.CodeInvalidRequest, nil, "the selected inventory is no longer in use", s.liveReadStep(ctx, at, word))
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
			root := step{"to list the Filesystem root live", s.app.commandLine(programName+" ls --live", at.at(""))}
			if s.diskHere(ctx, at) {
				root = s.inventoryStep(at)
			}
			return newFailure(apierr.CodeInvalidRequest, nil, "--refresh could not verify a folder on this Filesystem", root)
		}
	}

	return newFailure(apierr.CodeInvalidRequest, nil, "--refresh needs a folder on this Filesystem", s.nonFolderReadStep(ctx, at, blocked))
}

func (s *session) checkLocalReadRefreshFolder(ctx context.Context, at resolved) error {
	fs := readStorageSettings(at.storage).filesystem
	if fs == nil {
		return nil
	}
	return s.checkLocalRefreshFolder(ctx, at, fs.Path)
}

// checkLocalRefreshFolder refuses, before anything is read, a refresh of a
// path that is not a folder on the disk at root.
func (s *session) checkLocalRefreshFolder(ctx context.Context, at resolved, root string) error {
	id, err := extid.ParseStorageID(at.storage.ID)
	if err != nil {
		return err
	}
	if !storagepath.Valid(id, at.path) {
		return nil
	}

	blocked, err := (localfs.Inspector{}).CheckRefreshFolder(ctx, root, at.path)
	var failure *apierr.Error
	if errors.As(err, &failure) {
		if blocked == "" {
			blocked = at.path
		}
		return explained(failure, failureText{sentence: failure.Error(), steps: []step{s.nonFolderReadStep(ctx, at, blocked)}})
	}
	return err
}

// nonFolderReadStep is the step that reads what holds path, which is not a
// folder. du reads its parent folder live, except on a disk of the machine
// VARVE_MACHINE names, which no server reads.
func (s *session) nonFolderReadStep(ctx context.Context, at resolved, path string) step {
	if s.diskHere(ctx, at) {
		return s.inventoryStep(at)
	}
	if s.command.Name() == "du" {
		parent := at.at(duParent(at.storage.Kind, path))
		return step{"to list the parent folder live", s.app.commandLine(programName+" ls --live", parent)}
	}
	return s.inventoryStep(at)
}

// inventoryStep is the step that lists at's storage anew.
func (s *session) inventoryStep(at resolved) step {
	return step{"to take an inventory", s.app.commandLine(programName+" inventory create", at.label())}
}

// importStep is the step that gives at's storage, which Varve cannot list, a
// listing made elsewhere.
func importStep(h host, at resolved) step {
	return step{"to import a fresh listing", h.commandLine(programName+" inventory import", at.label(), "LOCATION")}
}

// liveReadStep is the step that reads at where a refresh cannot. It is the
// same read with --live, or a new listing where the server does not read the
// storage live.
func (s *session) liveReadStep(ctx context.Context, at resolved, word string) step {
	if s.diskHere(ctx, at) {
		return step{"to list it on this machine", s.app.commandLine(programName+" inventory create", at.label())}
	}
	if !s.serverReadsLive(ctx, at.storage) {
		return s.inventoryStep(at)
	}
	return step{"to read it live", s.readAgain(word, "--live")}
}

// diskHere reports, for a step, whether at is on a disk of the machine
// VARVE_MACHINE names, which no server reads live.
func (s *session) diskHere(ctx context.Context, at resolved) bool {
	settings := readStorageSettings(at.storage).filesystem
	return settings != nil && s.namedHere(ctx).holds(settings.MachineID)
}

// readAgain keeps the options of the original read and replaces its
// source selection. Connection flags are added by the diagnostic writer.
func (s *session) readAgain(word, source string) string {
	words := []string{source}
	s.command.Flags().Visit(func(flag *pflag.Flag) {
		switch flag.Name {
		case "live", "refresh", "endpoint", "token-file", "allow-http-host":
			return
		case "read-large":
			if source == "--live" {
				return
			}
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

	return s.app.commandLine(programName+" "+s.command.Name(), append(words, word)...)
}

// inventoryAgeNote prepares a fresh-read note when the source line is at least
// seven days old and both streams are on the same terminal. Through a
// read-only server, which refuses every step to a fresh read, it has none.
func (s *session) inventoryAgeNote(ctx context.Context, at resolved, word string, elapsed time.Duration) func() {
	if s.app.format == formatJSON || s.app.format == formatTSV || !s.app.screen.sameTerminal ||
		elapsed < 7*24*time.Hour {
		return func() {}
	}
	const stale = "the inventory is at least 7 days old"
	ctx, cancel := s.stepsContext(ctx)
	defer cancel()
	if s.serverReadOnly(ctx) {
		return func() { s.app.note(s.command, stale) }
	}

	steps := []step{s.liveReadStep(ctx, at, word)}
	reader, unread, err := s.clientReaderFor(ctx, at.storage, false)
	if err == nil {
		err = s.checkReadRefresh(ctx, at, word, reader != nil, unread)
	}
	var refusal *madeFailure
	switch {
	case err == nil && reader == nil:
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
	case isCode(err, apierr.CodeStorageNotListable):
		steps = []step{importStep(s.app.host, at)}
	case !at.storage.LiveListing:
		steps = []step{{"to take an inventory", s.app.commandLine(programName+" inventory create", at.label())}}
	}

	return func() { s.app.note(s.command, stale, steps...) }
}
