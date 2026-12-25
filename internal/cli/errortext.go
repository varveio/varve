// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// describe makes a failure's sentence and steps from its code and details,
// by the table `errors` of cli.yaml, so a path is printed as a TARGET and a
// step is a command that can be run. A code the table does not list, and
// one whose details are not what the table needs, prints the message as
// the server wrote it. Text is escaped where it is written; a command in a
// step is made by commandLine.
func (s *session) describe(ctx context.Context, failure *apierr.Error) failureText {
	return s.describeWithDetails(ctx, failure, failureDetails(failure.Details()))
}

func (s *session) describeWithDetails(ctx context.Context, failure *apierr.Error, details failureDetails) failureText {
	message := failureText{sentence: failure.Message()}

	if s.target != nil && s.target.public != nil && details.text("uri") != "" {
		return message
	}
	switch failure.Code() {
	case apierr.CodeInvalidRequest:
		return s.describeInvalidRequest(ctx, details, message)
	case apierr.CodeInvalidKey:
		return describeKey(details, message)
	case apierr.CodeUnauthorized:
		return s.describeUnauthorized()
	case apierr.CodeNotFound:
		text := failureText{sentence: fmt.Sprintf("the server at %s has no such operation; it may be another version of "+programName, redactedEndpoint(s.endpoint))}
		if endpoint, err := url.Parse(s.endpoint); err == nil && (endpoint.Scheme == "http" || endpoint.Scheme == "https") && strings.HasSuffix(strings.TrimSuffix(endpoint.Path, "/"), "/api/v1") {
			text.steps = []step{{text: "give the server's base address without /api/v1: Varve adds the API path"}}
		}
		return text
	case apierr.CodeStorageNotFound:
		return failureText{
			sentence: fmt.Sprintf("no Filesystem or Bucket is called %q", details.text("storage")),
			steps:    []step{{"to see what is recorded", programName + " storage list"}},
		}
	case apierr.CodeMachineNotFound:
		if details.isNull("machine") {
			text := failureText{
				sentence: "this record has no machine yet",
				steps:    []step{{"to name it", programName + " machine edit --slug SLUG"}},
			}
			if s.endpoint != "" {
				text.steps = append(text.steps, nameThisMachineStep)
			}
			return text
		}
		return failureText{sentence: fmt.Sprintf("no machine is called %q", details.text("machine"))}
	case apierr.CodeCloudAccountNotFound:
		return failureText{
			sentence: fmt.Sprintf("no cloud account is called %q", details.text("cloud_account")),
			steps:    []step{{"to see what is recorded", programName + " cloud-account list"}},
		}
	case apierr.CodePathNotRegistered:
		return s.describeNotRegistered(ctx, details)
	case apierr.Code(apiv1.ErrorCodeINVENTORYNOTFOUND):
		return failureText{
			sentence: "no inventory has the ID " + details.text("inventory"),
			steps:    []step{{"to see what is recorded", programName + " inventory list"}},
		}
	case apierr.CodePathHasMetadata:
		return s.describeHasMetadata(ctx, details)
	case apierr.CodePathAlreadyRegistered:
		return failureText{
			sentence: printableTarget(s.pathTarget(ctx, details)) + " is registered already",
			steps:    []step{{"to see the registration", s.app.commandLine(programName+" show", s.pathTarget(ctx, details))}},
		}
	case apierr.CodePathIsRoot:
		storage := s.storageAt(ctx, details.text("storage_id"))
		root, label := storage.at(""), storage.label()
		if commandName(s.command) == "relink" {
			return failureText{sentence: fmt.Sprintf("%s is the root of %s and is not relinked", root, label)}
		}
		return failureText{
			sentence: fmt.Sprintf("%s is the root of %s and goes when the storage is removed", root, label),
			steps:    []step{{"to remove the storage", s.app.commandLine(programName+" storage remove", label)}},
		}
	case apierr.CodeInventoryRequired:
		return s.describeInventoryRequired(ctx, details, message)
	case apierr.CodeSlugInUse:
		return failureText{sentence: fmt.Sprintf("the slug %q is the %s %s", details.text("slug"), resourceWord(details.text("resource")), details.text("slug"))}
	case apierr.CodeSlugRequired:
		return describeSlugRequired(details)
	case apierr.CodeStorageNotEmpty:
		return s.describeNotEmpty(ctx, details)
	case apierr.CodeStorageUnreachable:
		return s.describeUnreachable(ctx, details, message)
	case apierr.CodeOnOtherMachine:
		return s.describeOtherMachine(ctx, details)
	case apierr.CodeMarkerConflict:
		return s.describeMarkerConflict(ctx, details, message)
	case apierr.CodeCloudAccountInUse:
		return s.describeAccountInUse(ctx, details)
	case apierr.Code(apiv1.ErrorCodeINVENTORYACTIVE):
		slug := s.storageLabel(ctx, details.text("storage_id"))
		id := details.text("inventory_id")
		return failureText{
			sentence: fmt.Sprintf("%s is being listed (%s)", slug, id),
			steps:    []step{{"to stop that listing", s.app.commandLine(programName+" inventory cancel", id)}},
		}
	case apierr.Code(apiv1.ErrorCodeINVENTORYINUSE):
		slug := s.storageLabel(ctx, details.text("storage_id"))
		return failureText{
			sentence: fmt.Sprintf("%s is the inventory in use for %s", details.text("inventory_id"), slug),
			steps: []step{
				{"to use another", programName + " inventory use INVENTORY"},
				{"to use none", s.app.commandLine(programName+" storage edit", slug) + " --no-inventory"},
			},
		}
	case apierr.Code(apiv1.ErrorCodeSTORAGENOTLISTABLE):
		if s.bucketReadCommand() {
			message.steps = []step{{"to use a listing made elsewhere", programName + " inventory import --help"}}
		} else if s.command.CommandPath() == programName+" ls" {
			message.steps = []step{{"to read it from its inventory", "leave out --live"}}
		}
		return message
	case apierr.Code(apiv1.ErrorCodeINVENTORYNOTUSABLE):
		return s.describeNotUsable(ctx, details)
	case apierr.CodeInvalidInventory:
		message.steps = importAgainSteps(s.app.host, details)
		return message
	case apierr.Code(apiv1.ErrorCodeINCOMPLETECOVERAGE):
		text := failureText{sentence: printableTarget(s.pathTarget(ctx, details)) + " could not be read in full; nothing was written"}
		if full, _ := s.command.Flags().GetBool("require-full"); full {
			text.steps = []step{{"to keep what can be read, as a lower bound", "leave out --require-full"}}
		}
		return text
	case apierr.CodeUsageReadLimit:
		switch details.text("reason") {
		case "not_registered", "not_analyzed", "detail_not_stored":
			return s.describeUsageReadLimit(ctx, details)
		}
		// A reason the command does not know is told in the server's words.
		return message
	case apierr.CodeInventoryConflict:
		// A count refused because the inventory in use or the registered
		// paths changed as it read stored nothing: a count now reads
		// what they are now.
		reason := details.text("reason")
		if s.command.CommandPath() == programName+" inventory analyze" && (reason == "registrations" || reason == "inventory") && !s.serverReadOnly(ctx) {
			storage := s.storageLabel(ctx, details.text("storage_id"))
			message.steps = []step{{"to analyze again", s.app.commandLine(programName+" inventory analyze", storage)}}
		}
		return message
	case apierr.CodePathRefreshConflict:
		return s.describePathRefreshConflict(ctx, details, message)
	case apierr.CodeCanceled:
		return failureText{sentence: "canceled"}
	case apierr.CodeInternal:
		message.steps = faultSteps()
		return message
	case apierr.CodeNotAMount:
		text := failureText{sentence: fmt.Sprintf("%s is not the top of a mount; its disk is mounted at %s", details.text("path"), details.text("mount_path"))}
		if s.command.CommandPath() == programName+" storage add" && s.command.Flags().Changed("mount-only") {
			// Leaving out --mount-only would add the disk that holds the folder,
			// which a disk unplugged since a step named it leaves.
			text.steps = []step{{text: "no disk is mounted at " + details.text("path")}}
		}
		return text
	default:
		return message
	}
}

