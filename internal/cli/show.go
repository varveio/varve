// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
)

// readLimit bounds one command that reads the record.
const readLimit = 30 * time.Second

func (a *app) newShow() *cobra.Command {
	command := &cobra.Command{
		Use:   "show TARGET",
		Short: "Show one registered path",
		Args:  operands([]string{"TARGET"}, 0, false),
	}
	operationCommand(command)
	setSingleRecordTSV(command)
	var includeAutomatic bool
	command.Flags().BoolVar(&includeAutomatic, "include-automatic", false, "Also show a folder an inventory count registered automatically")

	command.RunE = func(command *cobra.Command, args []string) error {
		typed, err := a.readTarget(args[0])
		if err != nil {
			return err
		}

		return a.run(command, readRecord, readLimit, func(ctx context.Context, s *session) error {
			at, err := s.resolve(ctx, typed)
			if err != nil {
				return err
			}

			params := apiv1.GetPathParams{Path: at.path}
			if includeAutomatic {
				params.IncludeAutomatic = new(true)
			}
			response, err := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &params)
			if err != nil {
				at, _ = s.refusedFor(at, "", err)
				return s.explainUnregisteredShow(ctx, at, err)
			}
			if response.JSON200 == nil {
				return unexpected(response.Status())
			}
			at, _ = s.answeredFor(at, "", response.JSON200.Path)
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), response.Body)
			}

			if a.format == formatTSV {
				return s.writePathTSV(ctx, command.OutOrStdout(), response.JSON200)
			}

			cost := s.readPathCost(ctx, at, *response.JSON200)
			return s.writePath(command.OutOrStdout(), at, *response.JSON200, cost)
		})
	}

	return command
}

// explainUnregisteredShow adds, for an automatic registration, that an
// inventory count keeps its figures and how to show them; the tags that
// would apply to the requested path, using the nearest registration named
// by the refusal; and, for a
// Bucket path typed without its final slash whose folder is a registered
// path, as where an object and a folder share the name, a first step
// that shows the folder.
func (s *session) explainUnregisteredShow(ctx context.Context, at resolved, err error) error {
	var failure *apierr.Error
	if s.app.format == formatJSON || !errors.As(err, &failure) || failure.Code() != apierr.CodePathNotRegistered {
		return err
	}
	details := failureDetails(failure.Details())
	text := s.describeWithDetails(ctx, failure, details)
	explainedMore := false

	// An automatic registration, which an inventory count of a Bucket
	// makes, is a folder that is not registered, whose figures the count
	// keeps.
	if at.storage.Kind == apiv1.StorageKindBucket && at.storage.InventoryID != nil {
		automatic, readErr := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &apiv1.GetPathParams{Path: at.path, IncludeAutomatic: new(true)})
		if readErr == nil && automatic.JSON200 != nil && automatic.JSON200.RegistrationMethod != "" && automatic.JSON200.RegistrationMethod != string(storage.RegisteredManually) {
			text.steps = append([]step{{text: "an inventory count keeps figures for this folder"},
				{"to show them", commandLine(programName+" show --include-automatic", at.address())}}, text.steps...)
			explainedMore = true
		}
	}

	if folder := at.path + "/"; at.storage.Kind == apiv1.StorageKindBucket && at.path != "" && !strings.HasSuffix(at.path, "/") && details.text("folder_path") == "" {
		response, readErr := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &apiv1.GetPathParams{Path: folder})
		if readErr == nil && response.JSON200 != nil && s.marked(response.JSON200) {
			shown := []step{{"to show the registered folder", commandLine(programName+" show", at.at(folder))}}
			text.steps = append(shown, text.steps...)
			explainedMore = true
		}
	}

	if nearest, ok := failure.Details()["nearest_registered_path"].(string); ok {
		response, readErr := s.client.GetPathWithResponse(ctx, string(at.storage.ID), &apiv1.GetPathParams{Path: nearest})
		if readErr == nil && response.JSON200 != nil && len(response.JSON200.EffectiveTags) > 0 {
			for i, line := range s.app.effectiveTagLines(at, response.JSON200.EffectiveTags, &nearest) {
				if i == 0 {
					text.steps = append(text.steps, step{"Tags", line})
				} else {
					text.steps = append(text.steps, step{text: "      " + line})
				}
			}
			explainedMore = true
		}
	}
	if !explainedMore {
		return err
	}
	return explained(failure, text)
}

// pathCost is show's Cost line, "" when the line is left out, with the
// unread-only count of the inventory answer the line prints bare.
type pathCost struct {
	line string

	// unreadEntriesOnly is the answer's unread_entries_only beside its
	// truncated coverage, or nil.
	unreadEntriesOnly *int64

	// inInventory says that the count is an inventory's and the cost is of
	// a path below what the inventory lists.
	inInventory bool
}

