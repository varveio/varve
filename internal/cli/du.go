// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/pathquery"
)

func (a *app) newDu() *cobra.Command {
	var depth, sort, by, queryText string
	var tags []string
	var live liveReadFlags
	command := &cobra.Command{
		Use:   "du TARGET",
		Short: "Show what a folder or prefix holds and what it costs to keep",
		Args:  operands([]string{"TARGET"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, listFormats)
	live.add(command)
	stringFlag(command, &depth, "depth", "d", formN, "Print the folders down to N levels under TARGET")
	wordFlag(command, &sort, "sort", "FIELD", []string{"size", "file_size", "on_disk", "cost", "files", "name"}, "Order the rows under each folder")
	wordFlag(command, &by, "by", "WHAT", []string{"class"}, "Print one row for each storage class")
	arrayFlag(command, &tags, "tag", "t", formKeyValue, "Count only the files the tag applies to")
	stringFlag(command, &queryText, "query", "q", "QUERY", "Count only the files that meet a query: ext:bam modified:<now-90d")

	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (rules{needs: [][2]string{{"s3-region", "anonymous"}}, excludes: append([][2]string{{"by", "depth"}}, refreshExcludes...)}).check(command); err != nil {
			return err
		}
		levels := 1
		if by == "class" {
			levels = 0
		} else if depth != "" {
			var err error
			levels, err = strconv.Atoi(depth)
			if err != nil {
				return mistakef("--depth needs N, got %q", displayOperand(depth))
			}
		}
		typed, err := a.refreshReadTarget(args[0], live.refresh)
		if err != nil {
			return err
		}
		query, err := duQuery(a.now(), tags, queryText)
		if err != nil {
			return a.refused(command, err)
		}
		params := apiv1.GetUsageParams{Depth: &levels}
		if query != "" {
			params.Query = &query
		}
		if sort != "" {
			params.Sort = new(apiv1.UsageSort(sort))
		}
		if a.format == formatTSV {
			// A script reads every row: an answer from stored totals
			// that lists the largest folders alone is read whole instead.
			params.AllChildren = new(true)
		}

		return a.run(command, refreshReadAccess(live.refresh), 0, func(ctx context.Context, s *session) error {
			word := args[0]
			at, err := s.resolveBucketRead(ctx, typed, live.anonymous, live.region)
			if err != nil {
				return err
			}
			if at.public != nil && query != "" {
				// getPublicBucketUsage takes no query.
				switch {
				case len(tags) > 0 && queryText != "":
					return mistake("--tag and --query need recorded storage")
				case queryText != "":
					return mistake("--query needs recorded storage")
				}
				return mistake("--tag needs recorded storage")
			}
			if live.refresh {
				if at, word, err = s.refreshTargetBeforeRead(ctx, at, word); err != nil {
					return err
				}
			}
			if live.force || live.anonymous {
				if err := s.refuseLiveOnClient(at, word); err != nil {
					return err
				}
			}
			params.Path = &at.path
			params.Source, params.MaxDurationSeconds, err = live.params(at, s.noInventoryLive(ctx, at))
			if err != nil {
				return err
			}
			view := a.drawsDuView(depth, by, command.Flags().Changed("sort"))
			if view {
				params.Depth, params.View = new(0), new(apiv1.UsageViewLargest)
			}
			if live.anonymous {
				params.Anonymous = new(true)
			}
			readCtx, done := s.liveReadContext(ctx, at, params.Source != nil, readLimit)
			response, largest, err := s.duRead(readCtx, at, &params)
			if err == nil {
				at, word = s.answeredFor(at, word, response.JSON200.Path)
			} else {
				at, word = s.refusedFor(at, word, err)
			}
			readDuration := done()
			if params.Source != nil && !live.anonymous && (err == nil || liveReadFailed(err)) {
				s.noteCredentialedUse(at.storage)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if refused := s.folderLimitRefusal(ctx, word, params, err); refused != nil {
					return refused
				}
				return s.liveReadRefusal(at, word, err)
			}
			usage := *response.JSON200
			if err := s.checkRefreshedInventory(at, usage.InventoryID, word); err != nil {
				return err
			}
			refusal := s.duRefusal(ctx, at, usage, a.format == formatTSV)
			if a.format == formatJSON {
				if err := writeJSON(command.OutOrStdout(), response.Body); err != nil || refusal == nil {
					return err
				}
				return errReported
			}

			// The view counts the lines of this note before its rows and
			// writes it under them: one answer, read once, as the fixed
			// table reads it after its rows.
			scope := apiv1.PathFilter{UnderPath: &at.path}
			now := a.now()
			var measured func()
			var stale func()
			if refusal == nil && params.Source == nil {
				stale = s.inventoryAgeNote(ctx, at, word, now.Sub(usage.ObservedAt.Time))
			}
			after := func() error {
				if largest != "" {
					s.app.note(s.command, largest)
				}
				if params.Source != nil {
					s.inventoryTip(at, response.HTTPResponse.Header.Get("Varve-Suggested-Inventory"), readDuration)
					return nil
				}
				if measured == nil {
					var err error
					if measured, err = s.measuredAfterNote(ctx, at.storage, scope, &at.path, usage.CurrentThrough.Time); err != nil {
						return err
					}
				}
				measured()
				if stale != nil {
					stale()
				}
				return nil
			}
			if err := s.writeDu(ctx, now, at, usage, by == "class", refusal, after); err != nil {
				return err
			}
			return after()
		})
	}

	return command
}

// duQuery is the query --tag and --query send, the terms --tag writes
// first, or "" for neither. A pair or a query the server would not read is
// refused here, before any request.
func duQuery(now time.Time, tags []string, text string) (string, error) {
	if err := checkTags("tag", tags); err != nil {
		return "", err
	}
	if err := checkQuery("query", text, now, pathquery.ParseFiles); err != nil {
		return "", err
	}

	query := pathquery.And(strings.Join(tagTerms("", tags), " "), text)
	if utf8.RuneCountInString(query) > pathquery.MaxLength {
		return "", apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("query is 1 to %d characters of UTF-8", pathquery.MaxLength), map[string]any{"field": "query"})
	}

	return query, nil
}