// faultSteps are the steps of INTERNAL.
func faultSteps() []step {
	return []step{
		{text: "this is a fault in " + programName + "; --verbose shows the request"},
		{text: "report it with " + programName + " version output at https://github.com/varveio/varve/issues"},
	}
}

// describeUsageReadLimit is USAGE_READ_LIMIT for people: why the stored
// totals of a path above the limit do not answer, and what does
// (api/v1/spec/cli/errors-inventories.md, *The usage read limit
// sentence*).
func (s *session) describeUsageReadLimit(ctx context.Context, details failureDetails) failureText {
	target := printableTarget(s.pathTarget(ctx, details))
	limit := FormatCount(details.count("limit_files"))
	storage := strings.TrimSuffix(s.addressIn(ctx, details, ""), ":")
	count := s.app.commandLine(programName+" inventory analyze", storage)
	// A read-only server analyzes nothing, so no step analyzes through one.
	writes := !s.serverReadOnly(ctx)
	if details.text("reason") == "not_registered" {
		text := failureText{sentence: target + " has no stored totals: it holds more than " + limit + " objects, and it is not registered"}
		if writes {
			// An analysis registers every folder this large, but not
			// from a truncated inventory or above its own minimum:
			// registering the path always gives it stored totals.
			text.steps = []step{{"to store its totals", count}, {"if it still has none", s.app.commandLine(programName+" register", s.pathTarget(ctx, details))}}
		}
		return text
	}
	if details.text("reason") == "not_analyzed" {
		text := failureText{sentence: target + " holds more than " + limit + " files, and it has no stored totals for the inventory in use and the paths registered now"}
		if writes {
			text.steps = []step{{"to store its totals", count}}
		}
		return text
	}
	text := failureText{sentence: target + " holds more than " + limit + " files, and its stored totals do not answer this: a filter, a deeper tree, the largest items and some orders need each file"}
	switch {
	case !s.duAsksForFiles():
		// A plain du was refused: its stored totals list fewer
		// folders than there are, which an analysis replaces.
		if writes {
			text.steps = []step{{"to store them again", count}}
		}
	default:
		text.steps = []step{{"to see what its stored totals hold", s.app.commandLine(programName+" du", s.pathTarget(ctx, details))}}
	}
	return text
}

