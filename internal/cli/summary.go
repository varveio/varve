// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/varveio/pathshape"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/storage"
)

// patternsTableFlags are the flags that choose what the table report of
// patterns shows. No other format takes them, and a step to another folder
// keeps them.
var patternsTableFlags = []string{"values", "full", "outside"}

// patternsRules are the flags patterns refuses together.
var patternsRules = rules{
	needs:    [][2]string{{"s3-region", "anonymous"}},
	excludes: append([][2]string{{"read-large", "live"}, {"read-large", "anonymous"}}, refreshExcludes...),
	because: map[[2]string]string{
		{"read-large", "live"}:      "--read-large reads the inventory in use",
		{"read-large", "anonymous"}: "--read-large reads an inventory, which an unrecorded Bucket does not have",
	},
}

// summaryWait bounds the call of patterns a little past getPathPatterns's own
// 30-second limit, so that the operation's refusal arrives before the call
// is given up.
const summaryWait = 35 * time.Second

func (a *app) newSummary() *cobra.Command {
	var live liveReadFlags
	command := &cobra.Command{Use: "patterns TARGET", Short: "Find the repeating path patterns under a folder or Bucket prefix", Args: operands([]string{"TARGET"}, 0, false)}
	command.Flags().Bool("values", false, "Show the values, ranges and file counts of each varying part under each pattern")
	command.Flags().Bool("full", false, "Show every pattern, and cut no line to fit the terminal")
	command.Flags().Bool("outside", false, "Show up to 32 files outside the patterns, and README, LICENSE and similar files by name")
	command.Flags().Bool("read-large", false, "Read a Bucket path of more than 1,000,000 objects from its inventory, within 30 seconds")
	operationCommand(command)
	live.add(command)
	setFormats(command, []outputFormat{formatTable, formatTSV, formatJSON})
	command.RunE = func(command *cobra.Command, args []string) error {
		if err := patternsRules.check(command); err != nil {
			return err
		}
		if a.format != formatTable {
			for _, name := range patternsTableFlags {
				if command.Flags().Changed(name) {
					return mistakef("--%s applies to the table and cannot be used with -o %s", name, a.format)
				}
			}
		}
		target, err := a.refreshReadTarget(args[0], live.refresh)
		if err != nil {
			return err
		}
		return a.run(command, refreshReadAccess(live.refresh), 0, func(ctx context.Context, s *session) error {
			at, err := s.resolveBucketRead(ctx, target, live.anonymous, live.region)
			if err != nil {
				return err
			}
			word := target.word
			// A mapped local path loses the trailing slash during resolution.
			// Use its mapped Bucket address to retain the literal key prefix.
			if target.form == formHeadRest && word != target.head+":"+target.tail {
				word = target.head + ":" + target.tail
			}
			readLarge, _ := command.Flags().GetBool("read-large")
			// Reject a Bucket-only read before a refresh can publish a new listing.
			if readLarge && at.storage.Kind != apiv1.StorageKindBucket {
				return newFailure(apierr.CodeInvalidRequest, map[string]any{"field": "read_large"},
					"--read-large reads the inventory of a Bucket alone")
			}
			if live.refresh {
				typedPath := at.path
				if at, target.word, err = s.refreshTargetBeforeRead(ctx, at, target.word); err != nil {
					return err
				}
				if at.path != typedPath {
					word += "/"
				}
			}
			if live.force || live.anonymous {
				if err := s.refuseLiveOnClient(at, target.word); err != nil {
					return err
				}
			}
			source, budget, err := live.params(at, s.noInventoryLive(ctx, at))
			if err != nil {
				return err
			}
			if readLarge && source != nil {
				return mistakef("--read-large reads the inventory in use")
			}
			readCtx, done := s.liveReadContext(ctx, at, source != nil, summaryWait)
			params := apiv1.GetPathPatternsParams{Path: &at.path, Source: source, MaxDurationSeconds: budget}
			if live.anonymous {
				params.Anonymous = new(true)
			}
			if readLarge {
				params.ReadLarge = new(true)
			}
			response, err := s.readPatterns(readCtx, at, params)
			typedPath := at.path
			if err != nil {
				at, word = s.refusedFor(at, word, err)
			} else if response.JSON200 != nil {
				at, word = s.answeredFor(at, word, response.JSON200.Path)
			}
			if at.path != typedPath {
				target.word += "/"
			}
			readDuration := done()
			if source != nil && !live.anonymous && (err == nil || liveReadFailed(err)) {
				s.noteCredentialedUse(at.storage)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				var failure *apierr.Error
				if source != nil && at.storage.Kind == apiv1.StorageKindFilesystem && errors.As(err, &failure) && failure.Code() == apierr.CodePathPatternsReadLimit {
					details := failureDetails(failure.Details())
					bytes := details.count("allocated_bytes")
					sentence := fmt.Sprintf("varve patterns reached its %s-entry limit after counting %s files and %s on disk",
						FormatCount(details.count("limit_entries")), FormatCount(details.count("file_count")), sizeCell(&bytes, false))
					return explained(failure, failureText{sentence: sentence, steps: []step{
						{"to take an inventory", a.commandLine(programName+" inventory create", at.label())},
					}})
				}
				if errors.As(err, &failure) && failure.Code() == apierr.CodePathPatternsReadLimit && failure.Details()["reason"] != nil {
					return explained(failure, summaryLargeText(a.host, failureDetails(failure.Details()), at.address(), target.word, at.label(), s.serverReadOnly(ctx)))
				}
				if errors.As(err, &failure) && (failure.Code() == apierr.CodePathPatternsTimeLimit || failure.Code() == apierr.CodePathPatternsReadLimit) {
					text := summaryLimitText(a.host, failure.Code(), failureDetails(failure.Details()), at.address(), target.word, word, at.path, at.storage.Kind == apiv1.StorageKindFilesystem, summaryReadFlags(command, source != nil))
					return explained(failure, text)
				}
				if source != nil && at.storage.Kind == apiv1.StorageKindFilesystem && a.format != formatJSON && isReason(err, storage.ReasonNotAFolder) {
					if refusal := s.summaryTargetRefusal(ctx, at, nil, source, a.format == formatTSV); refusal != nil {
						return refusal
					}
				}
				return s.liveReadRefusal(at, target.word, err)
			}
			if response.JSON200 == nil {
				return unexpected(response.Status())
			}
			if err := s.checkRefreshedInventory(at, response.JSON200.InventoryID, target.word); err != nil {
				return err
			}
			if !summaryHasCounts(response.JSON200) {
				return errors.New("the patterns answer contains a null file count")
			}
			if source == nil && at.storage.Kind == apiv1.StorageKindFilesystem && *response.JSON200.Subtree.FileCount == 0 {
				if err := s.summaryTargetRefusal(ctx, at, response.JSON200.InventoryID, nil, a.format == formatTSV); err != nil {
					return err
				}
			}
			writer := command.OutOrStdout()
			switch a.format {
			case formatJSON:
				return writeJSON(writer, response.Body)
			case formatTSV:
				return writeSummaryTSV(writer, response.JSON200, a.flags.noHeader)
			default:
				now := a.now()
				// An estimate's step counts it exactly: not on a read-only server, and not of a
				// public Bucket, which the record does not hold.
				count := ""
				if response.JSON200.Estimate != nil && at.public == nil && !s.serverReadOnly(ctx) {
					count = a.connected(command, []step{{text: a.commandLine(programName+" inventory analyze", at.label(), "--pattern-counts", "fresh")}})[0].text
				}
				label := printableTarget(at.shown(response.JSON200.Path))
				if live.refresh {
					a.note(command, "refreshed "+label+" in the inventory in use")
				}
				if err := a.writeSummary(command, now, label, word, count, response, at.storage.ShownOnDisk(), source != nil); err != nil {
					return err
				}
				if source != nil {
					s.inventoryTip(at, response.HTTPResponse.Header.Get("Varve-Suggested-Inventory"), readDuration)
					return nil
				}
				if outdated := response.JSON200.OutdatedAlgorithm; outdated != nil && *outdated {
					var steps []step
					if !s.serverReadOnly(ctx) {
						// fresh keeps a counted answer counted.
						steps = []step{{"to find them again", a.commandLine(programName+" inventory analyze", at.label(), "--pattern-counts", "fresh")}}
					}
					a.note(command, "another release of Varve found these patterns; this one may find others", steps...)
				}
				s.inventoryAgeNote(ctx, at, target.word, now.Sub(response.JSON200.ObservedAt.Time))()
				scope := response.JSON200.Path
				return s.noteMeasuredAfter(ctx, at.storage, apiv1.PathFilter{UnderPath: &scope}, &scope, response.JSON200.CurrentThrough.Time)
			}
		})
	}
	return command
}