// duRead asks getUsage for at with params; where the largest view needs
// each file of a path that holds more than a read counts one by one
// (USAGE_READ_LIMIT, detail_not_stored), or more folders than a read holds
// (many_folders), or the server answers no largest view, as a read-only
// server does (INVALID_REQUEST on view), it asks for the folders instead,
// depth 1 with no view, which params then says, and gives the note that
// says why, for after the rows.
func (s *session) duRead(ctx context.Context, at resolved, params *apiv1.GetUsageParams) (*apiv1.GetUsageResponse, string, error) {
	response, err := s.duUsage(ctx, at, *params)
	limit, files := usageLimit(err, "detail_not_stored")
	folders, many := usageLimit(err, "many_folders")
	unanswered := viewRefused(err)
	if !files && !many && !unanswered || params.View == nil {
		return response, "", err
	}
	params.Depth, params.View = new(1), nil
	response, err = s.duUsage(ctx, at, *params)
	if err != nil {
		return response, "", err
	}
	// The note names the path the operation answered for.
	target := printableTarget(at.at(response.JSON200.Path))
	switch {
	case unanswered:
		return response, "this server does not give the largest items under " + target + "; these are its folders", nil
	case many:
		return response, "the largest items under " + target + " need more folders than a read holds, " + FormatCount(folders) + "; these are its folders", nil
	}
	return response, "the largest items under " + target + " need each file, and it holds more than " + FormatCount(limit) + "; these are its folders", nil
}

// viewRefused reports whether err is getUsage's refusal of the largest
// view, by a server that answers none, as a read-only server does.
func viewRefused(err error) bool {
	var failure *apierr.Error
	return errors.As(err, &failure) && failure.Code() == apierr.CodeInvalidRequest && failureDetails(failure.Details()).text("field") == "view"
}

// folderLimitRefusal is USAGE_READ_LIMIT for a read that would hold more
// folders than a read holds (many_folders), for people, in text output:
// the sentence, and the steps that answer whatever the folders hold
// (api/v1/spec/cli/errors-inventories.md, *The folder limit sentence*):
// its folders by name, which a listing gives a page at a time whatever
// their number, and, with no filter, its totals alone, which hold no
// folder. nil for any other failure.
func (s *session) folderLimitRefusal(ctx context.Context, word string, params apiv1.GetUsageParams, err error) error {
	var failure *apierr.Error
	limit, many := usageLimit(err, "many_folders")
	if s.app.format == formatJSON || !many || !errors.As(err, &failure) {
		return nil
	}

	details := failureDetails(failure.Details())
	target := printableTarget(s.pathTarget(ctx, details))
	held := FormatCount(limit)
	depth := 1
	if params.Depth != nil {
		depth = *params.Depth
	}
	text := failureText{sentence: target + " has more folders than a read holds, " + held + " at once"}
	if depth > 1 {
		text.sentence = fmt.Sprintf("%s has more folders within %d levels than a read holds, %s at once", target, depth, held)
	}
	if _, kept := redacted(word); kept != len(word) {
		return explained(failure, text)
	}

	var source []string
	flags := s.command.Flags()
	for _, name := range []string{"live", "anonymous"} {
		if on, _ := flags.GetBool(name); on {
			source = append(source, "--"+name)
		}
	}
	if region, _ := flags.GetString("s3-region"); region != "" {
		source = append(source, "--s3-region", region)
	}
	if s.app.format == formatTSV {
		text.steps = append(text.steps, step{"to list every folder by name", s.app.targetLine(programName+" ls --all -o tsv", word, source...)})
		return explained(failure, text)
	}
	text.steps = append(text.steps, step{"to list its folders by name", s.app.targetLine(programName+" ls", word, source...)})
	if params.Query == nil && depth > 0 {
		text.steps = append(text.steps, step{"to see its totals alone", s.app.targetLine(programName+" du", word, append([]string{"--depth", "0"}, source...)...)})
	}
	return explained(failure, text)
}

