// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"net/url"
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
		if details.text("reason") == "region_redirect" {
			return failureText{
				sentence: "S3 region discovery failed for " + details.text("uri"),
				steps:    []step{{"to name its region", "repeat the command with --s3-region REGION"}},
			}
		}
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
	case apierr.CodeInventoryInProgress:
		slug := s.storageLabel(ctx, details.text("storage_id"))
		id := details.text("inventory_id")
		if s.command.CommandPath() == programName+" inventory analyze" {
			return failureText{
				sentence: fmt.Sprintf("%s already has another analysis in progress (of %s)", slug, id),
				steps:    []step{{"to stop that analysis", s.app.commandLine(programName+" inventory cancel", id)}},
			}
		}
		return failureText{
			sentence: fmt.Sprintf("%s already has an inventory in progress (%s)", slug, id),
			steps:    []step{{"to stop that inventory", s.app.commandLine(programName+" inventory cancel", id)}},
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