// summaryTargetRefusal is du's refusal of the TARGET of patterns of a
// Filesystem (duRefusal) from an inventory that counts no file there, or from
// source, live, which refused it as no folder: a
// file, another entry that is no folder, or a path that a complete
// listing does not have, which getPathPatterns answers with counts of 0.
// A Bucket prefix with nothing under it is no failure of a summary. It reads getUsage of
// the path alone, within the summary's own wait, to learn which it is, and
// is nil for a folder, and where getUsage read another inventory than the
// summary's (inventory), which says nothing of the one summarized. Where
// getUsage fails, as when the inventory was detached in between, it is nil
// too, and the summary is printed as answered; only the end of ctx is
// returned.
func (s *session) summaryTargetRefusal(ctx context.Context, at resolved, inventory *apiv1.InventoryID, source *apiv1.Source, wire bool) error {
	read, cancel := callContext(ctx, summaryWait)
	defer cancel()
	response, err := s.duUsage(read, at, apiv1.GetUsageParams{Path: &at.path, Depth: new(0), Source: source})
	if err != nil {
		return ctx.Err()
	}
	usage := *response.JSON200
	if source == nil && (inventory == nil || usage.InventoryID == nil || *usage.InventoryID != *inventory) {
		return nil
	}
	return s.duRefusal(ctx, at, usage, wire)
}