// usageLimit is the limit of err when it is USAGE_READ_LIMIT for reason
// (getUsage, *Stored totals*), and whether it is: limit_folders for a
// read that would hold more folders than that (many_folders), and
// limit_files otherwise.
func usageLimit(err error, reason string) (int64, bool) {
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != apierr.CodeUsageReadLimit {
		return 0, false
	}
	details := failureDetails(failure.Details())
	limit := "limit_files"
	if reason == "many_folders" {
		limit = "limit_folders"
	}
	return details.count(limit), details.text("reason") == reason
}

// duUsage asks getUsage for at, and refuses an answer that is not
// 200.
func (s *session) duUsage(ctx context.Context, at resolved, params apiv1.GetUsageParams) (*apiv1.GetUsageResponse, error) {
	if at.public != nil {
		return s.publicUsage(ctx, at, params)
	}
	response, err := s.client.GetUsageWithResponse(ctx, string(at.storage.ID), &params)
	if err != nil {
		return nil, err
	}
	if response.JSON200 == nil {
		return nil, unexpected(response.Status())
	}

	return response, nil
}

// duRefusal is du's failure when TARGET is no folder or key prefix to add
// up (api/v1/spec/cli/commands/du.md, the note of `kind`): a file or
// another entry that is no folder, whatever the coverage, or a path that a
// complete listing does not have. It is nil for a folder, and for a path
// that an incomplete listing does not have, which du adds up with a
// warning. With wire, for -o tsv, it spells a path as every command does;
// otherwise as du's table does (shown). (-o json prints no message.)
func (s *session) duRefusal(ctx context.Context, at resolved, usage apiv1.PathUsage, wire bool) error {
	spell := at.shown
	if wire {
		spell = at.at
	}
	target := printableTarget(spell(usage.Path))
	above := spell(duParent(at.storage.Kind, usage.Path))

	if usage.Issue != nil && *usage.Issue == apiv1.EntryIssueNestedMount {
		return s.nestedMountRefusal(ctx, at, usage.Path, usage.Path, target)
	}

	source := folderListFlags(s.command)
	if usage.Kind == nil {
		// A live read of a path below a mount is refused before this answer.
		if usage.InventoryID != nil {
			if top, below := s.mountAbove(ctx, at, usage.Path, nil); below {
				return s.nestedMountRefusal(ctx, at, top, usage.Path, target)
			}
		}
		if usage.Coverage == apiv1.CoverageTruncated {
			return nil
		}
		where := "in this inventory"
		var steps []step
		if usage.InventoryID == nil {
			where = "on disk"
			if at.storage.Kind == apiv1.StorageKindBucket {
				where = "in this Bucket"
			}
			steps = s.keyPrefixSteps(at, usage.Path)
		}
		text := missingPathText(s.app.host, where, target, above, source...)
		text.steps = append(steps, text.steps...)
		return newFailure(apierr.CodeInvalidPath, nil, text.sentence, text.steps...)
	}

	inFolder := step{"to see it in its folder", s.app.commandLine(programName+" ls", append(source, above)...)}
	switch *usage.Kind {
	case apiv1.EntryKindFile, apiv1.EntryKindObject:
		var size, allocated *int64
		if usage.Entry != nil {
			size, allocated = usage.Entry.SizeBytes, usage.Entry.AllocatedBytes
		}
		figure := sizeOrUnknown(size)
		if at.storage.ShownOnDisk() {
			figure = onDiskText(allocated)
		}
		return newFailure(apierr.CodeInvalidPath, nil, target+" is a file ("+figure+"), not a folder", inFolder)
	case apiv1.EntryKindSymlink:
		return newFailure(apierr.CodeInvalidPath, nil, target+" is a symbolic link, and Varve does not follow links", inFolder)
	case apiv1.EntryKindOther:
		return newFailure(apierr.CodeInvalidPath, nil, target+" is not a folder", inFolder)
	}

	return nil
}

// mountAbove is the nearest folder above path, a path of the Filesystem at,
// that is the top of another disk, read from the inventory in use, or from
// source when given. It is false where the nearest folder that is there is on
// at's own disk, or cannot be read. Each folder is read alone, and only after
// a read of path found nothing there or refused it as on another disk.
func (s *session) mountAbove(ctx context.Context, at resolved, path string, source *apiv1.Source) (string, bool) {
	if at.storage.Kind != apiv1.StorageKindFilesystem {
		return "", false
	}
	for above := duParent(at.storage.Kind, path); above != ""; above = duParent(at.storage.Kind, above) {
		response, err := s.duUsage(ctx, at, apiv1.GetUsageParams{Path: &above, Depth: new(0), Source: source})
		switch {
		case err != nil && !isCode(err, apierr.CodeInvalidPath):
			return "", false
		case err != nil:
		case response.JSON200.Issue != nil && *response.JSON200.Issue == apiv1.EntryIssueNestedMount:
			return above, true
		case response.JSON200.Kind != nil:
			return "", false
		}
	}
	return "", false
}

