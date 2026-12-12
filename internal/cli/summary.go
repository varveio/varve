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

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/pathsummary"
)

const summaryCommand = "summary"

// summaryWait bounds the call of summary a little past getFilePatterns's own
// 30-second limit, so that the operation's refusal arrives before the call
// is given up.
const summaryWait = 35 * time.Second

func (a *app) newSummary() *cobra.Command {
	var live liveReadFlags
	command := &cobra.Command{Use: summaryCommand + " TARGET", Short: "Show the repeating layouts of the keys under a prefix of a Bucket", Args: operands([]string{"TARGET"}, 0, false)}
	command.Flags().Bool("fields", false, "Show the observed fields under each layout")
	command.Flags().Bool("all", false, "Show every layout, and cut no line to fit the terminal")
	command.Flags().Bool("layouts", false, "Show the layouts even where they sum up little")
	command.Flags().Bool("folders", false, "Show the folders in place of the layouts")
	operationCommand(command)
	live.add(command)
	setFormats(command, []outputFormat{formatTable, formatTSV, formatJSON})
	command.RunE = func(command *cobra.Command, args []string) error {
		if err := (rules{needs: [][2]string{{"s3-region", "anonymous"}}, excludes: [][2]string{{"anonymous", "refresh"}, {"layouts", "folders"}}}).check(command); err != nil {
			return err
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
			if live.refresh {
				typedPath := at.path
				if at, target.word, err = s.refreshTargetBeforeRead(ctx, at, target.word); err != nil {
					return err
				}
				if at.path != typedPath {
					word += "/"
				}
			}
			source, budget, err := live.params(at, s.noInventoryLive(ctx, at))
			if err != nil {
				return err
			}
			readCtx, done := s.liveReadContext(ctx, at, source != nil, summaryWait)
			params := apiv1.GetFilePatternsParams{Path: &at.path, Source: source, MaxDurationSeconds: budget}
			if live.anonymous {
				params.Anonymous = new(true)
			}
			response, err := s.readLayouts(readCtx, at, params)
			if source == nil && isCode(err, apierr.CodeInvalidPath) {
				if folder, held, _ := s.heldFolder(readCtx, at, false); held {
					at, params.Path, word, target.word = s.useFolder(folder), &folder.path, word+"/", target.word+"/"
					response, err = s.readLayouts(readCtx, at, params)
				}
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
				if source != nil && at.storage.Kind == apiv1.StorageKindFilesystem && errors.As(err, &failure) && failure.Code() == apierr.CodeFilePatternsRowLimit {
					details := failureDetails(failure.Details())
					bytes := details.count("allocated_bytes")
					sentence := fmt.Sprintf("summary reached its %s-entry limit after counting %s files and %s on disk",
						FormatCount(details.count("limit_rows")), FormatCount(details.count("file_count")), sizeCell(&bytes, false))
					return explained(failure, failureText{sentence: sentence, steps: []step{
						{"to take an inventory", commandLine(programName+" inventory create", at.label())},
					}})
				}
				if errors.As(err, &failure) && (failure.Code() == apierr.CodeFilePatternsTimeLimit || failure.Code() == apierr.CodeFilePatternsRowLimit) {
					return explained(failure, summaryLimitText(failure.Code(), failureDetails(failure.Details()), at.address(), target.word, word, at.path, at.storage.Kind == apiv1.StorageKindFilesystem))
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
				return errors.New("summary response contains a null file count")
			}
			writer := command.OutOrStdout()
			switch a.format {
			case formatJSON:
				return writeJSON(writer, response.Body)
			case formatTSV:
				return writeSummaryTSV(writer, response.JSON200, a.flags.noHeader)
			default:
				now := a.now()
				if err := a.writeSummary(command, now, printableTarget(at.shown(response.JSON200.Path)), word, response, source != nil); err != nil {
					return err
				}
				if source != nil {
					s.inventoryTip(at, response.HTTPResponse.Header.Get("Varve-Suggested-Inventory"), readDuration)
					return nil
				}
				s.inventoryAgeNote(ctx, at, target.word, now.Sub(response.JSON200.ObservedAt.Time))()
				scope := response.JSON200.Path
				return s.noteMeasuredAfter(ctx, at.storage, apiv1.PathFilter{UnderPath: &scope}, &scope, response.JSON200.ObservedAt.Time)
			}
		})
	}
	return command
}