// duAsksForFiles reports whether the command asks getUsage for what only
// each file answers, so that a plain `varve du TARGET` asks for less: any
// command but du, or du with a filter, a depth above 1 or an order.
func (s *session) duAsksForFiles() bool {
	if commandName(s.command) != "du" {
		return true
	}
	flags := s.command.Flags()
	depth, _ := flags.GetString("depth")
	return flags.Changed("query") || flags.Changed("tag") || flags.Changed("sort") || depth != "" && depth != "0" && depth != "1"
}

// failureDetails reads an error's details by name.
type failureDetails map[string]any

func (d failureDetails) text(name string) string {
	switch value := d[name].(type) {
	case string:
		return value
	case nil:
		return ""
	default:
		return fmt.Sprint(value)
	}
}

func (d failureDetails) isNull(name string) bool {
	value, present := d[name]
	return !present || value == nil
}

func (d failureDetails) count(name string) int64 {
	switch value := d[name].(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	case []any:
		return int64(len(value))
	case []string:
		return int64(len(value))
	default:
		return 0
	}
}

// pathTarget is details.path printed as a TARGET with the slug of
// details.storage_id, or of the target typed.
func (s *session) pathTarget(ctx context.Context, details failureDetails) string {
	return s.addressIn(ctx, details, details.text("path"))
}

func (s *session) addressIn(ctx context.Context, details failureDetails, path string) string {
	if id := details.text("storage_id"); id != "" {
		return s.rowAddress(ctx, id, path)
	}
	if s.target != nil {
		return s.target.at(path)
	}

	return path
}

