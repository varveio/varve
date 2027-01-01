// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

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
		if cause == "marker_missing" || cause == "marker_mismatch" {
			text.steps = append(text.steps, itsDisk(storage.Filesystem.Path))
		}
		if cause == "marker_missing" {
			text.steps = append(text.steps, replaceStep(s.app.host, *storage))
		}
		if cause == "marker_unreadable" {
			text.steps = append(text.steps, repairStep(*storage))
		}
		text.steps = append(text.steps, step{"to see its disks", programName + " machine check"})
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
	case "ls", "du", "patterns":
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
		return fmt.Sprintf("%q %s", displayOperand(s.command.Flags().Arg(0)), rest)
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
	case "ls", "du", "patterns":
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