// nestedMountRefusal refuses a read of path, a path of at's storage printed as
// target, that is on another disk. mount, path or a folder above it, is the
// top of the disk where the read stopped; path's own disk can be mounted inside
// that one (deepestMount). Its step reads the path in the Filesystem of the record
// that holds that disk, adds that disk to the storage's machine, or says that
// machine must add it.
func (s *session) nestedMountRefusal(ctx context.Context, at resolved, mount, path, target string) error {
	settings := at.storage.Filesystem
	if settings != nil {
		mount = s.deepestMount(ctx, *settings, mount, path)
	}
	sentence := target + " is on another disk"
	if mount != path {
		sentence += ", mounted at " + printableTarget(at.shown(mount))
	}
	label := "to add that disk"
	if settings == nil {
		return newFailure(apierr.CodeInvalidPath, nil, sentence, step{label, s.app.commandLine(programName+" storage add", mount)})
	}
	top := joinMachinePath(settings.Path, mount)
	if other, found := s.recordedDisk(ctx, at, joinMachinePath(settings.Path, path), top); found {
		words := append(summaryReadFlags(s.command, s.command.Flags().Changed("live")), other.address())
		return newFailure(apierr.CodeInvalidPath, nil, sentence, step{"to read it on that disk", s.app.commandLine(programName+" "+s.command.Name(), words...)})
	}
	sentence += ", which is not recorded"
	machine := func() string { return s.machineSlug(ctx, string(settings.MachineID)) }
	here := s.namedHere(ctx).holds(settings.MachineID)
	flags, ok := s.addTopFlags(ctx, settings.MachineID, here, machine)
	switch {
	case ok && s.app.grammar().isAbsolute(top):
		// storage add would read such a path as another one.
		return newFailure(apierr.CodeInvalidPath, nil, sentence, step{label, s.app.commandLine(programName+" storage add", append([]string{top}, flags...)...)})
	case !here && s.ofAnotherMachine(ctx, at.storage):
		return newFailure(apierr.CodeInvalidPath, nil, sentence, elsewhereStep(label, machine(), "add it"))
	default:
		return newFailure(apierr.CodeInvalidPath, nil, sentence)
	}
}

// deepestMount is the top of the disk that holds path, a path of the Filesystem
// settings, where a read found another disk mounted at the folder mount: the
// deepest mount point at or below mount, and at or above path, in the mount
// table of the Filesystem's machine. It is mount where that table has none or
// cannot be read, as of another machine.
func (s *session) deepestMount(ctx context.Context, settings apiv1.FilesystemSettings, mount, path string) string {
	if mount == path {
		return mount
	}
	deepest := mount
	for _, point := range s.mountPoints(ctx, settings.MachineID) {
		found, inside := placeUnder(settings.Path, point)
		if !inside {
			continue
		}
		_, below := placeUnderPOSIX("/"+deepest, "/"+found)
		_, above := placeUnderPOSIX("/"+found, "/"+path)
		if below && above {
			deepest = found
		}
	}
	return deepest
}

// mountPoints are the mount points of the machine id as it spells them: from
// this machine's own table where it is this one, and otherwise from the server
// where it is the server's. There are none for any other machine.
func (s *session) mountPoints(ctx context.Context, id apiv1.MachineID) []string {
	var points []string
	own := s.isServersMachine(ctx, id)
	if s.namedHere(ctx).holds(id) || own && s.endpoint == "" {
		entries, err := s.app.readMounts(ctx)
		if err != nil {
			return nil
		}
		for _, entry := range entries {
			points = append(points, entry.Point)
		}
		return points
	}
	if !own {
		return nil
	}
	response, err := s.client.ListMachineMountsWithResponse(ctx, ownMachine, &apiv1.ListMachineMountsParams{All: new(true)})
	if err != nil || response.JSON200 == nil {
		return nil
	}
	for _, mounted := range response.JSON200.Mounts {
		points = append(points, mounted.Path)
	}
	return points
}

// recordedDisk is the machine's path in the recorded Filesystem that holds it
// deepest, and whether that is another Filesystem than at's. A Filesystem
// above top, where the path's disk is mounted, does not hold it.
func (s *session) recordedDisk(ctx context.Context, at resolved, path, top string) (resolved, bool) {
	machine := &apiv1.Machine{ID: at.storage.Filesystem.MachineID}
	found, err := s.placements(ctx, location{machine: machine, machinePath: path})
	if err != nil {
		return resolved{}, false
	}
	best := bestPlacement(found)
	if best == nil || best.storage.ID == at.storage.ID {
		return resolved{}, false
	}
	if below, above := placeUnder(best.storage.Filesystem.Path, top); above && below != "" {
		return resolved{}, false
	}
	other := s.rooted(ctx, *best.storage)
	other.path = best.path
	return other, true
}

// missingPathText says that target is not where, and lists parent, the folder
// above it, with the read flags source.
func missingPathText(h host, where, target, parent string, source ...string) failureText {
	return failureText{sentence: "no such path " + where + ": " + target,
		steps: []step{{"to see what is there", h.commandLine(programName+" ls", append(source, parent)...)}}}
}

// shown is another path of the same storage as du's table and wide and
// summary's header print it: as at spells it, but a firmlink's own folder
// without its trailing /, mac:/Users for the Data volume's Users.
func (r resolved) shown(path string) string {
	spelled := r.at(path)
	settings := r.storage.Filesystem
	if r.storage.Slug != nil || r.machine == nil || settings == nil || settings.BootVolumeGroup == nil {
		return spelled
	}
	for _, link := range settings.BootVolumeGroup.Firmlinks {
		if link.FilesystemPath == path && spelled == address(r.machine.Slug, joinMachinePath(link.MachinePath, "")) {
			return strings.TrimSuffix(spelled, "/")
		}
	}

	return spelled
}