func describeKey(details failureDetails, message failureText) failureText {
	key := details.text("key")
	switch details.text("reason") {
	case "grammar":
		return failureText{
			sentence: fmt.Sprintf("%q is not a valid key", key),
			steps:    []step{{"a key has", "lowercase letters, digits, . _ and -, and starts with a letter or digit"}},
		}
	case "reserved":
		return failureText{
			sentence: fmt.Sprintf("%q is one of Varve's own keys", key),
			steps:    []step{{text: "keys that begin " + storage.ReservedKeyPrefix + " are set by Varve"}},
		}
	default:
		return message
	}
}

func (s *session) describeNotRegistered(ctx context.Context, details failureDetails) failureText {
	path := s.pathTarget(ctx, details)
	text := failureText{sentence: printableTarget(path) + " is not registered"}
	// Where the key's folder is what exists, the step names the folder
	// in place of registering the key.
	if details.text("folder_path") != "" {
		if named, ok := s.folderStep(details.text("storage_id"), details.text("path")); ok {
			text.steps = append(text.steps, named)
			return text
		}
	}
	if !details.isNull("nearest_registered_path") {
		text.steps = append(text.steps, step{"nearest registered path", printableTarget(s.addressIn(ctx, details, details.text("nearest_registered_path")))})
	}
	if !s.serverReadOnly(ctx) {
		text.steps = append(text.steps, step{"to register it", s.app.commandLine(programName+" register", path)})
	}

	return text
}

func (s *session) describeHasMetadata(ctx context.Context, details failureDetails) failureText {
	path := s.pathTarget(ctx, details)
	var has []string
	if described, _ := details["description"].(bool); described {
		has = append(has, "a description")
	}
	if tags := details.count("tag_keys"); tags > 0 {
		has = append(has, plural(tags, "tag"))
	}
	if attributes := details.count("attribute_keys"); attributes > 0 {
		has = append(has, plural(attributes, "attribute"))
	}

	return failureText{
		sentence: printableTarget(path) + " has " + joinAnd(has),
		steps:    []step{{"to unregister it and delete them", s.app.commandLine(programName+" unregister", path, "--force")}},
	}
}

// joinAnd joins words by ", " and a last " and ".
func joinAnd(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}

	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// describeMarkerConflict is the message, with the step that moves the
