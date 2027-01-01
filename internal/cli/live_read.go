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

const anonymousReadHelp = "Read this public Bucket live without credentials"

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

// refreshExcludes are the flags of a read that --refresh excludes: it reads
// the inventory in use, once a full read of storage has updated it.
var refreshExcludes = [][2]string{{"anonymous", "refresh"}, {"live", "refresh"}, {"max-duration", "refresh"}}

// params are the source and time limit of a read of at: live when a flag
// asks for it or when noInventoryLive says a read of a storage with no
// inventory in use is live (session.noInventoryLive).
func (flags liveReadFlags) params(at resolved, noInventoryLive bool) (*apiv1.Source, *int, error) {
	live := flags.force || flags.anonymous || noInventoryLive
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
		return nil, nil, quantityMistake("max-duration", formDuration, flags.duration)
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
	writer, color := s.app.progressWriter()
	if writer == nil || s.app.format == formatTSV {
		return ctx, func() time.Duration { return 0 }
	}
	progress := &rowsProgress{writer: writer, color: color, now: s.app.now, after: s.app.after, line: &s.app.screen.listLine}
	progress.start(printableTarget(at.shownAddress())+" live", true)
	if s.endpoint == "" {
		progress.updateLive(storage.LiveProgress{Phase: "listing"})
		ctx = storage.WithLiveProgress(ctx, progress.updateLive)
	}

	return ctx, progress.end
}

// refuseLiveOnClient refuses ls, du or patterns with a live read of a Bucket
// that this command must read itself. The server refuses to read one.
func (s *session) refuseLiveOnClient(at resolved, word string) error {
	if !s.readsBucketOnClient(at.storage) {
		return nil
	}
	recovery := step{"to list it on this client", s.app.commandLine(programName+" inventory create", at.label())}
	return newFailure(apierr.CodeInvalidRequest, nil,
		"--live would have the server read "+at.label()+", which only the client reads", recovery)
}

// readingLive reports whether the command reads its target live: a flag
// asks for it, or noInventoryLive says so of the target.
func (s *session) readingLive() bool {
	live, _ := s.command.Flags().GetBool("live")
	anonymous, _ := s.command.Flags().GetBool("anonymous")
	return live || anonymous || s.target != nil && s.noInventoryLive(s.command.Context(), *s.target)
}

// noInventoryLive reports whether ls, du or patterns reads at live when
// no flag names a source. It is so when its storage has no inventory in use
// and the server, which is not read-only, reads it live. Otherwise the read is
// sent no source and answers INVENTORY_REQUIRED, with steps that work there
// (spec/cli/the-inventory-first-and-live-by-name.md).
func (s *session) noInventoryLive(ctx context.Context, at resolved) bool {
	if at.storage.InventoryID != nil || s.serverReadOnly(ctx) {
		return false
	}
	return s.serverReadsLive(ctx, at.storage)
}

// serverReadsLive reports whether --live can have the server read storage. It
// is false for a remote/imported Filesystem whose protocol does not support
// live reads, for a Bucket this command must read itself, and for a Filesystem
// of another machine. No step then offers --live.
func (s *session) serverReadsLive(ctx context.Context, st apiv1.Storage) bool {
	if !storageSupportsLive(st) {
		return false
	}
	return !s.readsBucketOnClient(st) && !s.ofAnotherMachine(ctx, st)
}

// storageSupportsLive reports whether st's protocol supports live reads.
func storageSupportsLive(st apiv1.Storage) bool {
	if st.IsRemoteFilesystem() {
		proto, known := treeProtocolOf(st)
		return known && proto.Capabilities.Live
	}
	return true
}

// ofAnotherMachine reports whether storage is a Filesystem of a machine other
// than the record's own. Every Filesystem is when the record has no machine of
// its own.
func (s *session) ofAnotherMachine(ctx context.Context, storage apiv1.Storage) bool {
	settings := storage.Filesystem
	if settings == nil {
		return false
	}
	record, err := s.getRecord(ctx)
	return err == nil && (record.OwnMachine == nil || record.OwnMachine.ID != settings.MachineID)
}