// duParent is the folder above path: a Filesystem path without its last
// component, a Bucket key prefix that ends before its last one, and the
// root for a path of one component.
func duParent(kind apiv1.StorageKind, path string) string {
	trimmed := path
	if kind == apiv1.StorageKindBucket {
		trimmed = strings.TrimSuffix(path, "/")
	}
	slash := strings.LastIndexByte(trimmed, '/')
	if slash < 0 {
		return ""
	}
	if kind == apiv1.StorageKindBucket {
		return trimmed[:slash+1]
	}

	return trimmed[:slash]
}

// duRow is one row of du. path is the row's whole path as it is shown;
// inexact says that it is not the path itself, which a child whose bytes
// are not valid UTF-8 has none of. label is what PATH prints: TARGET's
// address on the first row, and each child's path relative to TARGET.
type duRow struct {
	label      string
	path       string
	inexact    bool
	class      *string
	subtree    apiv1.Measure
	cost       *apiv1.EstimatedStorageCost
	tiered     bool
	observedAt *apiv1.Timestamp
	issue      *apiv1.EntryIssue
}

// duRows are du's rows of usage report: its storage classes with byClass, or
// else TARGET and each child under it, labeled relative to TARGET. The
// answer has the classes of TARGET alone, so a child's row never has the
// mark of Intelligent-Tiering (tierAssumed).
func duRows(at resolved, usage apiv1.PathUsage, byClass bool) []duRow {
	if byClass {
		rows := make([]duRow, 0, len(usage.Classes))
		for _, class := range usage.Classes {
			label := unknownCell
			if class.StorageClass != nil {
				label = *class.StorageClass
			}
			tiered := tierAssumed([]apiv1.UsageClass{class})
			rows = append(rows, duRow{label: label, class: class.StorageClass, subtree: class.Subtree, cost: &class.EstimatedStorageCost, tiered: tiered})
		}
		return rows
	}

	rows := []duRow{{label: printableTarget(at.shown(usage.Path)), path: usage.Path, observedAt: usage.RowObservedAt, subtree: usage.Subtree, cost: usage.EstimatedStorageCost, tiered: tierAssumed(usage.Classes)}}
	// A child's label follows TARGET's path up to its last delimiter, the
	// one a disk folder's children add: under a Bucket's key prefix that
	// does not end in one, a child keeps what follows TARGET's parent, as
	// in the adaptive view.
	under := usage.Path
	if at.storage.Kind == apiv1.StorageKindFilesystem && under != "" {
		under += "/"
	}
	under = under[:strings.LastIndexByte(under, '/')+1]
	var appendChildren func([]apiv1.UsageChild)
	appendChildren = func(children []apiv1.UsageChild) {
		for _, child := range children {
			path, exact := childPath(child)
			rows = append(rows, duRow{label: printablePath(strings.TrimPrefix(path, under)), path: path, inexact: !exact, observedAt: child.ObservedAt, subtree: child.Subtree, cost: child.EstimatedStorageCost, issue: child.Issue})
			appendChildren(child.Children)
		}
	}
	appendChildren(usage.Children)
	return rows
}

// childPath is a child's whole path for showing, and whether it is the
// exact path. A child whose bytes are not valid UTF-8 has no path
// (UsageAddress): its bytes are shown with one U+FFFD for each byte that
// no string holds, and what is shown is not to be typed or kept as its
// path.
func childPath(child apiv1.UsageChild) (string, bool) {
	if child.Path != nil {
		return *child.Path, true
	}
	if child.RawKey == nil {
		return child.DisplayName, false
	}

	// A conversion to runes gives each invalid byte its own U+FFFD;
	// strings.ToValidUTF8 would give a run of them one.
	return string([]rune(string(*child.RawKey))), false
}

// observed is when the read that a row's figures draw on ended: its own
// time, or the listing's for a row that has none.
func (row duRow) observed(listing apiv1.Timestamp) apiv1.Timestamp {
	if row.observedAt != nil {
		return *row.observedAt
	}

	return listing
}

// writeDuSource writes du's source line, which tsv and a TARGET on another
// disk have none of; newer says that a shown row draws on a later read.
func (s *session) writeDuSource(now time.Time, usage apiv1.PathUsage, newer bool) error {
	if s.app.format == formatTSV || (usage.Issue != nil && *usage.Issue == apiv1.EntryIssueNestedMount) {
		return nil
	}
	line := inventorySourceLine(now, usage.ObservedAt, newer)
	if s.readingLive() {
		line = listedLive(usage.ObservedAt)
	}
	_, err := fmt.Fprintln(s.command.OutOrStdout(), line)

	return err
}

