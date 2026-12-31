// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

func (s *session) describeInventoryRequired(ctx context.Context, details failureDetails, message failureText) failureText {
	slug := s.storageLabel(ctx, details.text("storage_id"))
	switch details.text("reason") {
	case "no_inventory":
		text := failureText{sentence: slug + " has no inventory in use"}
		st, err := s.getStorage(ctx, details.text("storage_id"))
		if err != nil {
			return text
		}

		var target string
		if commandName(s.command) == "ls" && s.target != nil {
			target = s.target.address()
			text.steps = []step{{"to list the registered paths at or under this folder", s.app.commandLine(programName+" paths", target)}}
		}
		if machine, other := s.otherMachine(ctx, *st); other && !s.serverReadOnly(ctx) {
			// Only its machine reads the disk: live for a refresh, or to send a
			// listing.
			if commandName(s.command) == "refresh" {
				if marker, ok := s.markerStep(ctx, details.text("storage_id")); ok {
					text.steps = append(text.steps, marker)
				}
				text.steps = append(text.steps, step{"to run it on " + printable(machine), s.runAgain(slug)})
			} else {
				text.steps = append(text.steps, listOnMachineStep(s.app.host, machine, slug))
			}
			return text
		}
		text.steps = append(text.steps, s.noInventorySteps(ctx, *st, slug, target)...)
		return text
	case "live_listing_off":
		text := failureText{sentence: slug + " is not read live"}
		readCommand := s.command.Name() == "ls" || s.command.Name() == "du" || s.command.Name() == "patterns"
		forced, _ := s.command.Flags().GetBool("live")
		if readCommand && s.target != nil && (s.target.storage.InventoryID != nil || s.command.Name() == "ls" && forced) {
			text.steps = []step{{"to read it from its inventory", "leave out --live"}}
		}
		text.steps = append(text.steps, step{"to allow live reads", s.app.commandLine(programName+" storage edit", slug) + " --live-listing"})
		return text
	default:
		return message
	}
}

const listFolderLiveLabel = "to list this folder live"

// noInventorySteps gives the recovery steps in refusal order that depend
// on the storage. A target enables the live listing step for callers
// suggesting ls, where the server reads the storage live. A read-only
// server runs neither step.
func (s *session) noInventorySteps(ctx context.Context, st apiv1.Storage, label, target string) []step {
	if s.serverReadOnly(ctx) {
		return nil
	}
	if isDirectoryBucket(st) {
		return nil
	}
	if fs := st.Filesystem; fs != nil {
		if s.namedHere(ctx).holds(fs.MachineID) {
			// This machine lists its disk; no server reads it live.
			return []step{{"to take an inventory", s.app.commandLine(programName+" inventory create", label)}}
		}
		record, err := s.getRecord(ctx)
		if err != nil || record.OwnMachine == nil || record.OwnMachine.ID != fs.MachineID {
			return nil
		}
	} else if protocol, ok := treeProtocolOf(st); ok && !protocol.Capabilities.List {
		return []step{{"to import an inventory", s.app.commandLine(programName+" inventory import", label, "<listing-dir>")}}
	}

	var steps []step
	if target != "" && st.LiveListing && s.serverReadsLive(ctx, st) {
		steps = append(steps, step{listFolderLiveLabel, s.app.targetLine(programName+" ls", target, "--live")})
	}
	return append(steps, step{"to take an inventory", s.app.commandLine(programName+" inventory create", label)})
}

// listOnMachineStep is the step that lists a Filesystem on its own machine,
// the only one that reads its disk.
func listOnMachineStep(h host, machine, label string) step {
	return step{"to list it on " + printable(machine), h.commandLine(programName+" inventory create", label)}
}

// runAgain is the refused command as typed, with its first operand spelled as
// the target's address, or as label when it names a storage. It is label alone
// when the command cannot be typed again.
func (s *session) runAgain(label string) string {
	spelled := label
	if s.target != nil {
		spelled = s.target.address()
	}
	line := s.app.commandLine(programName+" "+commandName(s.command), spelled)
	if operands := s.command.Flags().Args(); len(operands) > 0 {
		if again, ok := retyped(s.app.host, s.command, operands[0], spelled); ok {
			line = again
		}
	}
	return line
}

// clientReaderStep is the step for a Bucket the server refused to read. See
// api/v1/spec/cli/errors.md#the-client-reader-step.
func (s *session) clientReaderStep(ctx context.Context, details failureDetails) step {
	label := s.storageLabel(ctx, details.text("storage_id"))
	if s.target != nil && s.target.public == nil && s.target.path != "" && commandName(s.command) == "refresh" {
		return step{"to refresh it on this client", s.runAgain(label)}
	}
	return step{"to list it on this client", s.app.commandLine(programName+" inventory create", label)}
}

// otherMachine returns the slug of the machine of storage. ok is false unless
// storage is a Filesystem of a machine other than the server's.
func (s *session) otherMachine(ctx context.Context, storage apiv1.Storage) (string, bool) {
	if !s.ofAnotherMachine(ctx, storage) {
		return "", false
	}
	return s.machineSlug(ctx, storage.Filesystem.MachineID), true
}