// summaryLimitText is FILE_PATTERNS_TIME_LIMIT or FILE_PATTERNS_ROW_LIMIT for people:
// the limit, what the prefix holds at least, and two ways on. address is
// the target as it is printed, typed as it was typed, and word its Bucket
// address, under which the folder step names FOLDER/.
func summaryLimitText(code apierr.Code, details failureDetails, address, typed, word, prefix string, filesystem bool) failureText {
	sentence := fmt.Sprintf("summary exceeded %d seconds: %s holds at least %s entries", details.count("limit_seconds"), printableTarget(address), FormatCount(details.count("entries_read")))
	if code == apierr.CodeFilePatternsRowLimit {
		sentence = fmt.Sprintf("summary reads at most %s entries: %s holds more", FormatCount(details.count("limit_rows")), printableTarget(address))
	}

	if _, kept := redacted(typed); kept < len(typed) {
		return failureText{sentence: sentence}
	}

	return failureText{sentence: sentence, steps: []step{
		{"to see its folders by size", commandLine(programName+" du", typed, "--depth", "1")},
		{"to summarize one folder of it", commandLine(programName+" summary", summaryFolderWord(word, prefix, "FOLDER", filesystem))},
	}}
}

func writeSummaryTSV(w io.Writer, r *apiv1.FilePatternSummary, noHeader bool) error {
	if !noHeader {
		if _, err := fmt.Fprintln(w, "template\tfile_count\tsize_bytes\texample\tunsized_files\tallocated_bytes"); err != nil {
			return err
		}
	}

	if r.Abstained {
		return nil
	}
	for _, row := range r.Rows {
		var example *string
		if len(row.Examples) > 0 {
			example = &row.Examples[0]
		}
		if _, err := fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%d\t%s\n", tsvValue(row.Template), *row.Matched.FileCount, tsvValue(row.Matched.SizeBytes), tsvValue(example), row.Matched.UnsizedFiles, tsvValue(row.Matched.AllocatedBytes)); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) writeSummary(command *cobra.Command, now time.Time, label, target string, response *apiv1.GetFilePatternsResponse, live bool) error {
	r := response.JSON200
	flags := command.Flags()
	fields, _ := flags.GetBool("fields")
	all, _ := flags.GetBool("all")
	lowerBound := inventoryResultIsLowerBound(&apiv1.InventoryResult{
		Coverage: r.Coverage, UnreadEntriesOnly: r.UnreadEntriesOnly,
	})
	options := pathsummary.TableOptions{
		Fields: fields, Truncated: lowerBound, Incomplete: r.Coverage == apiv1.CoverageTruncated,
		Width: a.screen.width, All: all,
	}
	if layouts, _ := flags.GetBool("layouts"); layouts {
		options.View = pathsummary.ViewLayouts
	}
	if folders, _ := flags.GetBool("folders"); folders {
		options.View = pathsummary.ViewFolders
	}
	filesystem := strings.HasPrefix(r.StorageID, string(extid.Filesystem)+"_")
	options.FolderCommand = func(name string) string {
		folder := step{text: summaryFolderCommand(target, r.Path, name, filesystem)}
		return a.connected(command, []step{folder})[0].text
	}
	options.FolderSizes = a.connected(command, []step{{text: commandLine(programName+" du", target)}})[0].text
	switch {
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
	if err := pathsummary.WriteTable(command.OutOrStdout(), tableSummary(r, filesystem), label, lineTime(r.ObservedAt), options); err != nil {
		return err
	}
	a.screen.rowsPrinted()
	switch {
	case filesystem && r.Subtree.UnmeasuredEntries > 0:
		a.note(command, leftOut(r.Subtree.UnmeasuredEntries, "entry", "entries", " under "+label, "space on disk", "the sizes"))
	case !filesystem && r.Subtree.UnsizedFiles > 0:
		a.note(command, leftOut(r.Subtree.UnsizedFiles, "file", "files", " under "+label, "length", "the sizes"))
	}

	return nil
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
func summaryFolderCommand(target, prefix, child string, filesystem bool) string {
	word := summaryFolderWord(target, prefix, child, filesystem)
	if strings.IndexByte(word, 0) >= 0 {
		return "This folder contains NUL and cannot be passed as a command-line argument."
	}
	if strings.ContainsFunc(word, hostile) {
		// Use printable shell source. The final slash also preserves internal newlines
		// when the shell removes trailing newlines from the command substitution.
		var quoted strings.Builder
		quoted.WriteString(programName + ` summary "$(printf '`)
		for i := 0; i < len(word); i++ {
			fmt.Fprintf(&quoted, "\\%03o", word[i])
		}
		quoted.WriteString(`')"`)
		return quoted.String()
	}
	return programName + " summary " + shellWord(word, false)
}

// summaryHasCounts validates the counts consumed by the table and TSV renderers.
func summaryHasCounts(r *apiv1.FilePatternSummary) bool {
	return r.Subtree.FileCount != nil && r.Direct.FileCount != nil && r.Covered.FileCount != nil &&
		r.Outside.FileCount != nil && r.Descriptors.FileCount != nil &&
		!slices.ContainsFunc(r.Rows, func(row apiv1.FilePatternSummaryRow) bool { return row.Matched.FileCount == nil }) &&
		!slices.ContainsFunc(r.DescriptorFiles, func(file apiv1.FilePatternSummaryDescriptor) bool { return file.Matched.FileCount == nil }) &&
		!slices.ContainsFunc(r.ImmediateFolders, func(folder apiv1.FilePatternSummaryFolder) bool { return folder.Subtree.FileCount == nil }) &&
		!slices.ContainsFunc(r.UncoveredBranches, func(branch apiv1.FilePatternSummaryBranch) bool { return branch.Subtree.FileCount == nil })
}

// tableMeasure gives the renderer the size it prints: the space on disk
// on a Filesystem and the length on a Bucket. A null space says alone that
// no entry's is known; Entries is the fewest entries that agree with it.
func tableMeasure(m apiv1.Measure, onDisk bool) pathsummary.Measure {
	answer := pathsummary.Measure{Count: *m.FileCount, Unsized: m.UnsizedFiles}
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

func tableExamples(files []apiv1.FilePatternSummaryFile, onDisk bool) []pathsummary.Example {
	var result []pathsummary.Example
	for _, f := range files {
		e := pathsummary.Example{Size: -1}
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
// it, with the sizes of a Filesystem's answer the space on disk.
func tableSummary(r *apiv1.FilePatternSummary, onDisk bool) pathsummary.Summary {
	s := pathsummary.Summary{
		Total:   tableMeasure(r.Subtree, onDisk),
		Direct:  tableMeasure(r.Direct, onDisk),
		Matched: tableMeasure(r.Covered, onDisk),
		Abstain: r.Abstained,
		Inference: pathsummary.Inference{
			SampleSize: &r.SampledFileCount,
			Reasons:    r.Caps,
		},
		Loose: pathsummary.LooseSummary{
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
	if r.OtherEntries != nil && r.OtherEntries.FileCount != nil {
		s.Others = tableMeasure(*r.OtherEntries, onDisk)
	}

	for _, d := range r.DescriptorFiles {
		descriptor := pathsummary.NamedMeasure{Name: d.Name, Measure: tableMeasure(d.Matched, onDisk)}
		if d.Nearest != nil {
			descriptor.Nearest = *d.Nearest
		}
		s.DescriptorFiles = append(s.DescriptorFiles, descriptor)
	}
	for _, folder := range r.ImmediateFolders {
		s.Folders = append(s.Folders, pathsummary.NamedMeasure{Name: folder.Name, Measure: tableMeasure(folder.Subtree, onDisk)})
		if folder.LayoutConfirmed != nil {
			s.FolderLayouts[folder.Name] = *folder.LayoutConfirmed
		}
	}
	for _, b := range r.UncoveredBranches {
		s.UncoveredBranches = append(s.UncoveredBranches, pathsummary.BranchHint{
			Name:             b.Name,
			Total:            tableMeasure(b.Subtree, onDisk),
			Covered:          tableMeasure(b.Covered, onDisk),
			UnexplainedBytes: b.UnexplainedBytes,
		})
	}
	for _, row := range r.Rows {
		item := pathsummary.Row{Template: row.Template, Group: row.Group, Measure: tableMeasure(row.Matched, onDisk), Examples: row.Examples}
		for _, f := range row.Fields {
			item.Fields = append(item.Fields, tableField(f))
		}
		s.Top = append(s.Top, item)
	}
	return s
}

// tableField reads a field's profile back into the engine's evidence.
// Exactly one of distinct and distinct_more_than is set when it has one.
func tableField(f apiv1.FilePatternSummaryField) pathsummary.Evidence {
	e := pathsummary.Evidence{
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

	st := &pathsummary.FieldStatistics{Timestamp: f.CalendarTimestamp}
	if f.Distinct != nil {
		st.Distinct = *f.Distinct
	}
	if f.DistinctMoreThan != nil {
		st.MoreThan = *f.DistinctMoreThan
	}
	if f.FixedWidth != nil {
		st.Width = *f.FixedWidth
	}
	if f.RangeStatus != nil {
		st.Range = string(*f.RangeStatus)
	}
	for _, v := range f.TopValues {
		st.Top = append(st.Top, pathsummary.ValueFrequency{Value: v.Value, Paths: v.FileCount})
	}
	e.Statistics = st
	return e
}