// writeDu writes du's rows and the notes under them; after writes the
// notes that du prints next, which the adaptive view leaves room for.
func (s *session) writeDu(ctx context.Context, now time.Time, at resolved, usage apiv1.PathUsage, byClass bool, refusal error, after func() error) error {
	if refusal != nil && usage.Kind == nil && usage.InventoryID == nil && at.storage.Kind == apiv1.StorageKindFilesystem && s.app.format != formatTSV {
		return refusal
	}
	if usage.Largest != nil && len(*usage.Largest) > 0 && refusal == nil {
		return s.writeDuView(now, at, usage, *usage.Largest, after)
	}

	rows := duRows(at, usage, byClass)
	var newer, aged bool
	for _, row := range rows {
		observed := row.observed(usage.ObservedAt)
		newer = newer || observed.After(usage.ObservedAt.Time)
		aged = aged || !observed.Equal(usage.ObservedAt.Time)
	}
	if refusal != nil || byClass {
		newer = false
	}
	if err := s.writeDuSource(now, usage, newer); err != nil {
		return err
	}

	if refusal != nil {
		if s.app.format == formatTSV {
			columns := duColumns(usage, at.storage, byClass, false, false, s.app.format, now)
			if err := writeTSV(s.command.OutOrStdout(), s.app.listOptions(), columns, nil); err != nil {
				return err
			}
		}
		return refusal
	}

	if byClass && at.storage.Kind == apiv1.StorageKindFilesystem && s.app.format != formatTSV {
		if usage.Kind == nil || usage.UnreadEntriesOnly != nil {
			s.warnDuCoverage(at, usage)
		}
		if usage.Kind == nil {
			return nil
		}
		s.app.note(s.command, at.label()+" is a Filesystem: its files have no storage class")
		return nil
	}
	for i := range rows {
		if rows[i].issue != nil && *rows[i].issue == apiv1.EntryIssueNestedMount && s.app.format != formatTSV {
			rows[i].label += " (on another disk)"
			rows[i].subtree = apiv1.Measure{}
		}
	}
	hasCost := slices.ContainsFunc(rows, func(row duRow) bool { return hasAmount(row.cost) })
	columns := duColumns(usage, at.storage, byClass, hasCost, aged, s.app.format, now)
	var marks costMarks
	if hasCost {
		marks = markedCells(columnCells(columns, "COST/MO", rows))
	}
	target := func(row duRow) string { return at.at(row.path) }
	if !byClass {
		columns = append(columns, typeAsColumn(s.app.host, target))
	}
	options := s.app.listOptions()
	options.counts = nil
	var err error
	if s.app.format == formatTSV {
		// TSV keeps its header row when no class has a row.
		err = writeTSV(s.command.OutOrStdout(), options, columns, rows)
		if left := usage.ChildrenLeftOut; err == nil && left != nil && !byClass {
			// Rows a script does not get fail the command, as a page of
			// a TSV walk that fails does.
			path, folders := at.at(usage.Path), " more folders"
			if left.FolderCount == 1 {
				folders = " more folder"
			}
			return newFailure(apierr.CodeUsageReadLimit, nil,
				printableTarget(path)+" has "+FormatCount(left.FolderCount)+folders+" that this answer does not list: its stored totals name the largest",
				step{"to list every folder by name", s.app.commandLine(programName+" ls --all -o tsv", path)})
		}
	} else {
		err = writeList(s.command.OutOrStdout(), s.app.format, options, columns, rows)
	}
	if err != nil {
		return err
	}

	if !byClass {
		noteUntyped(s.app, s.command, rows, target)
	}
	if left := usage.ChildrenLeftOut; left != nil && s.app.format != formatTSV {
		files := int64(0)
		if left.Subtree.FileCount != nil {
			files = *left.Subtree.FileCount
		}
		// Under a listing that left something out, what they hold is a lower bound.
		atLeast := ""
		if usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly == nil {
			atLeast = "at least "
		}
		folders, unit := " more folders hold ", " files, "
		if left.FolderCount == 1 {
			folders = " more folder holds "
		}
		if files == 1 {
			unit = " file, "
		}
		s.app.note(s.command, FormatCount(left.FolderCount)+folders+atLeast+FormatCount(files)+unit+sizeOrUnknown(left.Subtree.SizeBytes))
	}
	if usage.TotalsOnly {
		// The stored totals above the path count it whole. A count
		// registers every folder that large, but not from a truncated
		// inventory: registering the path, which always lists them, is
		// the step there.
		var steps []step
		if !s.serverReadOnly(ctx) {
			list := s.app.commandLine(programName+" register", at.at(usage.Path))
			if usage.Coverage == apiv1.CoverageFull {
				list = s.app.commandLine(programName+" inventory analyze", strings.TrimSuffix(at.at(""), ":"))
			}
			steps = append(steps, step{"to list them", list})
		}
		s.app.note(s.command, printableTarget(at.at(usage.Path))+" is counted whole, from the stored totals of the registered path above it: its folders and the files directly in it are not listed", steps...)
	}
	s.noteDuLeftOut(at, usage)
	s.noteDuFolderMarkers(at, usage)
	if usage.NestedMountCount != nil && !byClass {
		s.app.noteOtherDisks(s.command, *usage.NestedMountCount)
	}
	s.noteDu(at, usage, hasCost, marks, true)
	return nil
}