// Filesystem the marker names to the disk storage add met it on, when
// that Filesystem is recorded at another path of this machine.
func (s *session) describeMarkerConflict(ctx context.Context, details failureDetails, message failureText) failureText {
	if s.command.CommandPath() != programName+" storage add" || details.text("reason") != "recorded_elsewhere" || details.text("slug")+details.text("storage_id") == "" {
		return message
	}

	message.steps = []step{{"if this is that disk, move it", s.app.commandLine(programName+" storage edit", s.detailsLabel(ctx, details), "--path", details.text("found_path"))}}

	return message
}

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
		readCommand := s.command.Name() == "ls" || s.command.Name() == "du" || s.command.Name() == "summary"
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
func (s *session) noInventorySteps(ctx context.Context, storage apiv1.Storage, label, target string) []step {
	if s.serverReadOnly(ctx) {
		return nil
	}
	if isDirectoryBucket(storage) {
		return nil
	}
	if fs := storage.Filesystem; fs != nil {
		if s.namedHere(ctx).holds(fs.MachineID) {
			// This machine lists its disk; no server reads it live.
			return []step{{"to take an inventory", s.app.commandLine(programName+" inventory create", label)}}
		}
		record, err := s.getRecord(ctx)
		if err != nil || record.OwnMachine == nil || record.OwnMachine.ID != fs.MachineID {
			return nil
		}
	}

	var steps []step
	if target != "" && storage.LiveListing && s.serverReadsLive(ctx, storage) {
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
// read keeps can only stop being used. An unreadable listing gets the
// three recovery steps.
func (s *session) describeNotUsable(ctx context.Context, details failureDetails) failureText {
	if details.text("reason") == "multi_name_limit" {
		return failureText{sentence: "the listing is readable, but this read reached its limit on files with several names"}
	}

	slug := s.storageLabel(ctx, details.text("storage_id"))
	id := details.text("inventory_id")
	if details.text("cause") == storage.ReasonClientReader {
		return s.describeClientListing(ctx, details, slug, id)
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
	return failureText{
		sentence: fmt.Sprintf("the inventory in use for %s cannot be read (%s): its listing is gone, was replaced or cannot be opened", slug, id),
		steps: []step{
			anew,
			{"to use none", s.app.commandLine(programName+" storage edit", slug) + " --no-inventory"},
			{"to read it again", "put its listing back where it was"},
		},
	}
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

// resourceWord is a resource of SLUG_REQUIRED and SLUG_IN_USE in words.
func resourceWord(resource string) string {
	switch resource {
	case "filesystem":
		return "Filesystem"
	case "bucket":
		return "Bucket"
	case "cloud_account":
		return "cloud account"
	default:
		return resource
	}
}

func describeSlugRequired(details failureDetails) failureText {
	resource := resourceWord(details.text("resource"))
	if details.isNull("candidate") {
		return failureText{
			sentence: "this " + resource + " needs a slug",
			steps:    []step{slugStep(details.text("resource"), "SLUG")},
		}
	}

	candidate := details.text("candidate")
	reason := map[string]string{
		"invalid":  "it is not a valid slug",
		"reserved": "it is reserved",
		"in_use":   "it is in use",
	}[details.text("reason")]
	if reason == "" {
		reason = details.text("reason")
	}

	suggestion := suggestSlug(candidate)
	if suggestion == "" || suggestion == candidate {
		suggestion = "SLUG"
	}

	return failureText{
		sentence: fmt.Sprintf("%q cannot be the slug of this %s: %s", candidate, resource, reason),
		steps:    []step{slugStep(details.text("resource"), suggestion)},
	}
}

func slugStep(resource, suggestion string) step {
	if resource == "machine" {
		return step{"to name the machine", programName + " machine edit --slug " + shellWord(suggestion, false)}
	}

	return step{"to give it one", "--slug " + shellWord(suggestion, false)}
}

// suggestSlug is a candidate in lowercase with every run of characters a
// slug cannot have replaced by "-", when that is a valid slug.
func suggestSlug(candidate string) string {
	var out strings.Builder
	dash := false
	for _, r := range strings.ToLower(candidate) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			out.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			out.WriteByte('-')
			dash = true
		}
	}

	suggestion := out.String()
	if !storage.ValidSlug(suggestion) || storage.ReservedSlug(suggestion) {
		return ""
	}

	return suggestion
}

func (s *session) describeNotEmpty(ctx context.Context, details failureDetails) failureText {
	slug := s.storageLabel(ctx, details.text("storage_id"))
	var has []string
	if paths := details.count("path_count"); paths > 0 {
		has = append(has, plural(paths, "registered path"))
	}
	if count := details.count("inventory_count"); count > 0 {
		has = append(has, inventories(count))
	}

	return failureText{
		sentence: slug + " has " + strings.Join(has, " and "),
		steps:    []step{{"to remove it with them", s.app.commandLine(programName+" storage remove", slug) + " --force"}},
	}
}

func (s *session) describeUnreachable(ctx context.Context, details failureDetails, message failureText) failureText {
	cause := details.text("reason")
	reason := map[string]string{
		"not_a_mount":       "nothing is mounted at its path",
		"marker_missing":    "its disk has no marker",
		"marker_mismatch":   "its disk has another Filesystem's marker",
		"marker_unreadable": "its marker cannot be read",
		"not_found":         "the provider has no such bucket",
		"access_denied":     "access was denied",
		"network":           "the provider could not be reached",
	}[cause]
	if cause == "region_redirect" {
		label := s.storageLabel(ctx, details.text("storage_id"))
		return failureText{sentence: label + " cannot be reached: " + message.sentence, steps: []step{regionRepair(s.app.host, label, details)}}
	}
	if cause == "host_not_found" {
		return s.describeHostNotFound(ctx, details)
	}
	if reason == "" {
		return message
	}

	id := details.text("storage_id")
	if cause == "access_denied" && commandName(s.command) == "storage add" && typedFlags(s.command.Flags())("lookup-location") {
		// The lookup runs before the Bucket is recorded.
		anonymous, _ := s.command.Flags().GetBool("anonymous")
		reason = bucketAccessDeniedReason(anonymous)
		return failureText{sentence: id + " cannot be reached: " + reason}
	}

	label := s.storageLabel(ctx, id)
	storage, err := s.getStorage(ctx, id)
	if cause == "access_denied" && err == nil && storage.Kind == apiv1.StorageKindBucket {
		anonymous, _ := s.command.Flags().GetBool("anonymous")
		reason = bucketAccessDeniedReason(anonymous || storage.Anonymous)
	}

	text := failureText{sentence: label + " cannot be reached: " + reason}
	if err == nil && storage.Filesystem != nil {
		text.steps = []step{{"to see its disks", programName + " machine check"}}
	}

	return text
}

func regionRepair(h host, slug string, details failureDetails) step {
	if region := details.text("region"); region != "" {
		return step{"to fix the region", h.commandLine(programName+" storage edit", slug, "--s3-region", region)}
	}
	return step{"to check the region", "repeat storage add with --lookup-location"}
}

func bucketAccessDeniedReason(anonymous bool) string {
	if anonymous {
		return "anonymous listing was denied, so check that this bucket allows public listing."
	}
	return "access was denied or credentials were unavailable. Check the bucket policy and the credentials available to the Varve server (or the command when no server is used)."
}

func (s *session) bucketReadCommand() bool {
	switch commandName(s.command) {
	case "ls", "du", "summary":
		live, _ := s.command.Flags().GetBool("live")
		return !(s.command.Name() == "ls" && live) && s.target != nil && s.target.storage.Kind == apiv1.StorageKindBucket
	}
	return false
}

// describeHostNotFound names the Bucket's host that did not resolve and
// the setting that likely made it wrong, with the step that changes it
// where storage edit has one. A Bucket that cannot be read again is
// named with its host alone.
func (s *session) describeHostNotFound(ctx context.Context, details failureDetails) failureText {
	slug := s.storageLabel(ctx, details.text("storage_id"))
	text := failureText{sentence: slug + " cannot be reached: the host " + details.text("host") + " was not found"}

	named, err := s.getStorage(ctx, details.text("storage_id"))
	if err != nil {
		return text
	}

	switch {
	case isProtocol(*named, storage.BucketProviderS3) && optionOf(*named, storage.OptionEndpointURL) == "":
		text.sentence += "; its region or endpoint is likely wrong"
		text.steps = []step{{"to change its region", s.app.commandLine(programName+" storage edit", slug) + " --s3-region REGION"}}
	case isProtocol(*named, storage.BucketProviderS3):
		text.sentence += "; its endpoint is likely wrong"
		text.steps = []step{{"to use another endpoint", "add the Bucket again with --endpoint-url"}}
	case isProtocol(*named, storage.BucketProviderAzure):
		text.sentence += "; its storage account name is likely wrong"
	}

	return text
}

// describeUnauthorized tells a token that was refused from one that was
// never sent.
func (s *session) describeUnauthorized() failureText {
	endpoint := redactedEndpoint(s.endpoint)
	if s.app.sentToken {
		return failureText{
			sentence: fmt.Sprintf("the server at %s requires a valid token", endpoint),
			steps:    []step{{"to supply its current token", "--token-file FILE"}},
		}
	}

	return failureText{
		sentence: fmt.Sprintf("the server at %s needs a token", endpoint),
		steps:    []step{{"to give it", "--token-file FILE, or VARVE_TOKEN_FILE"}},
	}
}

// describeInvalidRequest is the server's message, with the step the
// contract gives for a refusal the user can act on. A member the command
// gives by a flag is named as that flag. A cloud account of another provider
// is told in place of the message.
func (s *session) describeInvalidRequest(ctx context.Context, details failureDetails, message failureText) failureText {
	command := commandName(s.command)
	field := details.text("field")
	message.sentence = s.memberAsFlag(field, message.sentence)

	switch {
	case command == "storage add" && field == "uri":
		message.sentence = s.memberAsOperand(field, message.sentence)
	case command == "storage add" && field == "filesystem.path":
		message.sentence = s.memberAsOperand(field, message.sentence)
		message.steps = []step{{"to add a folder", "choose an existing folder that is not a symbolic link"}}
	case (command == "storage add" || command == "storage edit") && field == "cloud_account_id":
		if needs, ok := s.link.otherProvider(); ok {
			return failureText{
				sentence: "this " + needs.bucket + " bucket needs " + needs.account,
				steps:    []step{{"to link it", "choose an account for the same provider"}},
			}
		}
	case command == "register" && s.command.Flags().Changed("file") && !details.isNull("limit_bytes"):
		message.steps = []step{{"to register them all", "give the paths in several files, each under 1 MiB"}}
	case details.text("reason") == storage.ReasonClientReader:
		message.steps = []step{s.clientReaderStep(ctx, details)}
	}

	return message
}

// memberAsOperand is message with the member field it starts with named as
// the word typed for the command's operand.
func (s *session) memberAsOperand(field, message string) string {
	if rest, found := strings.CutPrefix(message, `"`+field+`" `); found {
		return fmt.Sprintf("%q %s", displayWord(s.command.Flags().Arg(0)), rest)
	}
	return message
}

// memberFlags is the flag that gives a request member, for the members
// whose refusals the text names by flag.
var memberFlags = map[string]string{
	"anonymous":            "anonymous",
	"cloud_account_id":     "cloud-account",
	"description":          "description",
	"manifest_digest":      "expected-digest",
	"filesystem.path":      "path",
	"inventory_id":         "inventory",
	"pattern_counts":       "pattern-counts",
	"max_duration_seconds": "max-duration",
	"max_entry_count":      "max-entries",
	"provider_account_id":  "account-id",
	"refresh":              "no-refresh",
	"register_limit":       "register-limit",
	"register_min_objects": "register-min-objects",
	"require_full":         "require-full",
	"slug":                 "slug",
}

// bareRefusals lists the words this formatter recognizes after an
// unquoted member name.
var bareRefusals = []string{"is ", "must ", "needs "}

// gcsLocationRefusals are the refusals of a GCS location type, after its
// member, that name the location by its member too; the command line names
// it by its flag.
var gcsLocationRefusals = []string{
	`is needed with "pricing_settings.location": region, dual-region or multi-region`,
	`needs "pricing_settings.location"`,
}

// memberAsFlag is message with the member field it starts with named as
// the command's flag for it, as cli.yaml's INVALID_REQUEST says: the
// member quoted, or unquoted and followed by one of bareRefusals. In
// gcsLocationRefusals the location is named as its flag too; nothing else
// in the rest, which can echo a value as typed, is rewritten. A member the
// command has no flag for is left as the server named it.
func (s *session) memberAsFlag(field, message string) string {
	flag := memberFlags[field]
	if flag == "" {
		flag = settingFlag(s.storageProtocol, field)
	}
	if flag == "" || s.command.Flags().Lookup(flag) == nil {
		return message
	}

	if rest, found := strings.CutPrefix(message, `"`+field+`" `); found {
		if field == "pricing_settings.location_type" && slices.Contains(gcsLocationRefusals, rest) {
			rest = strings.Replace(rest, `"pricing_settings.location"`, "--gcs-location", 1)
		}
		return "--" + flag + " " + rest
	}
	if rest, found := strings.CutPrefix(message, field+" "); found {
		for _, refusal := range bareRefusals {
			if strings.HasPrefix(rest, refusal) {
				return "--" + flag + " " + rest
			}
		}
	}

	return message
}

// providerAccount is a Bucket's provider and the provider of the cloud
// account it takes, as people name them.
type providerAccount struct {
	bucket  string
	account string
	cloud   apiv1.CloudProvider
}

var providerAccounts = map[string]providerAccount{
	"s3":         {"Amazon S3", "an AWS account", apiv1.CloudProviderAws},
	"gcs":        {"Google Cloud Storage", "a Google Cloud account", apiv1.CloudProviderGcp},
	"azure_blob": {"Azure Blob Storage", "an Azure account", apiv1.CloudProviderAzure},
}

// accountLink is the provider of the Bucket storage add or storage edit
// links to a cloud account and the provider of that account, as the
// command resolved them for its request.
type accountLink struct {
	bucket  string
	account apiv1.CloudProvider
}

// otherProvider is what the Bucket needs, when the account is of another
// provider. It is false when the command linked no account, and for an
// account of the Bucket's own provider, which was refused for another
// reason.
func (link accountLink) otherProvider() (providerAccount, bool) {
	needs, known := providerAccounts[link.bucket]
	if !known || link.account == needs.cloud {
		return providerAccount{}, false
	}

	return needs, true
}

func (s *session) describeOtherMachine(ctx context.Context, details failureDetails) failureText {
	// An older server names the machine itself, in machine, and gives no ID.
	machine := details.text("machine")
	if id := details.text("machine_id"); id != "" {
		machine = s.machineSlug(ctx, id)
	}
	if details.isNull("storage_id") {
		return failureText{sentence: machine + " is not the machine this record is on"}
	}

	label := s.storageLabel(ctx, details.text("storage_id"))
	if s.ofNamedMachine(ctx, details.text("storage_id")) {
		return s.describeHereDisk(ctx, label, details)
	}
	text := failureText{sentence: fmt.Sprintf("%s is a disk of the machine %s, not of the one this record is on", label, machine)}
	switch commandName(s.command) {
	case "ls", "du", "summary":
		if s.target != nil && s.target.storage.InventoryID != nil {
			text.steps = []step{{"to read it from its inventory", "leave out --live"}}
		} else {
			// No server reads it live.
			text.steps = []step{listOnMachineStep(s.app.host, machine, label)}
		}
	case "refresh", "inventory create":
		// Only the machine that has the disk reads it, by its marker.
		if marker, ok := s.markerStep(ctx, details.text("storage_id")); ok {
			text.steps = append(text.steps, marker)
		}
		text.steps = append(text.steps, step{"to run it on " + printable(machine), s.runAgain(label)})
	case "inventory resume":
		text.steps = []step{listOnMachineStep(s.app.host, machine, label)}
	}

	return text
}

func (s *session) describeAccountInUse(ctx context.Context, details failureDetails) failureText {
	count := details.count("bucket_count")
	slug := details.text("cloud_account_id")
	if account, ok := s.cloudAccountSlug(ctx, slug); ok {
		slug = account
	}

	sentence := FormatCount(count) + " Buckets belong to " + slug
	switch {
	case details.isNull("bucket_count"):
		sentence = "Buckets belong to " + slug
	case count == 1:
		sentence = "1 Bucket belongs to " + slug
	}

	return failureText{
		sentence: sentence,
		steps:    []step{{"to unlink one", programName + " storage edit BUCKET --remove-cloud-account"}},
	}
}

// cloudAccountSlug reads a cloud account's slug by its ID.
func (s *session) cloudAccountSlug(ctx context.Context, id string) (string, bool) {
	if id == "" {
		return "", false
	}
	response, err := s.client.GetCloudAccountWithResponse(ctx, id)
	if err != nil || response.JSON200 == nil {
		return "", false
	}

	return string(response.JSON200.Slug), true
}

// describePathRefreshConflict words PATH_REFRESH_CONFLICT for a client's
// refresh. A reason the command does not know keeps the server's words.
func (s *session) describePathRefreshConflict(ctx context.Context, details failureDetails, message failureText) failureText {
	target := printableTarget(s.pathTarget(ctx, details))
	switch details.text("reason") {
	case "path_registered":
		message.sentence = target + ", or a path under it, was registered while " + target + " was read"
	case "expired":
		message.sentence = "the refresh plan of " + target + " expired"
	case "plan_used":
		message.sentence = "the refresh plan of " + target + " was used already"
	}
	message.steps = []step{{"to refresh it again", s.app.commandLine(programName+" refresh", s.pathTarget(ctx, details))}}
	return message
}