// serverReadOnly reports whether the commands of this session reach a
// read-only server. Only a server at an endpoint can be read-only: only
// there is the record read, once for the session (getRecord). A server
// that does not answer that read is taken not to be read-only: the read
// that follows reports its own failure.
func (s *session) serverReadOnly(ctx context.Context) bool {
	if s.endpoint == "" {
		return false
	}

	record, err := s.getRecord(ctx)
	return err == nil && record.Server.ReadOnly
}

// publicReadFlags are the flags of command that read a Bucket without
// credentials: a suggested command needs them to reach the same Bucket.
func publicReadFlags(command *cobra.Command) []string {
	if anonymous, _ := command.Flags().GetBool("anonymous"); !anonymous {
		return nil
	}
	source := []string{"--anonymous"}
	if region, _ := command.Flags().GetString("s3-region"); region != "" {
		source = append(source, "--s3-region", region)
	}
	return source
}

// folderListFlags are the flags with which ls lists a folder from where
// command, whose read failed, read: --live or publicReadFlags, where given.
func folderListFlags(command *cobra.Command) []string {
	if live, _ := command.Flags().GetBool("live"); live && publicReadFlags(command) == nil {
		return []string{"--live"}
	}
	return publicReadFlags(command)
}

// keyPrefixSteps is the step that reads path as a key prefix, where a live
// read of a Bucket took it as a key for want of its final slash
// (api/v1/spec/cli/targets-forms.md#a-bucket-path-without-its-final-slash).
func (s *session) keyPrefixSteps(at resolved, path string) []step {
	if at.storage.Kind != apiv1.StorageKindBucket || path == "" || strings.HasSuffix(path, "/") {
		return nil
	}
	words := append(summaryReadFlags(s.command, true), at.at(path+"/"))
	return []step{{"to read it as a key prefix", s.app.commandLine(programName+" "+s.command.Name(), words...)}}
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
		text := missingPathText(s.app.host, "on disk", printableTarget(spell(at.path)), spell(duParent(at.storage.Kind, at.path)), folderListFlags(s.command)...)
		return explained(failure, text)
	}
	if at.storage.Kind == apiv1.StorageKindFilesystem && failure.Code() == apierr.CodeInvalidPath && failure.Details()["reason"] == storage.ReasonNestedMount {
		return s.liveNestedMountRefusal(at)
	}
	if failure.Code() == apierr.CodeInvalidPath && failure.Details()["reason"] == nil && s.readingLive() {
		if steps := s.keyPrefixSteps(at, at.path); steps != nil {
			return explained(failure, failureText{sentence: failure.Message(), steps: steps})
		}
	}
	if failure.Code() != apierr.CodeInventoryNotUsable || failure.Details()["reason"] != "outside_prefix" ||
		at.storage.Kind != apiv1.StorageKindFilesystem || !at.storage.LiveListing {
		return err
	}

	record, readErr := s.getRecord(s.command.Context())
	settings := at.storage.Filesystem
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
		steps: []step{{"to read it live", s.app.commandLine(prefix, word)}},
	})
}

// liveNestedMountRefusal refuses a live read of at, a path the server refused
// as on another disk. The folder at the top of that disk is at, or the
// nearest above it that a live read says is one.
func (s *session) liveNestedMountRefusal(at resolved) error {
	ctx := s.command.Context()
	spell := at.shown
	if s.app.format == formatTSV {
		spell = at.at
	}
	target := printableTarget(spell(at.path))
	source := new(apiv1.SourceLive)
	mount := at.path
	usage, err := s.duUsage(ctx, at, apiv1.GetUsageParams{Path: &at.path, Depth: new(0), Source: source})
	if err != nil || usage.JSON200.Issue == nil || *usage.JSON200.Issue != apiv1.EntryIssueNestedMount {
		if above, found := s.mountAbove(ctx, at, at.path, source); found {
			mount = above
		}
	}
	return s.nestedMountRefusal(ctx, at, mount, at.path, target)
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