// duColumns are the columns of du's rows. The size of a storage that shows
// space on disk is headed ON DISK, and table and wide show OBSERVED only when aged, a row's
// figures drawing on a read other than the listing, and then for every
// row; tsv has it whatever the times.
func duColumns(usage apiv1.PathUsage, target apiv1.Storage, byClass, hasCost, aged bool, format outputFormat, now time.Time) []column[duRow] {
	disk := target.ShownOnDisk()
	identityColumn, identity := "storage_id", string(usage.StorageID)
	if target.Kind == apiv1.StorageKindBucket && target.ID == "" && target.URI != "" {
		identityColumn, identity = "uri", target.URI
	}
	first := column[duRow]{
		header:   "PATH",
		tsvNames: []string{identityColumn, "path"},
		fit:      true,
		text:     func(row duRow) string { return row.label },
		tsv: func(row duRow) []string {
			path := tsvNull
			if !row.inexact {
				path = tsvValue(row.path)
			}
			return []string{tsvValue(identity), path}
		},
	}
	if byClass {
		first.header = "CLASS"
		first.tsvNames = []string{"storage_class"}
		first.tsv = func(row duRow) []string { return []string{tsvValue(row.class)} }
	}

	truncated := usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly == nil
	sizeText := func(row duRow, bytes *int64) string {
		if row.issue != nil && (*row.issue == apiv1.EntryIssuePermissionDenied || *row.issue == apiv1.EntryIssueIoError) {
			return "unreadable"
		}
		return sizeCell(bytes, truncated)
	}
	size := func(row duRow) *int64 { return row.subtree.SizeBytes }
	sizeHeader := "SIZE"
	if disk && !byClass {
		size = func(row duRow) *int64 { return row.subtree.AllocatedBytes }
		sizeHeader = "ON DISK"
	}
	columns := []column[duRow]{
		first,
		{
			header:   "FILES",
			tsvNames: []string{"file_count"},
			text:     func(row duRow) string { return countCell(row.subtree.FileCount, truncated) },
			tsv:      func(row duRow) []string { return []string{tsvValue(row.subtree.FileCount)} },
		},
		{
			header:   sizeHeader,
			tsvNames: []string{"size_bytes"},
			text:     func(row duRow) string { return sizeText(row, size(row)) },
			tsv:      func(row duRow) []string { return []string{tsvValue(row.subtree.SizeBytes)} },
		},
	}
	if hasCost || format == formatTSV {
		columns = append(columns, column[duRow]{
			header:   "COST/MO",
			tsvNames: []string{"monthly_usd"},
			text: func(row duRow) string {
				if !hasAmount(row.cost) {
					return unknownCell
				}
				bounded := truncated || row.cost.UnpricedObjects > 0
				return costCell(row.cost, bounded, row.tiered)
			},
			tsv: func(row duRow) []string {
				if row.cost == nil {
					return []string{tsvNull}
				}
				return []string{tsvValue(row.cost.MonthlyUsd)}
			},
		})
	}
	if !byClass {
		ages := column[duRow]{
			header:   "OBSERVED",
			tsvNames: []string{"observed_at"},
			text:     func(row duRow) string { return age(now, row.observed(usage.ObservedAt)) },
			tsv:      func(row duRow) []string { return []string{wireTime(row.observed(usage.ObservedAt))} },
		}
		if !aged {
			ages.show = tsvOnly
		}
		secondary := wide(column[duRow]{
			header:   "ALLOCATED",
			tsvNames: []string{"allocated_bytes"},
			text:     func(row duRow) string { return sizeText(row, row.subtree.AllocatedBytes) },
			tsv:      func(row duRow) []string { return []string{tsvValue(row.subtree.AllocatedBytes)} },
		})
		if disk {
			secondary.header = "SIZE"
			secondary.text = func(row duRow) string { return sizeText(row, row.subtree.SizeBytes) }
		}
		columns = append(columns,
			ages,
			secondary,
			wide(valueColumn("COVERAGE", "coverage", func(duRow) any { return string(usage.Coverage) })),
		)
	}

	columns = append(columns,
		wide(column[duRow]{
			header:   "UNPRICED",
			tsvNames: []string{"unpriced_objects", "unpriced_bytes"},
			text:     func(row duRow) string { return duUnpricedLabel(row.cost, truncated) },
			tsv: func(row duRow) []string {
				if row.cost == nil {
					return []string{tsvNull, tsvNull}
				}
				return []string{tsvValue(row.cost.UnpricedObjects), tsvValue(row.cost.UnpricedBytes)}
			},
		}),
		column[duRow]{
			header:   "PRICE BASIS",
			tsvNames: []string{"price_basis"},
			show:     tsvOnly,
			tsv:      func(row duRow) []string { return []string{priceBasisTSV(row.cost)} },
		},
		column[duRow]{
			header:   "UNSIZED",
			tsvNames: []string{"unsized_files"},
			show:     tsvOnly,
			tsv:      func(row duRow) []string { return []string{tsvValue(row.subtree.UnsizedFiles)} },
		},
	)
	if !byClass {
		columns = append(columns, column[duRow]{
			header:   "UNMEASURED",
			tsvNames: []string{"unmeasured_entries"},
			show:     tsvOnly,
			tsv:      func(row duRow) []string { return []string{tsvValue(row.subtree.UnmeasuredEntries)} },
		})
	}
	return columns
}