// folderNoteSteps puts the first applicable listing step before registration.
func (s *session) folderNoteSteps(ctx context.Context, at resolved, register step) []step {
	target := at.address()
	if at.storage.InventoryID != nil {
		return []step{{"to see what is in it", s.app.commandLine(programName+" ls", target)}, register}
	}
	steps := s.noInventorySteps(ctx, at.storage, at.label(), target)
	if len(steps) > 0 {
		return []step{steps[0], register}
	}
	return []step{register}
}

// importAgainSteps are the steps of an INVALID_INVENTORY refusal. With
// cause not_one_filesystem they list the folder again so that it is
// imported, and for a listing of versions they list the bucket again.
// There are none otherwise.
func importAgainSteps(h host, details failureDetails) []step {
	if details.text("reason") == "versions_unsupported" {
		return []step{{"to import it", "list the bucket again without --all-versions"}}
	}
	if details.text("cause") != "not_one_filesystem" {
		return nil
	}
	list := h.commandLine("swath", "list", "--one-file-system")
	return []step{{"to import it", "list the folder again kept to one filesystem (" + list + ")"}}
}

func oneFilesystemStep(h host, slug string) []step {
	list := h.commandLine("swath", "list", "--one-file-system")
	return []step{{"to use it", fmt.Sprintf("list %s again kept to one filesystem (%s)", slug, list)}}
}

// describeNotUsable is INVENTORY_NOT_USABLE. inventory use asked to put
// the inventory in use, and refresh --inventory to read the inventory
// named; each is told why it cannot. Every other command read the
// inventory in use. A read that reached the multi-name limit needs no
// recovery steps. A listing whose key indexes need more memory than a
// read keeps can only stop being used. An unreadable listing gets three
// recovery steps, which for one that lacks entries (coverageReasons) replace it.
func (s *session) describeNotUsable(ctx context.Context, details failureDetails) failureText {
	if details.text("reason") == "multi_name_limit" {
		return failureText{sentence: "the listing is readable, but this read reached its limit on files with several names"}
	}

	slug := s.storageLabel(ctx, details.text("storage_id"))
	id := details.text("inventory_id")
	if details.text("cause") == storage.ReasonClientReader {
		return s.describeClientListing(ctx, details, slug, id)
	}
	if details.text("reason") == storage.UseRefusedEmptyListing {
		return s.describeEmptied(ctx, details, slug)
	}

	if s.command.CommandPath() == programName+" refresh" && s.command.Flags().Changed("inventory") {
		return s.describeNamedNotUsable(ctx, details, slug, id)
	}

	if s.command.CommandPath() == programName+" inventory use" {
		if details.text("reason") == "not_one_filesystem" {
			return failureText{sentence: id + " cannot be put in use: its listing was not kept to one filesystem", steps: oneFilesystemStep(s.app.host, slug)}
		}
		reasons := map[string]string{
			"other_storage":   "it lists another storage",
			"not_completed":   "it is not completed",
			"unreadable":      "its listing cannot be used as it is",
			"index_too_large": indexLimitReason,
		}
		reason, known := reasons[details.text("reason")]
		if !known {
			reason = details.text("reason")
		}
		if said, ok := coverageReasons[details.text("cause")]; ok {
			reason = said
		}
		return failureText{sentence: id + " cannot be put in use: " + reason}
	}

	if details.text("reason") == "outside_prefix" {
		scope := s.addressIn(ctx, details, details.text("scope_prefix"))
		target := s.pathTarget(ctx, details)
		return failureText{
			sentence: fmt.Sprintf("%s is not covered by the inventory in use (scope: %s)", printableTarget(target), printableTarget(scope)),
			steps: []step{
				{"to see what it covers", s.app.commandLine(programName+" ls", scope)},
				{"to see the listings of " + slug, s.app.commandLine(programName+" inventory list", slug)},
			},
		}
	}

	if details.text("reason") == "index_too_large" {
		return failureText{
			sentence: fmt.Sprintf("the inventory in use for %s cannot be read (%s): %s", slug, id, indexLimitReason),
			steps:    []step{{"to use none", s.app.commandLine(programName+" storage edit", slug) + " --no-inventory"}},
		}
	}

	anew := step{"to list it anew", s.app.commandLine(programName+" inventory create", slug)}
	if named, err := s.getStorage(ctx, details.text("storage_id")); err == nil {
		if machine, other := s.otherMachine(ctx, *named); other {
			anew.label = "to list it anew on " + printable(machine)
		}
	}
	none := step{"to use none", s.app.commandLine(programName+" storage edit", slug) + " --no-inventory"}
	if said, ok := coverageReasons[details.text("cause")]; ok {
		list, use := s.app.commandLine(programName+" inventory list", slug), s.app.commandLine(programName+" inventory use", "ID")
		return failureText{
			sentence: fmt.Sprintf("the inventory in use for %s cannot be read (%s): %s", slug, id, said),
			steps:    []step{anew, {"to use a complete listing", "find its ID with " + list + ", then " + use}, none},
		}
	}
	return failureText{
		sentence: fmt.Sprintf("the inventory in use for %s cannot be read (%s): its listing is gone, was replaced or cannot be opened", slug, id),
		steps:    []step{anew, none, {"to read it again", "put its listing back where it was"}},
	}
}

