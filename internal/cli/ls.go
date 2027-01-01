// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/usage"
)

// lsFlags are the controls of ls.
type lsFlags struct {
	live        bool
	refresh     bool
	sort        string
	reverse     bool
	maxDuration string
	region      string
	anonymous   bool
	automatic   bool
	fields      fieldFlags
	paging      pageFlags
}

func (a *app) newLs() *cobra.Command {
	var flags lsFlags
	command := &cobra.Command{
		Use:   "ls [TARGET]",
		Short: "List what is in a folder",
		Args:  operands(nil, 1, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	command.Flags().BoolVar(&flags.live, "live", false, "List the folder from storage now, one level; nothing is recorded")
	command.Flags().BoolVar(&flags.refresh, "refresh", false, refreshReadHelp)
	wordFlag(command, &flags.sort, "sort", "FIELD", []string{"name", "kind", "size", "on_disk", "file_size", "files", "modified", "registered", "issue", "tags"}, "Order by: name, kind, size, on_disk, file_size, files, modified, registered, issue or tags")
	command.Flags().BoolVar(&flags.reverse, "reverse", false, "The other way round")
	stringFlag(command, &flags.maxDuration, "max-duration", "", formDuration, "Set a time limit for the listing with --live or --anonymous")
	stringFlag(command, &flags.region, "s3-region", "", "REGION", publicRegionHelp)
	command.Flags().BoolVar(&flags.anonymous, "anonymous", false, anonymousReadHelp)
	command.Flags().BoolVar(&flags.automatic, "include-automatic", false, "Also mark REGISTERED the folders an inventory analysis registered automatically")
	flags.fields.add(command)
	flags.paging.add(command)

	command.RunE = func(command *cobra.Command, args []string) error {
		check := rules{needs: [][2]string{{"s3-region", "anonymous"}}, excludes: append([][2]string{{"limit", "all"}}, refreshExcludes...)}
		if !flags.refresh && !flags.anonymous {
			check.needs = append([][2]string{{"max-duration", "live"}}, check.needs...)
		}
		if err := check.check(command); err != nil {
			return err
		}
		catalog := &session{app: a}
		projection, err := planFields(command, a.format, flags.fields, catalog.entryColumns(listFigures{}, false))
		if err != nil {
			return err
		}

		word := "."
		if len(args) == 1 {
			word = args[0]
		}
		typed, err := a.refreshReadTarget(word, flags.refresh)
		if err != nil {
			return err
		}

		// ls sets no limit on its call: a page read live or from a large
		// inventory can take long, and --max-duration and the operation
		// bound a live read.
		return a.run(command, refreshReadAccess(flags.refresh), 0, func(ctx context.Context, s *session) error {
			s.markAutomatic = flags.automatic
			at, err := s.resolveBucketRead(ctx, typed, flags.anonymous, flags.region)
			if err != nil {
				return err
			}
			if flags.refresh {
				if at, word, err = s.refreshTargetBeforeRead(ctx, at, word); err != nil {
					return err
				}
			}
			return s.listEntries(ctx, at, word, flags, projection)
		})
	}

	return command
}

// marked reports whether ls marks an entry with registration REGISTERED:
// a manual registration, and with --include-automatic an automatic one,
// which is otherwise hidden.
func (s *session) marked(registration *apiv1.Path) bool {
	if registration == nil {
		return false
	}
	method := registration.RegistrationMethod
	return s.markAutomatic || method == "" || method == string(storage.RegisteredManually)
}

// listEntries is ls: one level of what the storage holds, at the target
// word typed.
func (s *session) listEntries(ctx context.Context, at resolved, word string, flags lsFlags, projection lsProjection) error {
	path := at.path
	params := apiv1.ListEntriesParams{Path: &path, Limit: flags.paging.limitValue()}
	if flags.automatic {
		params.IncludeAutomatic = new(true)
	}
	if flags.live || flags.anonymous {
		if err := s.refuseLiveOnClient(at, word); err != nil {
			return err
		}
	}
	if flags.live || flags.anonymous || s.noInventoryLive(ctx, at) {
		source := apiv1.SourceLive
		params.Source = &source
	}
	if flags.sort != "" {
		sort := apiv1.EntrySort(flags.sort)
		params.Sort = &sort
	}
	if flags.reverse {
		direction := apiv1.DirectionDesc
		params.Direction = &direction
	}
	if flags.maxDuration != "" {
		duration, _ := parseDuration(flags.maxDuration)
		seconds := int(duration.Seconds())
		params.MaxDurationSeconds = &seconds
	}
	if flags.anonymous {
		params.Anonymous = &flags.anonymous
	}

	target := entryTarget(at)
	// The stream writes only tsv, whose cells are the values bare; table
	// and wide take their columns below, once the coverage is known.
	typeColumn := typeAsColumn(s.app.host, target)
	list := storageFigures(at.storage)
	columns := append(s.entryColumns(list, false), typeColumn)
	liveTSV := params.Source != nil && s.app.format == formatTSV
	stream := newRowStreamWithProgress(s.app, s.command, flags.paging.all, projectLsColumns(columns, projection), !liveTSV)
	defer stream.end()
	// ls shows progress for one page too, from the first request: a
	// page read live or from a large inventory can take seconds.
	shown := printableTarget(at.shownAddress())
	if params.Source != nil {
		shown += " live"
	}
	if !liveTSV {
		stream.progress.start(shown, true)
	}

	if params.Source != nil && at.storage.Kind == apiv1.StorageKindBucket && s.endpoint == "" && !liveTSV {
		ctx = storage.WithLiveProgress(ctx, stream.progress.updateLive)
	}

	var entryPages []apiv1.EntryPage
	var suggestedInventory string
	result, err := readEachPage(flags.paging.all, func(cursor *string) ([]byte, error) {
		params.Cursor = cursor
		response, err := s.readEntries(ctx, at, params)
		if err != nil {
			return nil, err
		}
		if response.JSON200 == nil {
			return nil, unexpected(response.Status())
		}
		at, word = s.answeredFor(at, word, response.JSON200.Path)
		path, params.Path = at.path, &at.path
		if err := s.checkRefreshedInventory(at, response.JSON200.Listing.InventoryID, word); err != nil {
			return nil, err
		}
		suggestedInventory = response.HTTPResponse.Header.Get("Varve-Suggested-Inventory")
		entryPages = append(entryPages, *response.JSON200)
		return response.Body, nil
	}, stream.page)
	readDuration := stream.end()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A live read that answered, or that failed (liveReadFailed), sent
	// the Bucket's credentials unless anonymous; a refusal before the read
	// sent nothing.
	if params.Source != nil && !flags.anonymous && (liveReadFailed(err) || len(entryPages) > 0 && entryPages[0].Listing.Source == apiv1.SourceLive) {
		s.noteCredentialedUse(at.storage)
	}
	if err != nil {
		at, word = s.refusedFor(at, word, err)
		if refused := s.sortRefusal(ctx, at, word, err); refused != nil {
			return refused
		}
		return s.explainNotInInventory(ctx, at, s.liveReadRefusal(at, word, err), word)
	}

	listing, warnings := joinEntryPages(entryPages)
	truncated := listing.Coverage == apiv1.CoverageTruncated
	columns = projectLsColumns(append(s.entryColumns(list, truncated && listing.UnreadEntriesOnly == nil), typeColumn), projection)
	if flags.paging.all {
		var total *int64
		if last := entryPages[len(entryPages)-1]; len(entryPages) > 1 && last.Total == nil && listing.Source == apiv1.SourceInventory {
			total = new(int64(len(result.items)))
		}
		if result.body, err = withEntryMembers(result.body, listing, warnings, total); err != nil {
			return err
		}
	}

	out := s.command.OutOrStdout()
	if s.app.format == formatJSON {
		return writeJSON(out, result.body)
	}
	now := s.app.now()
	options := s.app.pageOptions(result.info())
	// A stream has written the header row with the first page already.
	if s.app.format == formatTSV && !stream.streaming && listing.Coverage == apiv1.CoverageTruncated && len(result.items) == 0 {
		return writeTSV(out, options, columns, result.items)
	}
	if s.app.format != formatTSV {
		if _, err := fmt.Fprintln(out, entrySourceText(s.app.host, now, listing, result.items, at.storage, word, publicReadFlags(s.command))); err != nil {
			return err
		}
	}

	if !stream.streaming {
		if err := writeList(out, s.app.format, options, columns, result.items); err != nil {
			return err
		}
	}
	s.app.noteCut(s.command, len(result.items), result.info())
	shownSizes := shownSizeColumns(s.app.format, columns)
	var leftOut rowsLeftOut
	var markers int64
	for _, entry := range result.items {
		if entry.Subtree != nil {
			leftOut.countShown(shownSizes, list, list.disk, entry.Subtree.UnsizedFiles, entry.Subtree.UnmeasuredEntries)
		}
		if folderMarker(entry) && (entry.Kind == apiv1.EntryKindObject || entry.Subtree != nil) {
			markers++
		}
	}
	s.noteRowsLeftOut(leftOut)
	if markers > 0 && slices.ContainsFunc(columns, func(c column[apiv1.Entry]) bool { return c.header == "FILES" }) {
		s.app.note(s.command, folderMarkersCounted(markers, " listed here"))
	}
	// An inventory answers a key prefix that no key begins with as a path
	// it does not have, so an empty one holds the object at its own key.
	if len(result.items) == 0 && at.storage.Kind == apiv1.StorageKindBucket && path != "" && listing.Source == apiv1.SourceInventory && !truncated {
		s.app.note(s.command, printableTarget(at.address())+" is an object with no key under it",
			step{"to see it in its folder", s.app.commandLine(programName+" ls", at.at(duParent(at.storage.Kind, path)))})
	}
	noteUntyped(s.app, s.command, result.items, target)
	if listing.NestedMountCount != nil {
		s.app.noteOtherDisks(s.command, *listing.NestedMountCount)
	}
	for _, warning := range warnings {
		if warning.Code == apiv1.EntryWarningCodeUnreadEntries && listing.UnreadEntriesOnly != nil {
			continue
		}
		if warning.Code == apiv1.EntryWarningCodeMultiNameLimit {
			s.app.warn(s.command, "Folder totals are missing because this read reached its limit on files with several names.")
			continue
		}
		if warning.Code == apiv1.EntryWarningCodeNotSummed {
			s.notePrefixesNotSummed(at, warning.Count, result.items)
			continue
		}
		s.app.warn(s.command, fmt.Sprintf("%s: %s", warning.Code, FormatCount(warning.Count)))
	}
	if listing.UnreadEntriesOnly != nil {
		s.app.noteUnreadEntries(s.command, *listing.UnreadEntriesOnly, listing.Source == apiv1.SourceInventory && path != "")
	} else if truncated {
		s.app.warn(s.command, "the listing is not complete")
	}
	if listing.Source != apiv1.SourceInventory {
		s.inventoryTip(at, suggestedInventory, readDuration)
		return nil
	}

	s.inventoryAgeNote(ctx, at, word, now.Sub(listing.ObservedAt.Time))()
	scope := apiv1.PathFilter{UnderPath: &path}
	return s.noteMeasuredAfter(ctx, at.storage, scope, &path, listing.CurrentThrough.Time)
}

// sortRefusal is SORT_READ_LIMIT for people, in text output: the target
// has too many entries to sort, or holds too many files to sum its entries,
// the listing by name, and for a level too large to size by an order du
// has, what gives its folders in that order (sortedFoldersStep); nil for
// any other failure.
func (s *session) sortRefusal(ctx context.Context, at resolved, word string, err error) error {
	var failure *apierr.Error
	if s.app.format == formatJSON || !errors.As(err, &failure) || failure.Code() != apierr.CodeSortReadLimit {
		return nil
	}

	details := failureDetails(failure.Details())
	files, entries := details.count("limit_files"), details.count("limit_entries")
	shown, kept := redacted(word)
	text := failureText{sentence: shown + " is too large to sort by anything but name"}
	switch reason := details.text("reason"); {
	case reason == "files":
		text.sentence = fmt.Sprintf("%s holds more than %s files, too many to sum its entries for a sort", shown, FormatCount(files))
	case reason == "entries" || files == 0 && entries > 0:
		text.sentence = fmt.Sprintf("%s has more than %s entries, too many to sort by anything but name", shown, FormatCount(entries))
	case files > 0:
		text.sentence = fmt.Sprintf("%s holds more than %s files, too many to sort by anything but name", shown, FormatCount(files))
	}
	if kept == len(word) {
		dash := ""
		if strings.HasPrefix(word, "-") {
			dash = " --"
		}
		text.steps = []step{{"to list it by name", s.app.targetLine(programName+" ls", word, publicReadFlags(s.command)...)}}
		if field, _ := s.command.Flags().GetString("sort"); details.text("reason") == "files" && (field == "size" || field == "file_size" || field == "files") {
			text.steps = append(text.steps, s.sortedFoldersSteps(ctx, at, word, dash, field)...)
		}
	}
	return explained(failure, text)
}

// sortedFoldersSteps are the steps that give the folders of a level too
// large to size for a sort, in the order field names: du's, where
// getUsage answers it with the level's folders, as the level's stored
// totals do; where the server writes, an inventory analysis where they are
// not counted, and where the level is not registered the steps that size
// it, as the refusal of its usage gives them; none otherwise.
func (s *session) sortedFoldersSteps(ctx context.Context, at resolved, word, dash, field string) []step {
	response, err := s.client.GetUsageWithResponse(ctx, string(at.storage.ID), &apiv1.GetUsageParams{Path: &at.path, Depth: new(1), Sort: new(apiv1.UsageSort(field))})
	if err == nil && response.JSON200 != nil && !response.JSON200.TotalsOnly {
		return []step{{"to see its folders in that order", s.app.commandLine(programName+" du --sort "+field+dash, word)}}
	}
	_, uncounted := usageLimit(err, "not_analyzed")
	_, unregistered := usageLimit(err, "not_registered")
	if !uncounted && !unregistered || s.serverReadOnly(ctx) {
		return nil
	}
	count := s.app.commandLine(programName+" inventory analyze", strings.TrimSuffix(at.at(""), ":"))
	if uncounted {
		return []step{{"to store its totals", count}}
	}
	// An analysis registers every folder this large, but not from a
	// truncated inventory: registering the level gives it stored totals there.
	return []step{{"to store its totals", count}, {"if it still has none", s.app.commandLine(programName+" register", at.at(at.path))}}
}

// notePrefixesNotSummed says how many key prefixes of the listing have no totals,
// as summing them would read too much, and how to sum the first.
func (s *session) notePrefixesNotSummed(at resolved, count int64, items []apiv1.Entry) {
	sentence := FormatCount(count) + " key prefixes here are not summed: too large to sum for a listing"
	if count == 1 {
		sentence = "1 key prefix here is not summed: too large to sum for a listing"
	}
	for _, entry := range items {
		if entry.Subtree == nil && entry.Path != nil && (entry.Kind == apiv1.EntryKindPrefix || entry.Kind == apiv1.EntryKindObjectAndPrefix) {
			s.app.note(s.command, sentence, step{"to sum one", s.app.commandLine(programName+" du", at.at(*entry.Path))})
			return
		}
	}
	s.app.note(s.command, sentence)
}

// explainNotInInventory uses the inventory's diagnosis for text output
// and offers the same live read as the missing-inventory refusal.
func (s *session) explainNotInInventory(ctx context.Context, at resolved, err error, word string) error {
	var failure *apierr.Error
	if s.app.format == formatJSON || !errors.As(err, &failure) ||
		failure.Code() != apierr.CodeInvalidPath || failure.Details()["reason"] != "not_in_inventory" {
		return err
	}
	if top, below := s.mountAbove(ctx, at, at.path, nil); below {
		return s.nestedMountRefusal(ctx, at, top, at.path, printableTarget(at.address()))
	}

	shown, kept := redacted(word)
	text := failureText{sentence: "no such path in the inventory in use: " + shown}
	if kept == len(word) {
		for _, recovery := range s.noInventorySteps(ctx, at.storage, at.label(), word) {
			if recovery.label == listFolderLiveLabel {
				command := recovery.text
				if strings.HasPrefix(word, "-") {
					command = s.app.commandLine(programName+" ls --live --", word)
				}
				text.steps = []step{{"to read it live", command}}
				break
			}
		}
	}
	return explained(failure, text)
}

func entrySourceText(h host, now time.Time, listing apiv1.EntryListing, items []apiv1.Entry, st apiv1.Storage, word string, public []string) string {
	if listing.Source != apiv1.SourceLive {
		return inventorySourceLine(now, listing.ObservedAt, false)
	}

	line := listedLive(listing.ObservedAt) + " · one level"
	if slices.ContainsFunc(items, func(e apiv1.Entry) bool {
		return e.Kind == apiv1.EntryKindDirectory || e.Kind == apiv1.EntryKindPrefix || e.Kind == apiv1.EntryKindObjectAndPrefix
	}) {
		if st.ID == "" && st.URI != "" && st.Kind == apiv1.StorageKindBucket && public != nil {
			line += "\nFor prefix totals: " + h.commandLine(programName+" du", append(public, word)...)
		} else if suggestDuAfterLs(st, public != nil) {
			prefix := programName + " du"
			if strings.HasPrefix(word, "-") {
				prefix += " --"
			}
			line += "\nFor folder totals: " + h.commandLine(prefix, word)
		} else {
			line += "\nFolder totals in ls come from a saved listing."
		}
	}
	return line
}

// suggestDuAfterLs keeps the Filesystem hint. For a Bucket, plain du must
// select live storage, use the same credentials and support a prefix walk.
func suggestDuAfterLs(st apiv1.Storage, anonymous bool) bool {
	if st.Kind == apiv1.StorageKindFilesystem {
		return true
	}
	if st.InventoryID != nil || anonymous && !st.Anonymous {
		return false
	}
	return isProtocol(st, storage.BucketProviderGCS) || isProtocol(st, storage.BucketProviderS3)
}

// joinEntryPages is what the joined body of ls --all says beside its
// items (api/v1/spec/cli/output-formats.md#pages-joined, *Pages joined*): the last page's
// listing, truncated when any page's was. A truncated page without
// unread_entries_only clears that member. There is one warning for each code, its
// count the sum, except unread_entries, which counts the whole storage on
// every page and keeps the last page's count.
func joinEntryPages(entryPages []apiv1.EntryPage) (apiv1.EntryListing, []apiv1.EntryWarning) {
	if len(entryPages) == 0 {
		return apiv1.EntryListing{}, nil
	}

	listing := entryPages[len(entryPages)-1].Listing
	var warnings []apiv1.EntryWarning
	index := map[apiv1.EntryWarningCode]int{}
	for _, entryPage := range entryPages {
		if entryPage.Listing.Coverage == apiv1.CoverageTruncated {
			listing.Coverage = apiv1.CoverageTruncated
			if entryPage.Listing.UnreadEntriesOnly == nil {
				listing.UnreadEntriesOnly = nil
			}
		}
		for _, warning := range entryPage.Warnings {
			if i, seen := index[warning.Code]; seen {
				if warning.Code == apiv1.EntryWarningCodeUnreadEntries {
					warnings[i].Count = warning.Count
				} else {
					warnings[i].Count += warning.Count
				}
				continue
			}
			index[warning.Code] = len(warnings)
			warnings = append(warnings, warning)
		}
	}

	return listing, warnings
}

// withEntryMembers applies the joined coverage and warnings to the wire
// body, preserving listing members the client does not model, and total
// when it is not nil: the entries of every page of an inventory's level,
// which a page read in name order alone does not give.
func withEntryMembers(body []byte, listing apiv1.EntryListing, warnings []apiv1.EntryWarning, total *int64) ([]byte, error) {
	if warnings == nil {
		warnings = []apiv1.EntryWarning{}
	}
	joined, err := json.Marshal(warnings)
	if err != nil {
		return nil, err
	}
	replaced := map[string]json.RawMessage{"warnings": joined}
	if total != nil {
		replaced["total"] = json.RawMessage(strconv.FormatInt(*total, 10))
	}

	if listing.Coverage == apiv1.CoverageTruncated {
		var last struct {
			Listing json.RawMessage `json:"listing"`
		}
		if err := json.Unmarshal(body, &last); err != nil {
			return nil, err
		}
		changes := map[string]json.RawMessage{"coverage": json.RawMessage(`"truncated"`)}
		if listing.UnreadEntriesOnly == nil {
			changes["unread_entries_only"] = nil
		}
		wireListing, err := withMembers(last.Listing, changes)
		if err != nil {
			return nil, err
		}
		replaced["listing"] = wireListing
	}

	return withMembers(body, replaced)
}

// entryColumns are ls's columns (cli.yaml, ls's `contents`), their size
// columns headed for the storage listed, list. Only subtree figures can
// carry a lower-bound mark.
func (s *session) entryColumns(list listFigures, lowerBounds bool) []column[apiv1.Entry] {
	now := s.app.now()
	isEntry := func(e apiv1.Entry) bool {
		return e.Kind == apiv1.EntryKindFile || e.Kind == apiv1.EntryKindObject
	}
	bounded := func(e apiv1.Entry) bool {
		return lowerBounds && !isEntry(e)
	}
	sizes := func(e apiv1.Entry) (*int64, *int64, *apiv1.Timestamp) {
		switch {
		case isEntry(e) && e.Entry != nil:
			return e.Entry.SizeBytes, e.Entry.AllocatedBytes, e.Entry.LastModifiedAt
		case !isEntry(e) && e.Subtree != nil:
			return e.Subtree.SizeBytes, e.Subtree.AllocatedBytes, e.Subtree.LastModifiedAt
		default:
			return nil, nil, nil
		}
	}
	files := func(e apiv1.Entry) *int64 {
		switch {
		case isEntry(e):
			one := int64(1)
			return &one
		case e.Subtree != nil:
			return &e.Subtree.FileCount
		default:
			return nil
		}
	}

	first, second := figureColumns(list, func(apiv1.Entry) bool { return list.disk }, func(e apiv1.Entry) (*int64, *int64, bool) {
		size, allocated, _ := sizes(e)
		return size, allocated, bounded(e)
	})

	// Size labels for an unreadable folder are human output only.
	folderSize := func(text func(apiv1.Entry) string) func(apiv1.Entry) string {
		return func(e apiv1.Entry) string {
			if e.Issue != nil && (*e.Issue == apiv1.EntryIssuePermissionDenied || *e.Issue == apiv1.EntryIssueIoError) {
				switch e.Kind {
				case apiv1.EntryKindDirectory, apiv1.EntryKindPrefix, apiv1.EntryKindObjectAndPrefix:
					return "unreadable"
				}
			}
			return text(e)
		}
	}
	first.text, second.text = folderSize(first.text), folderSize(second.text)

	name := valueColumn("NAME", "display_name", func(e apiv1.Entry) any { return e.DisplayName })
	name.text = func(e apiv1.Entry) string { return printablePath(e.DisplayName) }
	name.fit = true

	kind := valueColumn("KIND", "kind", func(e apiv1.Entry) any { return string(e.Kind) })
	kind.text = func(e apiv1.Entry) string {
		if e.Kind == apiv1.EntryKindObject && folderMarker(e) {
			return "marker"
		}
		return string(e.Kind)
	}

	columns := []column[apiv1.Entry]{
		name,
		kind,
		{
			header:   "FILES",
			tsvNames: []string{"file_count"},
			text: func(e apiv1.Entry) string {
				if e.Issue != nil && *e.Issue == apiv1.EntryIssueNestedMount {
					return "on another disk"
				}
				return countCell(files(e), bounded(e))
			},
			tsv: func(e apiv1.Entry) []string { return []string{tsvValue(files(e))} },
		},
		first,
		{
			header:   "MODIFIED",
			tsvNames: []string{"last_modified_at"},
			text: func(e apiv1.Entry) string {
				_, _, modified := sizes(e)
				return timeCell(now, modified)
			},
			tsv: func(e apiv1.Entry) []string {
				_, _, modified := sizes(e)
				return []string{timeTSV(modified)}
			},
		},
		{
			header:   "REGISTERED",
			tsvNames: []string{"registered_at"},
			text: func(e apiv1.Entry) string {
				if !s.marked(e.Registration) {
					return ""
				}
				return age(now, e.Registration.RegisteredAt)
			},
			tsv: func(e apiv1.Entry) []string {
				if !s.marked(e.Registration) {
					return []string{tsvNull}
				}
				return []string{wireTime(e.Registration.RegisteredAt)}
			},
		},
		second,
		wide(valueColumn("ISSUE", "issue", func(e apiv1.Entry) any {
			if e.Issue == nil {
				return nil
			}
			return string(*e.Issue)
		})),
		s.entryPathColumn(),
	}
	return append(columns, leftOutColumns(func(e apiv1.Entry) *apiv1.SubtreeFacts { return e.Subtree })...)
}

// folderMarker reports whether an entry's own key is a folder marker
// (usage.FolderMarker): an object, alone or with keys under it, of 0
// bytes whose key ends in "/".
func folderMarker(e apiv1.Entry) bool {
	if e.Kind != apiv1.EntryKindObject && e.Kind != apiv1.EntryKindObjectAndPrefix || e.Entry == nil || e.Entry.SizeBytes == nil {
		return false
	}
	if e.Path != nil {
		return usage.FolderMarker(*e.Path, *e.Entry.SizeBytes)
	}
	return e.RawKey != nil && usage.FolderMarker(*e.RawKey, *e.Entry.SizeBytes)
}

// entryPathColumn retains the exact path in TSV.
func (s *session) entryPathColumn() column[apiv1.Entry] {
	return column[apiv1.Entry]{
		header:   "PATH",
		tsvNames: []string{"path"},
		show:     tsvOnly,
		fit:      true,
		text: func(e apiv1.Entry) string {
			if e.Path == nil {
				return unknownCell
			}
			return printablePath(*e.Path)
		},
		tsv: func(e apiv1.Entry) []string { return []string{tsvValue(e.Path)} },
	}
}