// largePathUsageLimit is the most objects of a path for which a refused
// read of patterns offers du: what a server's usage report reads on
// request (explore.DefaultUsageReadLimit), and what a read-only server's
// does (compose.BoundedUsageLimits).
const (
	largePathUsageLimit         = 100_000_000
	largePathUsageLimitReadOnly = 5_000_000
)

// summaryLargeText is PATH_PATTERNS_READ_LIMIT for people where it has a
// reason: a path of a Bucket that a summary does not read on request,
// how to read it anyway and, by the reason, what stores its patterns, which
// a read-only server does not, or how to list it. Where du can read the
// path, a step shows its folders by size. address is the target as
// it is printed, typed as it was typed, and storage the storage's slug.
func summaryLargeText(h host, details failureDetails, address, typed, storage string, readOnly bool) failureText {
	sentence := fmt.Sprintf("finding the patterns of %s means reading %s objects, more than the %s read on request", printableTarget(address), FormatCount(details.count("file_count")), FormatCount(details.count("limit_entries")))
	if _, kept := redacted(typed); kept < len(typed) {
		return failureText{sentence: sentence}
	}

	steps := []step{{"to read it anyway, within 30 seconds", h.targetLine(programName+" patterns", typed, "--read-large")}}
	// du reads a path with no stored totals from its inventory, up to a
	// limit of its own: above it the step would only be refused in turn.
	usageLimit := int64(largePathUsageLimit)
	if readOnly {
		usageLimit = largePathUsageLimitReadOnly
	}
	if details.count("file_count") <= usageLimit {
		steps = append(steps, step{"to see its folders by size", h.targetLine(programName+" du", typed, "--depth", "1")})
	}
	count := h.commandLine(programName+" inventory analyze", storage)
	switch reason := details.text("reason"); {
	case reason == "not_registered" && !readOnly:
		// An analysis registers every folder this large, but not from a
		// truncated inventory: registering the path is the step there.
		steps = append(steps, step{"to store its patterns", count}, step{"if they are still not stored", h.targetLine(programName+" register", typed)})
	case reason == "not_analyzed" && !readOnly:
		steps = append(steps, step{"to store its patterns", count})
	case reason == "prefix_listing":
		steps = append(steps, step{"to list what it holds, a page at a time", h.targetLine(programName+" ls", typed)})
	}
	return failureText{sentence: sentence, steps: steps}
}