// writePath writes a registered path as labeled lines (cli.yaml, show's
// `lines`). Values are escaped here.
func (s *session) writePath(writer io.Writer, at resolved, path apiv1.Path, cost pathCost) error {
	if err := writeFields(writer, s.pathFields(at, path, cost.line)); err != nil {
		return err
	}
	if observation := path.Observation; observation != nil && observation.Subtree != nil {
		_, allocated, _ := observedSizes(observation)
		s.noteMeasureLeftOut(printableTarget(at.at(path.Path)), observation.Subtree.UnsizedFiles, observation.Subtree.UnmeasuredEntries, allocated)
	}
	// The unread note is printed once for the command
	// (api/v1/spec/cli/output-coverage.md#unread-entries).
	if !s.noteUnreadObservation(path) && cost.unreadEntriesOnly != nil {
		s.app.noteUnreadEntries(s.command, *cost.unreadEntriesOnly, cost.inInventory)
	}
	if path.Observation != nil && path.Observation.Exclusions != nil {
		s.app.noteOtherDisks(s.command, path.Observation.Exclusions.NestedMount)
	}
	return nil
}

func (s *session) pathFields(at resolved, path apiv1.Path, cost string) []field {
	address := at.at(path.Path)
	lines := []field{{"Path", printableTarget(address)}}
	if form := formToType(address); formsToType && form != "" {
		lines = append(lines, field{"Type as", form})
	}
	if path.Description != nil {
		lines = append(lines, field{"Description", printable(*path.Description)})
	}
	// An inventory count registers a folder automatically only so that it
	// has stored figures: it is not a path anyone registered.
	registered := lineTime(path.RegisteredAt)
	if path.RegistrationMethod != "" && path.RegistrationMethod != "manual" {
		registered = automaticRegistration
	}
	lines = append(lines, field{"Registered", registered})
	if len(path.EffectiveTags) > 0 {
		lines = append(lines, field{"Tags", strings.Join(s.app.effectiveTagLines(at, path.EffectiveTags, nil), "\n")})
	}
	if len(path.Attributes) > 0 {
		lines = append(lines, field{"Attributes", attributeLines(path.Attributes)})
	}
	lines = append(lines, observationFields(path.Observation, onDisk(string(path.StorageID)))...)
	if cost != "" {
		lines = append(lines, field{"Cost", cost})
	}

	return lines
}

// automaticRegistration is show's Registered line for an automatic
// registration, whatever its method.
const automaticRegistration = "no; an inventory count keeps figures for this folder"

// readPathCost is show's Cost line for the registered path at, path.
func (s *session) readPathCost(ctx context.Context, at resolved, path apiv1.Path) pathCost {
	if at.storage.Kind != apiv1.StorageKindBucket || at.storage.InventoryID == nil {
		return pathCost{}
	}

	response, err := s.client.GetUsageWithResponse(ctx, string(at.storage.ID), &apiv1.GetUsageParams{Path: &at.path, Depth: new(0)})
	if err == nil && response.JSON200 == nil {
		err = unexpected(response.Status())
	}

	var refusal *apierr.Error
	if errors.As(err, &refusal) && refusal.Code() == apierr.CodeInventoryNotUsable && refusal.Details()["reason"] == "outside_prefix" {
		// The inventory in use is a listing of one prefix that does not
		// cover the path, so it has no cost for it.
		return pathCost{}
	}
	if limit, notSized := usageLimit(err, "not_registered"); notSized {
		return pathCost{line: "not known: not sized, it holds more than " + FormatCount(limit) + " objects"}
	}
	if _, limited := usageLimit(err, "needs_files"); limited {
		// Depth 0 needs no file: the path's stored list of child folders
		// was cut short, which leaves its direct objects unknown.
		return pathCost{line: "not known: its stored figures leave some of its folders unnamed"}
	}
	if _, limited := usageLimit(err, "figures_not_counted"); limited {
		// The path holds more than a read counts one by one, and its
		// stored figures are not counted (getUsage, *Stored figures*).
		return pathCost{line: s.withFiguresStep(ctx, at, "not known: its stored figures are not counted for the inventory in use and the paths registered now", true)}
	}
	if err != nil {
		s.app.warn(s.command, "the cost of "+printableTarget(at.address())+" could not be read: "+err.Error())
		return pathCost{}
	}

	usage := response.JSON200
	if measuredAfterUnlisted(usage, path.Observation) {
		return pathCost{line: "not known: the inventory as of " + lineTime(usage.ObservedAt) + " lists nothing here, and the path was measured after it"}
	}
	if registeredAfterUnlisted(usage, path) {
		return pathCost{line: s.withFiguresStep(ctx, at, "not known: the inventory as of "+lineTime(usage.ObservedAt)+" lists nothing here, and the path was registered after it", false)}
	}
	cost := usage.EstimatedStorageCost
	if !hasAmount(cost) {
		return pathCost{}
	}

	bounded := cost.UnpricedObjects > 0 || usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly == nil
	line := lowerBound(costLabel(cost, bounded), bounded) + " a month, storage only. Inventory as of " + lineTime(usage.ObservedAt)
	if unpriced := unpricedCostLabel(cost); unpriced != "" {
		line += "; " + unpriced + " have no price"
	}
	if note := priceListNote(usage.Pricing); note != "" {
		line += ". Estimated " + note
	}

	result := pathCost{line: line + "\n" + costQualifiers(usage)}
	if usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly != nil {
		result.unreadEntriesOnly = usage.UnreadEntriesOnly
		result.inInventory = usage.Path != ""
	}
	return result
}