// describeEmptied is INVENTORY_NOT_USABLE for a refresh that found no files,
// where the inventory in use for slug has some. See
// api/v1/spec/cli/errors-inventories.md#a-refresh-that-found-no-files.
func (s *session) describeEmptied(ctx context.Context, details failureDetails, slug string) failureText {
	target, unread := printableTarget(s.pathTarget(ctx, details)), ""
	if path, ok := details["unread_path"].(string); ok {
		unread = printableTarget(s.addressIn(ctx, details, path))
	}
	found := "no files were found"
	if unread != "" {
		found += " (" + unread + " could not be read)"
	}
	text := failureText{sentence: fmt.Sprintf("%s was not refreshed: %s, and the inventory in use for %s has some", target, found, slug)}
	if named, err := s.getStorage(ctx, details.text("storage_id")); err == nil && named.Filesystem != nil {
		text.steps = append(text.steps, mountStep(named.Filesystem.Path))
	}
	if unread != "" {
		text.steps = append(text.steps, step{"if " + unread + " holds files", "run Varve as a user that can read it"})
	}
	text.steps = append(text.steps, step{"if its files are gone", s.app.commandLine(programName+" inventory create", slug)})
	return text
}

// mountStep is the step for a Filesystem recorded at path that was found
// without a file, as the folder its disk is mounted over is.
func mountStep(path string) step {
	return step{"if its disk is not mounted at " + printable(path), "mount it, then run the command again"}
}

// describeClientListing is INVENTORY_NOT_USABLE for a listing in a Bucket that
// only the client reads. See
// api/v1/spec/cli/errors-inventories.md#a-listing-in-a-bucket-only-the-client-reads.
func (s *session) describeClientListing(ctx context.Context, details failureDetails, slug, id string) failureText {
	text := failureText{steps: s.clientListingSteps(ctx, details, slug)}
	reason := "its listing is in " + s.storageLabel(ctx, details.text("bucket_storage_id")) + ", which only the client reads"
	switch path := s.command.CommandPath(); {
	case path == programName+" inventory use":
		text.sentence = id + " cannot be put in use: " + reason
	case path == programName+" refresh" && s.command.Flags().Changed("inventory"):
		text.sentence = id + " cannot be read here: " + reason
	default:
		text.sentence = fmt.Sprintf("the inventory in use for %s cannot be read (%s): %s", slug, id, reason)
	}
	return text
}

// clientListingSteps are the steps of such a listing of the storage slug.
// details name its Bucket.
func (s *session) clientListingSteps(ctx context.Context, details failureDetails, slug string) []step {
	bucket := s.storageLabel(ctx, details.text("bucket_storage_id"))
	return []step{
		{"to let the server read it", s.app.commandLine(programName+" storage edit", bucket, "--reader", string(storage.ReaderServer))},
		{"to import a copy", "download the listing, then " + s.app.commandLine(programName+" inventory import", slug, "FOLDER")},
		{"to use another inventory", s.app.commandLine(programName+" inventory list", slug)},
	}
}

// indexLimitReason is INVENTORY_NOT_USABLE's reason index_too_large in words.
const indexLimitReason = "its listing's key indexes need more memory than a read keeps"

// coverageReasons are INVENTORY_NOT_USABLE's causes for what a listing covers, in
// words. No read takes such a listing, wherever its files are.
var coverageReasons = map[string]string{
	storage.UseCauseIncomplete:    "its listing ended before it covered the storage",
	storage.UseCauseUnreadEntries: "its listing could not read every entry of the storage",
}

// describeNamedNotUsable is INVENTORY_NOT_USABLE for refresh --inventory:
// the inventory named cannot serve the path typed, for the reason in
// words, and the listings of the storage are where to look for another.
func (s *session) describeNamedNotUsable(ctx context.Context, details failureDetails, slug, id string) failureText {
	var reason string
	switch details.text("reason") {
	case "other_storage":
		reason = "it lists another storage"
	case "not_completed":
		reason = "it is not completed"
	case "outside_prefix":
		reason = fmt.Sprintf("it lists %s, and %s is not in that folder",
			printableTarget(s.addressIn(ctx, details, details.text("scope_prefix"))),
			printableTarget(s.pathTarget(ctx, details)))
	case "unreadable":
		reason = "its listing cannot be used as it is"
		if said, ok := coverageReasons[details.text("cause")]; ok {
			reason = said
		}
	case "index_too_large":
		reason = indexLimitReason
	default:
		reason = details.text("reason")
	}

	return failureText{
		sentence: id + " cannot be read here: " + reason,
		steps:    []step{{"to see the listings of " + slug, s.app.commandLine(programName+" inventory list", slug)}},
	}
}