// summaryLimitText is PATH_PATTERNS_TIME_LIMIT or PATH_PATTERNS_READ_LIMIT for people:
// the limit, what the prefix holds at least, and two ways on, each with the
// read flags source. address is the target as it is printed, typed as it
// was typed, and word its Bucket address, under which the folder step
// names FOLDER/.
func summaryLimitText(h host, code apierr.Code, details failureDetails, address, typed, word, prefix string, filesystem bool, source []string) failureText {
	sentence := fmt.Sprintf("varve patterns exceeded %d seconds: %s holds at least %s entries", details.count("limit_seconds"), printableTarget(address), FormatCount(details.count("entries_read")))
	if code == apierr.CodePathPatternsReadLimit {
		sentence = fmt.Sprintf("varve patterns reads at most %s entries: %s holds more", FormatCount(details.count("limit_entries")), printableTarget(address))
	}

	if _, kept := redacted(typed); kept < len(typed) {
		return failureText{sentence: sentence}
	}

	return failureText{sentence: sentence, steps: []step{
		{"to see its folders by size", h.targetLine(h.commandLine(programName+" du", source...), typed, "--depth", "1")},
		{"to find the patterns of one folder of it", h.targetLine(h.commandLine(programName+" patterns", source...), summaryFolderWord(word, prefix, "FOLDER", filesystem))},
	}}
}

// summaryTSVColumns are the columns of patterns -o tsv, in order.
var summaryTSVColumns = []string{"pattern", "display_pattern", "file_count", "size_bytes", "example", "unsized_files", "allocated_bytes", "abstained", "coverage"}