// withFiguresStep is line, and "; run" with the command find prints for
// the path at (figuresStep) where one command gives it figures, by what the
// record says of the path and its Bucket. With notCounted, a path of more
// files than a read counts whose stored figures are not counted: a count
// gives it figures where it leaves out no path at or under it
// (countLeavesOut). Otherwise a path the inventory in use lists nothing at,
// registered after it and never refreshed: a refresh gives it figures
// where the Bucket's stored figures are counted (bucketUncounted), and
// one refresh counts none. A read-only server, and a record that cannot
// be read, give no step.
func (s *session) withFiguresStep(ctx context.Context, at resolved, line string, notCounted bool) string {
	if s.serverReadOnly(ctx) {
		return line
	}
	uncounted, unlisted := notCounted, !notCounted
	var err error
	if notCounted {
		ids := []apiv1.StorageID{at.storage.ID}
		unlisted, err = s.countLeavesOut(ctx, apiv1.PathFilter{StorageIds: &ids, UnderPath: &at.path}, at.storage)
	} else {
		uncounted, err = s.bucketUncounted(ctx, at.storage.ID, nil)
	}
	if err != nil {
		return line
	}

	measure, ok := s.figuresStep(ctx, at.storage, at.address(), false, uncounted, unlisted)
	if !ok {
		return line
	}
	return line + "; run " + s.app.connected(s.command, []step{{text: measure.text}})[0].text
}

// costQualifiers are the lines under the first of show's Cost line: the
// estimate with its price table's day, or what deleting saves where no
// table is named, and where they apply Intelligent-Tiering's tier and
// Azure's namespace.
func costQualifiers(usage *apiv1.PathUsage) string {
	var lines []string
	if usage.Pricing != nil {
		lines = append(lines, estimateNote(usage.Pricing.RatesAsOf.Time, false))
	} else {
		lines = append(lines, savingLine)
	}
	if tierAssumed(usage.Classes) {
		lines = append(lines, tierLine)
	}
	if isAzure(usage.Pricing) {
		lines = append(lines, azureLine)
	}

	return strings.Join(lines, "\n")
}

// registeredAfterUnlisted reports that the inventory usage was read from
// has nothing at the path or below it, and the path, never refreshed, was
// registered, or relinked, after that inventory's listing ended: nothing
// says what it holds, as for find --group-by (PathGroup). A refresh reads
// it.
func registeredAfterUnlisted(usage *apiv1.PathUsage, path apiv1.Path) bool {
	return usage.Kind == nil && path.Observation == nil && path.RegisteredAt.After(usage.ObservedAt.Time)
}

// measuredAfterUnlisted reports that the inventory usage report was read from
// has nothing at the path, and the path's stored observation, made after
// that inventory's listing ended, found something there: the inventory's
// zero is then no figure for the path.
func measuredAfterUnlisted(usage *apiv1.PathUsage, observation *apiv1.Observation) bool {
	if usage.Kind != nil || observation == nil || observation.Kind == apiv1.ObservedKindAbsent {
		return false
	}

	return observation.ObservedAt.Time.After(usage.ObservedAt.Time)
}

