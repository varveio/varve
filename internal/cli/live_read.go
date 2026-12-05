// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/localfs"
	"github.com/varveio/varve/internal/storage"
)

const anonymousReadHelp = "Read this public Bucket live without credentials."

type liveReadFlags struct {
	region    string
	force     bool
	anonymous bool
	refresh   bool
	duration  string
}

func (flags *liveReadFlags) add(command *cobra.Command) {
	stringFlag(command, &flags.region, "s3-region", "", "REGION", publicRegionHelp)
	command.Flags().BoolVar(&flags.anonymous, "anonymous", false, anonymousReadHelp)
	command.Flags().BoolVar(&flags.force, "live", false, "Answer from storage now and save nothing")
	command.Flags().BoolVar(&flags.refresh, "refresh", false, refreshReadHelp)
	stringFlag(command, &flags.duration, "max-duration", "", formDuration, "Stop a live listing after this long")
}

func (flags liveReadFlags) params(at resolved) (*apiv1.Source, *int, error) {
	live := flags.force || flags.anonymous || at.storage.InventoryID == nil
	if !live {
		if flags.duration != "" {
			return nil, nil, mistakef("--max-duration needs a live read")
		}
		return nil, nil, nil
	}
	if flags.duration == "" {
		return new(apiv1.SourceLive), nil, nil
	}

	duration, err := parseDuration(flags.duration)
	if err != nil {
		return nil, nil, mistakef("--max-duration needs DURATION, got %q", displayWord(flags.duration))
	}
	return new(apiv1.SourceLive), new(int(duration / time.Second)), nil
}

func (s *session) liveReadContext(ctx context.Context, at resolved, live bool, inventoryLimit time.Duration) (context.Context, func() time.Duration) {
	if !live {
		ctx, cancel := callContext(ctx, inventoryLimit)
		return ctx, func() time.Duration {
			cancel()
			return 0
		}
	}
	writer, colour := s.app.progressWriter()
	if writer == nil || s.app.format == formatTSV {
		return ctx, func() time.Duration { return 0 }
	}
	progress := &rowsProgress{writer: writer, colour: colour, now: s.app.now, line: &s.app.screen.listLine}
	progress.start(printableTarget(at.address())+" live", true)
	if s.endpoint == "" {
		progress.updateLive(storage.LiveProgress{Phase: "listing"})
		ctx = storage.WithLiveProgress(ctx, progress.updateLive)
	}

	return ctx, progress.end
}

func (s *session) readingLive() bool {
	live, _ := s.command.Flags().GetBool("live")
	anonymous, _ := s.command.Flags().GetBool("anonymous")
	return live || anonymous || s.target != nil && s.target.storage.InventoryID == nil
}

func (s *session) liveReadRefusal(at resolved, word string, err error) error {
	var failure *apierr.Error
	if s.app.format == formatJSON || !errors.As(err, &failure) {
		return err
	}
	if at.storage.Kind == apiv1.StorageKindFilesystem && failure.Code() == apierr.CodeInvalidPath && failure.Message() == localfs.ListingMissingPathMessage {
		spell := at.shown
		if s.app.format == formatTSV {
			spell = at.at
		}
		text := missingPathText("on disk", printableTarget(spell(at.path)), spell(duParent(at.storage.Kind, at.path)))
		return explained(failure, text)
	}
	if failure.Code() != apierr.CodeInventoryNotUsable || failure.Details()["reason"] != "outside_prefix" ||
		at.storage.Kind != apiv1.StorageKindFilesystem || !at.storage.LiveListing {
		return err
	}

	record, readErr := s.getRecord(s.command.Context())
	settings := readStorageSettings(at.storage).filesystem
	if readErr != nil || record.OwnMachine == nil || settings == nil || record.OwnMachine.ID != settings.MachineID {
		return err
	}
	shown, kept := redacted(word)
	if kept != len(word) {
		return err
	}
	prefix := programName + " " + s.command.Name() + " --live"
	if strings.HasPrefix(word, "-") {
		prefix += " --"
	}

	return explained(failure, failureText{
		sentence: shown + " is not covered by the inventory in use (scope: " +
			printableTarget(at.at(failureDetails(failure.Details()).text("scope_prefix"))) + ")",
		steps: []step{{"to read it live", commandLine(prefix, word)}},
	})
}

func listedLive(at apiv1.Timestamp) string {
	return "Listed live at " + at.UTC().Format("15:04 UTC")
}

func liveProgressFields(progress storage.LiveProgress, waited time.Duration) []string {
	entries := FormatCount(progress.Entries) + " entries"
	if progress.Entries == 1 {
		entries = "1 entry"
	}
	fields := []string{progress.Phase, entries,
		sizeCell(&progress.Bytes, false), elapsed(waited) + " elapsed"}
	if waited > 0 {
		fields = append(fields, fmt.Sprintf("%s entries/s", FormatCount(int64(float64(progress.Entries)/waited.Seconds()+0.5))))
	}

	if progress.APICalls != nil {
		fields = append(fields, FormatCount(*progress.APICalls)+" API calls")
	}

	return fields
}