// writeSummaryTSV prints every row of the answer, each with the verdict and
// the coverage of the whole answer. The rows of an estimate have no counts,
// and it has no verdict.
func writeSummaryTSV(w io.Writer, r *apiv1.PathPatterns, noHeader bool) error {
	var out strings.Builder
	if !noHeader {
		out.WriteString(strings.Join(summaryTSVColumns, "\t") + "\n")
	}

	for _, row := range r.Rows {
		var example *string
		if len(row.Examples) > 0 {
			example = &row.Examples[0]
		}
		var files, size, unsized, allocated any
		if r.Estimate == nil {
			files, size, unsized, allocated = row.Matched.FileCount, row.Matched.SizeBytes, row.Matched.UnsizedFiles, row.Matched.AllocatedBytes
		}
		cells := []string{
			tsvValue(row.Pattern), tsvValue(tablePattern(row).Display()), tsvValue(files), tsvValue(size), tsvValue(example),
			tsvValue(unsized), tsvValue(allocated), tsvValue(r.Abstained), tsvValue(r.Coverage),
		}
		out.WriteString(strings.Join(cells, "\t") + "\n")
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// writeSummary prints a pattern report. disk says that its sizes are the space
// on disk (Storage.ShownOnDisk), and live that a live read answered it.
func (a *app) writeSummary(command *cobra.Command, now time.Time, label, target, count string, response *apiv1.GetPathPatternsResponse, disk, live bool) error {
	r := response.JSON200
	flags := command.Flags()
	values, _ := flags.GetBool("values")
	full, _ := flags.GetBool("full")
	truncated := inventoryResultIsLowerBound(&apiv1.InventoryResult{
		Coverage: r.Coverage, UnreadEntriesOnly: r.UnreadEntriesOnly,
	})
	width := a.screen.width
	if a.flags.noTruncate {
		width = 0
	}
	options := pathshape.TableOptions{
		Values: values, Truncated: truncated, Incomplete: r.Coverage == apiv1.CoverageTruncated,
		Width: width, Full: full, Color: a.color(), NoHeader: a.flags.noHeader,
		Names:       pathshape.OptionNames{Values: "--values", Full: "--full"},
		UnknownSize: unknownSize,
	}
	filesystem := strings.HasPrefix(r.StorageID, string(extid.Filesystem)+"_")
	source := summaryReadFlags(command, live)
	folderFlags := slices.Concat(source, tableFlagsGiven(command))
	options.NextCommand = func(prefix string) string {
		folder := step{text: summaryFolderCommand(a.host, target, r.Path, strings.TrimSuffix(prefix, "/"), filesystem, folderFlags...)}
		return a.connected(command, []step{folder})[0].text
	}
	sizes := step{text: a.targetLine(a.commandLine(programName+" du", source...), target)}
	options.FolderSizes = a.connected(command, []step{sizes})[0].text
	switch {
	case r.ReadStopped != nil:
		a.warn(command, readStoppedWarning(r))
	case r.UnreadEntriesOnly != nil:
		a.noteUnreadEntries(command, *r.UnreadEntriesOnly, r.Path != "" && !live)
	case options.Truncated:
		a.warn(command, "the listing is not complete")
	}
	options.Source = inventorySourceLine(now, r.ObservedAt, false)
	if live {
		options.Source = listedLive(r.ObservedAt)
		options.SymbolBounds = true
	}
	// An estimate counts no row: it has its own rows, and the notes of
	// every answer around them.
	if r.Estimate != nil {
		if err := writeEstimate(command.OutOrStdout(), options.Source, label, options.Truncated, a.flags.noHeader, count, r); err != nil {
			return err
		}
	} else {
		summary, err := tableSummary(r, disk)
		if err != nil {
			return err
		}
		if err := pathshape.WriteTable(command.OutOrStdout(), summary, label, lineTime(r.ObservedAt), options); err != nil {
			return err
		}
		if outside, _ := flags.GetBool("outside"); outside {
			mark := lowerBound
			if live {
				mark = cellBound
			}
			if err := writeSummaryOutside(command.OutOrStdout(), r, disk, truncated, mark); err != nil {
				return err
			}
		}
	}
	a.screen.rowsPrinted()
	switch {
	case disk && r.Subtree.UnmeasuredEntries > 0:
		a.note(command, leftOut(r.Subtree.UnmeasuredEntries, "entry", "entries", " under "+label, "space on disk", "the sizes"))
	case !disk && r.Subtree.UnsizedFiles > 0:
		a.note(command, leftOut(r.Subtree.UnsizedFiles, "file", "files", " under "+label, "length", "the sizes"))
	}

	return nil
}

// writeSummaryOutside prints every retained outside-pattern example and
// descriptor file in r at full width with hostile path characters escaped.
// Empty sections are omitted. mark formats lower-bound counts and sizes
// (lowerBound for inventory lines, cellBound for live lines).
func writeSummaryOutside(w io.Writer, r *apiv1.PathPatterns, onDisk, truncated bool, mark func(string, bool) string) error {
	if len(r.OutsideExamples) > 0 {
		if _, err := fmt.Fprintln(w, "  Outside examples:"); err != nil {
			return err
		}
		for _, f := range r.OutsideExamples {
			path := "[path omitted]"
			if f.Path != nil {
				path = printablePath(*f.Path)
			}
			size := f.SizeBytes
			if onDisk {
				size = f.AllocatedBytes
			}
			if _, err := fmt.Fprintf(w, "    %s (%s)\n", path, summarySize(size, false, mark)); err != nil {
				return err
			}
		}
	}

	if len(r.DescriptorFiles) > 0 {
		if _, err := fmt.Fprintln(w, "  README, LICENSE and similar files, in the patterns or outside them:"); err != nil {
			return err
		}
		for _, d := range r.DescriptorFiles {
			size := d.Matched.SizeBytes
			if onDisk {
				size = d.Matched.AllocatedBytes
			}
			nearest := "[path omitted]"
			if d.Nearest != nil {
				nearest = printablePath(*d.Nearest)
			}
			if _, err := fmt.Fprintf(w, "    %s · %s · %s · nearest %s\n",
				printablePath(d.Name),
				mark(plural(*d.Matched.FileCount, "file"), truncated),
				summarySize(size, truncated, mark),
				nearest); err != nil {
				return err
			}
		}
	}

	return nil
}

// unknownSize stands for a size that a report of patterns does not know.
const unknownSize = "unknown"

// summarySize formats a summary byte figure, or unknownSize when absent.
func summarySize(size *int64, truncated bool, mark func(string, bool) string) string {
	if size == nil {
		return unknownSize
	}
	return mark(formatBytes(*size), truncated)
}

// readStoppedWarning says that a read asked for with --read-large stopped
// early, and which objects it summarized.
func readStoppedWarning(r *apiv1.PathPatterns) string {
	read := int64(0)
	if r.Subtree.FileCount != nil {
		read = *r.Subtree.FileCount
	}
	stopped := fmt.Sprintf("the read stopped early to answer within %d seconds: these are the first %s", r.ReadStopped.LimitSeconds, FormatCount(read))
	if total := r.ReadStopped.FileCount; total != nil {
		return stopped + " of " + FormatCount(*total) + " objects by name"
	}
	return stopped + " objects by name"
}

// summaryReadFlags are the flags that put a suggested command on the
// same live read as this one: --live, or --anonymous with any
// --s3-region, and any --max-duration. An inventory read has none, and
// none repeats --refresh.
func summaryReadFlags(command *cobra.Command, live bool) []string {
	if !live {
		return nil
	}
	flags := command.Flags()
	source := publicReadFlags(command)
	if source == nil {
		source = []string{"--live"}
	}
	if duration, _ := flags.GetString("max-duration"); duration != "" {
		source = append(source, "--max-duration", duration)
	}
	return source
}

// tableFlagsGiven are the patternsTableFlags typed, which the command of
// another folder keeps.
func tableFlagsGiven(command *cobra.Command) []string {
	var given []string
	for _, name := range patternsTableFlags {
		if set, _ := command.Flags().GetBool(name); set {
			given = append(given, "--"+name)
		}
	}
	return given
}

// summaryFolderWord is the target of the folder child under target. A Bucket
// scan removes its literal prefix from every key. A disk uses a component
// separator, except after the colon of a bare storage address.
func summaryFolderWord(target, prefix, child string, filesystem bool) string {
	bareURI := prefix == "" && schemePrefix.MatchString(target)
	diskFolder := filesystem && !(prefix == "" && strings.HasSuffix(target, ":"))
	if (bareURI || diskFolder) && !strings.HasSuffix(target, "/") {
		target += "/"
	}
	return target + child + "/"
}

// summaryFolderCommand is the step that summarizes the folder child under
// target, printed as POSIX shell source.
func summaryFolderCommand(h host, target, prefix, child string, filesystem bool, flags ...string) string {
	word := summaryFolderWord(target, prefix, child, filesystem)
	if strings.IndexByte(word, 0) >= 0 {
		return "This folder contains NUL and cannot be passed as a command-line argument."
	}
	line := h.commandLine(programName+" patterns", flags...)
	if strings.HasPrefix(word, "-") {
		line += " --"
	}
	if strings.ContainsFunc(word, hostile) {
		// Use printable shell source. The final slash also preserves internal newlines
		// when the shell removes trailing newlines from the command substitution.
		var quoted strings.Builder
		quoted.WriteString(line + ` "$(printf '`)
		for i := 0; i < len(word); i++ {
			fmt.Fprintf(&quoted, "\\%03o", word[i])
		}
		quoted.WriteString(`')"`)
		return quoted.String()
	}
	return line + " " + shellWord(word, false)
}

// summaryHasCounts validates the counts consumed by the table and TSV
// renderers; an estimate counts the path alone.
func summaryHasCounts(r *apiv1.PathPatterns) bool {
	if r.Estimate != nil {
		return r.Subtree.FileCount != nil && r.Abstained == nil
	}
	return r.Subtree.FileCount != nil && r.Direct.FileCount != nil && r.Covered.FileCount != nil &&
		r.Outside.FileCount != nil && r.Descriptors.FileCount != nil &&
		!slices.ContainsFunc(r.Rows, func(row apiv1.PathPatternRow) bool { return row.Matched.FileCount == nil }) &&
		!slices.ContainsFunc(r.DescriptorFiles, func(file apiv1.PathPatternDescriptor) bool { return file.Matched.FileCount == nil }) &&
		!slices.ContainsFunc(r.ImmediateFolders, func(folder apiv1.PathPatternFolder) bool { return folder.Subtree.FileCount == nil }) &&
		!slices.ContainsFunc(r.UncoveredBranches, func(branch apiv1.PathPatternBranch) bool { return branch.Subtree.FileCount == nil })
}

// tableMeasure gives the renderer the size it prints: the space on disk
// where the storage shows it (Storage.ShownOnDisk) and the length elsewhere.
// A null space says alone that no entry's is known; Entries is the fewest entries that agree with it.
func tableMeasure(m apiv1.Measure, onDisk bool) pathshape.Measure {
	answer := pathshape.Measure{Count: *m.FileCount, Unsized: m.UnsizedFiles}
	size := m.SizeBytes
	if onDisk {
		answer.Unsized, size = m.UnmeasuredEntries, m.AllocatedBytes
		answer.Entries = answer.Unsized
		if size != nil {
			answer.Entries++
		}
	}
	if size != nil {
		answer.Size = *size
	}
	return answer
}

func tableExamples(files []apiv1.PathPatternFile, onDisk bool) []pathshape.Example {
	var result []pathshape.Example
	for _, f := range files {
		e := pathshape.Example{Size: -1}
		if f.Path != nil {
			e.Key = *f.Path
		}
		size := f.SizeBytes
		if onDisk {
			size = f.AllocatedBytes
		}
		if size != nil {
			e.Size = *size
		}
		result = append(result, e)
	}
	return result
}

// tableSummary gives the renderer the answer as the engine would have made
// it, with sizes that are the space on disk where onDisk says so. It keeps the
// version that made it, without which the renderer leaves out the gaps and the
// combinations, and fails where the answer names none.
func tableSummary(r *apiv1.PathPatterns, onDisk bool) (pathshape.Summary, error) {
	s := pathshape.Summary{
		Total:   tableMeasure(r.Subtree, onDisk),
		Direct:  tableMeasure(r.Direct, onDisk),
		Matched: tableMeasure(r.Covered, onDisk),
		Abstain: r.Abstained != nil && *r.Abstained,
		Inference: pathshape.Inference{
			SampleSize: &r.SampledFileCount,
			Reasons:    r.Caps,
		},
		Outside: pathshape.OutsideSummary{
			Measure: tableMeasure(r.Outside, onDisk),
			Unnamed: r.OutsideUnnamedCount,
			Sample:  tableExamples(r.OutsideExamples, onDisk),
		},
		Descriptors:   tableMeasure(r.Descriptors, onDisk),
		Largest:       tableExamples(r.LargestFiles, onDisk),
		FoldersCapped: slices.Contains(r.Caps, "folder_limit"),
		FolderLayouts: map[string]bool{},
		OnDisk:        onDisk,
	}
	// Counts that are not known print nothing, as none does.
	if r.OutsideFolderMarkerCount != nil {
		s.Outside.FolderMarkers = *r.OutsideFolderMarkerCount
	}
	if r.OutsideSkippedCount != nil {
		s.Outside.Skipped = *r.OutsideSkippedCount
	}
	if r.NextFolder != nil {
		s.NextPrefix = *r.NextFolder + "/"
	}
	if r.OtherEntries != nil && r.OtherEntries.FileCount != nil {
		s.Others = tableMeasure(*r.OtherEntries, onDisk)
	}

	for _, d := range r.DescriptorFiles {
		descriptor := pathshape.NamedMeasure{Name: d.Name, Measure: tableMeasure(d.Matched, onDisk)}
		if d.Nearest != nil {
			descriptor.Nearest = *d.Nearest
		}
		s.DescriptorFiles = append(s.DescriptorFiles, descriptor)
	}
	for _, folder := range r.ImmediateFolders {
		s.Folders = append(s.Folders, pathshape.NamedMeasure{Name: folder.Name, Measure: tableMeasure(folder.Subtree, onDisk)})
		if folder.PatternConfirmed != nil {
			s.FolderLayouts[folder.Name] = *folder.PatternConfirmed
		}
	}
	for _, b := range r.UncoveredBranches {
		s.UncoveredBranches = append(s.UncoveredBranches, pathshape.BranchHint{
			Name:             b.Name,
			Total:            tableMeasure(b.Subtree, onDisk),
			Covered:          tableMeasure(b.Covered, onDisk),
			UnexplainedBytes: b.UnexplainedBytes,
		})
	}
	for _, row := range r.Rows {
		item := tablePattern(row)
		item.Measure, item.Examples = tableMeasure(row.Matched, onDisk), row.Examples
		if row.PossibleCombinationCount != nil {
			item.PossibleCombinations = *row.PossibleCombinationCount
		}
		if row.CombinationCount != nil {
			item.Combinations = *row.CombinationCount
		}
		s.Top = append(s.Top, item)
	}
	return pathshape.RestoreSummary(r.AlgorithmVersion, s)
}

// tablePattern reads the pattern of a row back into the engine's row, without
// its figures.
func tablePattern(row apiv1.PathPatternRow) pathshape.Row {
	item := pathshape.Row{Template: row.Pattern, Group: row.Group}
	for _, f := range row.Fields {
		item.Fields = append(item.Fields, tableField(f))
	}
	return item
}

// tableField reads a field's profile back into the engine's evidence.
// Exactly one of distinct and distinct_more_than is set when it has one.
func tableField(f apiv1.PathPatternField) pathshape.Evidence {
	e := pathshape.Evidence{
		Position: f.Placeholder - 1,
		Name:     f.Name,
		Type:     strings.ToUpper(string(f.Type)),
	}
	if f.SameAsField != nil {
		e.SameAsField = *f.SameAsField
	}
	if f.Values != nil {
		e.Codes = strings.Join(*f.Values, ",")
	}
	if f.Min != nil && f.Max != nil {
		e.Min, e.Max, e.Complete = *f.Min, *f.Max, true
	}
	if f.Distinct == nil && f.DistinctMoreThan == nil {
		return e
	}

	st := &pathshape.FieldStatistics{Timestamp: f.CalendarTimestamp, MissingExamples: f.MissingExamples}
	if f.Distinct != nil {
		st.Distinct = *f.Distinct
	}
	if f.DistinctMoreThan != nil {
		st.MoreThan = *f.DistinctMoreThan
	}
	if f.DistinctNumbers != nil {
		st.DistinctNumbers = *f.DistinctNumbers
	}
	if f.FixedWidth != nil {
		st.Width = *f.FixedWidth
	}
	if f.RangeStatus != nil {
		st.Range = string(*f.RangeStatus)
	}
	st.Missing = f.MissingCount
	for _, v := range f.TopValues {
		st.Top = append(st.Top, pathshape.ValueFrequency{Value: v.Value, Paths: v.FileCount})
	}
	e.Statistics = st
	return e
}