// noteDuLeftOut says once, from the answer's subtree, which holds every
// row, what the sizes printed leave out (Measure): the entries of no
// recorded space on disk in ON DISK and, with wide, the
// files of no recorded length in its SIZE; the files of no recorded length
// in the SIZE of any other storage.
func (s *session) noteDuLeftOut(at resolved, usage apiv1.PathUsage) {
	if s.app.format != formatTable && s.app.format != formatWide {
		return
	}
	under := " under " + printableTarget(at.at(usage.Path))
	files, entries := usage.Subtree.UnsizedFiles, usage.Subtree.UnmeasuredEntries
	if !at.storage.ShownOnDisk() {
		entries = 0
	} else if s.app.format != formatWide {
		files = 0
	}

	switch {
	case entries > 0 && files > 0:
		s.app.note(s.command, leftOut(entries, "entry", "entries", under, "space on disk", "ON DISK")+", and "+leftOut(files, "file", "files", "", "length", "SIZE"))
	case entries > 0:
		s.app.note(s.command, leftOut(entries, "entry", "entries", under, "space on disk", "ON DISK"))
	case files > 0:
		s.app.note(s.command, leftOut(files, "file", "files", under, "length", "SIZE"))
	}
}

// noteDuFolderMarkers says once, from the answer, which counts them for
// every row, how many folder markers FILES counts as files
// (PathUsage.folder_markers): "N folder markers under slug:path are
// counted in FILES", with is for one.
func (s *session) noteDuFolderMarkers(at resolved, usage apiv1.PathUsage) {
	if usage.FolderMarkers == 0 {
		return
	}
	s.app.note(s.command, folderMarkersCounted(usage.FolderMarkers, " under "+printableTarget(at.at(usage.Path))))
}

// folderMarkersCounted is the sentence of du's and ls's note of folder
// markers: "N folder markers WHERE are counted in FILES", with is for one.
func folderMarkersCounted(count int64, where string) string {
	if count == 1 {
		return "1 folder marker" + where + " is counted in FILES"
	}
	return FormatCount(count) + " folder markers" + where + " are counted in FILES"
}

// leftOut is the sentence of count things under a target that a size
// leaves out: "N files under slug:path have no recorded length and are not
// in SIZE", with has and is for one.
func leftOut(count int64, one, many, under, what, column string) string {
	if count == 1 {
		return "1 " + one + under + " has no recorded " + what + " and is not in " + column
	}
	return FormatCount(count) + " " + many + under + " have no recorded " + what + " and are not in " + column
}

// warnDuCoverage describes what the listing left out. If the listing lacks
// TARGET, it also warns that the path may be missing or among those omissions.
func (s *session) warnDuCoverage(at resolved, usage apiv1.PathUsage) {
	if usage.Coverage != apiv1.CoverageTruncated {
		return
	}
	if usage.UnreadEntriesOnly != nil {
		s.app.noteUnreadEntries(s.command, *usage.UnreadEntriesOnly, usage.Path != "" && !s.readingLive())
	} else {
		s.app.warn(s.command, "the listing is not complete")
	}
	if usage.Kind == nil {
		s.app.warn(s.command, printableTarget(at.at(usage.Path))+" is not in this inventory, which is incomplete: it may be missing, or in what the listing left out")
	}
}

// noteDu writes du's warnings and notes after its rows; marks says what
// the cells of COST/MO have, and byRow that the rows are the fixed table,
// which -o wide gives an UNPRICED column.
func (s *session) noteDu(at resolved, usage apiv1.PathUsage, hasCost bool, marks costMarks, byRow bool) {
	s.warnDuCoverage(at, usage)
	if hasCost && usage.Pricing != nil {
		s.noteCosts(estimateNote(usage.Pricing.RatesAsOf.Time, false), marks, bucketCostNote(usage.Pricing, marks.assumed))
		if note := tieringNote(usage); note != "" {
			s.app.note(s.command, note)
		}
	}

	cost := usage.EstimatedStorageCost
	if cost == nil || cost.UnpricedObjects == 0 {
		return
	}
	target := printableTarget(at.at(usage.Path))
	if !hasCost && !hasAmount(cost) {
		message := "nothing under " + target + " could be priced"
		if usage.Pricing == nil {
			message += ": " + at.label() + " has no list price"
		}
		s.app.note(s.command, message)
		return
	}
	var steps []step
	if byRow && s.app.format == formatTable {
		steps = append(steps, step{"to see them by row", "-o wide"})
	}
	truncated := usage.Coverage == apiv1.CoverageTruncated && usage.UnreadEntriesOnly == nil
	s.app.note(s.command, duUnpricedLabel(cost, truncated)+" under "+target+" have no price and are not in COST/MO", steps...)
}

// duUnpricedLabel is unpricedCostLabel with a lower-bound mark before the
// count and a known size when the answer is truncated.
func duUnpricedLabel(cost *apiv1.EstimatedStorageCost, truncated bool) string {
	if !truncated || cost == nil || cost.UnpricedObjects == 0 {
		return unpricedCostLabel(cost)
	}

	unit := " files"
	if cost.UnpricedObjects == 1 {
		unit = " file"
	}

	return cellBound(costGroupedDigits(cost.UnpricedObjects), true) + unit + ", " + sizeCell(cost.UnpricedBytes, true)
}