// observationFields are the lines of what the last refresh found; disk
// says that it is of a Filesystem, whose space on disk leads.
func observationFields(observation *apiv1.Observation, disk bool) []field {
	if observation == nil {
		return []field{{"Path measured", "never"}}
	}

	// A live figure a refresh wrote into an inventory names that inventory
	// too; it is still a live measurement.
	refreshed := lineTime(observation.ObservedAt) + ", live"
	if observation.Source == apiv1.SourceInventory && observation.InventoryID != nil {
		refreshed = lineTime(observation.ObservedAt) + ", inventory " + printable(string(*observation.InventoryID))
	}
	lines := []field{
		{"Path measured", refreshed},
		{"Kind", printable(string(observation.Kind))},
	}
	if observation.Kind != apiv1.ObservedKindAbsent {
		lines = append(lines, field{"Coverage", printable(string(observation.Coverage))})
	}

	bounded := observationIsLowerBound(observation)
	subtree := observation.Subtree
	if subtree != nil {
		lines = append(lines, field{"Files", lowerBound(FormatCount(subtree.FileCount), bounded)})
	}

	size, allocated, modified := observedSizes(observation)
	if observation.Subtree != nil || observation.Entry != nil {
		if disk {
			lines = append(lines, field{"On disk", figureLine(allocated, bounded)})
		}
		lines = append(lines, field{"Size", figureLine(size, bounded)})
	}
	if modified != nil {
		lines = append(lines, field{"Modified", lowerBound(lineTime(*modified), bounded)})
	}

	if exclusions := observation.Exclusions; exclusions != nil {
		if text := exclusionCounts(exclusions); text != "" {
			lines = append(lines, field{"Exclusions", text})
		}
	}

	return lines
}

// figureLine is a size as the value of a line: "at least" before a lower
// bound, and "—" when it is null where there is something to size, which is
// unknown and no lower bound (api/v1/spec/cli/output-coverage.md#unknown-and-incomplete-sizes, *Text for
// people*).
func figureLine(size *int64, bounded bool) string {
	if size == nil {
		return unknownCell
	}

	return lowerBound(formatBytes(*size), bounded)
}

func observationIsLowerBound(observation *apiv1.Observation) bool {
	return observation != nil && observation.Coverage == apiv1.CoverageTruncated && observation.UnreadEntriesOnly == nil
}

// noteUnreadObservation prints the unread note for the path's stored
// observation, where its coverage calls for one, and reports whether it did.
func (s *session) noteUnreadObservation(path apiv1.Path) bool {
	observation := path.Observation
	if observation == nil || observation.Coverage != apiv1.CoverageTruncated || observation.UnreadEntriesOnly == nil {
		return false
	}

	s.app.noteUnreadEntries(s.command, *observation.UnreadEntriesOnly, observation.Source == apiv1.SourceInventory && path.Path != "")
	return true
}

func exclusionCounts(exclusions *apiv1.Exclusions) string {
	var counts []string
	for _, reason := range []struct {
		name  string
		count int64
	}{
		{"permission_denied", exclusions.PermissionDenied},
		{"symlink", exclusions.Symlink},
		{"over_budget", exclusions.OverBudget},
		{"io_error", exclusions.IoError},
	} {
		if reason.count != 0 {
			counts = append(counts, fmt.Sprintf("%s=%d", reason.name, reason.count))
		}
	}
	return strings.Join(counts, ", ")
}

// observedSizes are the size, allocated size and last modification of an
// observation: the entry's for a file or object, the subtree's otherwise.
func observedSizes(observation *apiv1.Observation) (*int64, *int64, *apiv1.Timestamp) {
	if observation == nil {
		return nil, nil, nil
	}

	isEntry := observation.Kind == apiv1.ObservedKindFile || observation.Kind == apiv1.ObservedKindObject
	switch {
	case observation.Subtree != nil && !isEntry:
		subtree := observation.Subtree
		return subtree.SizeBytes, subtree.AllocatedBytes, subtree.LastModifiedAt
	case observation.Entry != nil:
		entry := observation.Entry
		return entry.SizeBytes, entry.AllocatedBytes, entry.LastModifiedAt
	default:
		return nil, nil, nil
	}
}

// effectiveTagLines lists effective tags in key order. When showing an
// unregistered child, direct tags name the registration they came from.
func (a *app) effectiveTagLines(at resolved, tags apiv1.EffectiveTags, directFrom *string) []string {
	items := make([]string, 0, len(tags))
	for _, key := range slices.Sorted(maps.Keys(tags)) {
		tag := tags[key]
		item := printable(key + "=" + tag.Value)
		origin := directFrom
		if tag.Inherited {
			origin = tag.InheritedFrom
		}
		if origin != nil {
			from := at.at(*origin)
			item += "  (from " + printableTarget(from) + ")"
		}
		items = append(items, item)
	}

	return items
}

// attributeLines lists attributes in key order, one a line.
func attributeLines(attributes apiv1.Attributes) string {
	items := make([]string, 0, len(attributes))
	for _, key := range slices.Sorted(maps.Keys(attributes)) {
		items = append(items, printable(key+"="+attributeText(attributes[key])))
	}

	return strings.Join(items, "\n")
}
