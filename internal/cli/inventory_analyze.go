// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/wire"
)

// newInventoryAnalyze is inventory analyze over analyzeInventory: it analyzes a
// Bucket's inventory in use and stores the totals of its registered
// paths, registering the folders above them unless --no-register-parents
// says not to, and with --register-min-objects its large folders too. The server
// answers at once, and the command waits for the analysis to end: a large Bucket
// takes minutes.
func (a *app) newInventoryAnalyze() *cobra.Command {
	command := &cobra.Command{
		Use:   "analyze STORAGE",
		Short: "Store a Bucket's totals and register its large and parent folders",
		Args:  operands([]string{"STORAGE"}, 0, false),
	}
	operationCommand(command)
	setFormats(command, oneThingFormats)
	var registerMinObjects, registerLimit, patternCounts string
	var registerParents, noRegisterParents, noRegisterMinObjects bool
	stringFlag(command, &registerMinObjects, "register-min-objects", "", formN, "Register every folder of at least N objects (default 1,000,000)")
	command.Flags().BoolVar(&noRegisterMinObjects, "no-register-min-objects", false, "Register no folder by its count of objects")
	command.Flags().BoolVar(&registerParents, "register-parents", false, "Register every folder above a registered path, as by default")
	command.Flags().BoolVar(&noRegisterParents, "no-register-parents", false, "Leave the folders above registered paths as they are")
	stringFlag(command, &registerLimit, "register-limit", "", formN, "Refuse to leave more than N automatic registrations (default 10,000)")
	wordFlag(command, &patternCounts, "pattern-counts", "MODE", []string{"sampled", "known", "fresh"}, "How to count patterns: sampled (count from a sample of names; large folders get estimates, the default), known (count every file against the patterns an earlier analysis stored) or fresh (learn the patterns now and count every file against them, in a second read)")

	command.RunE = func(command *cobra.Command, args []string) error {
		if registerParents && noRegisterParents {
			return mistakef("--register-parents and --no-register-parents cannot be used together")
		}
		if registerMinObjects != "" && noRegisterMinObjects {
			return mistakef("--register-min-objects and --no-register-min-objects cannot be used together")
		}
		if registerLimit != "" && noRegisterMinObjects && noRegisterParents {
			return mistakef("--register-limit needs a rule, and --no-register-min-objects and --no-register-parents turn both off")
		}
		if least, err := parseN(registerMinObjects); registerMinObjects != "" && err == nil && least < 1 {
			return mistakef("--register-min-objects must be at least 1; --no-register-min-objects registers no folder by its count of objects")
		}
		if limit, err := parseN(registerLimit); registerLimit != "" && err == nil && limit < 1 {
			return mistakef("--register-limit must be at least 1")
		}
		storage, err := parseOperand(a.host, operandStorage, args[0])
		if err != nil {
			return err
		}
		var body apiv1.AnalyzeInventoryRequest
		switch {
		case registerMinObjects != "":
			least, _ := parseN(registerMinObjects)
			body.RegisterMinObjects = wire.Of(least)
		case noRegisterMinObjects:
			body.RegisterMinObjects = wire.Null[int64]()
		}
		if registerParents || noRegisterParents {
			body.RegisterParents = new(!noRegisterParents)
		}
		if registerLimit != "" {
			limit, _ := parseN(registerLimit)
			body.RegisterLimit = &limit
		}
		if patternCounts != "" {
			body.PatternCounts = new(apiv1.AnalyzeInventoryRequestPatternCounts(patternCounts))
		}

		return a.run(command, writeRecord, 0, func(ctx context.Context, s *session) error {
			name, err := s.storageName(ctx, storage)
			if err != nil {
				return err
			}
			build, result, err := s.analyzeInventory(ctx, name, body)
			var failure *apierr.Error
			if errors.As(err, &failure) && failure.Code() == apierr.CodeRegistrationLimit {
				return explained(failure, failureText{sentence: failure.Message(), steps: registrationLimitSteps(a.host, storage, failureDetails(failure.Details()), noRegisterParents, noRegisterMinObjects, registerMinObjects, patternCounts)})
			}
			if err != nil {
				return err
			}
			if a.format == formatJSON {
				return writeJSON(command.OutOrStdout(), result)
			}
			if err := writeInventoryAnalysis(command.OutOrStdout(), storage, *build); err != nil {
				return err
			}
			if automatic := build.Automatic; automatic != nil {
				if automatic.RegisteredCount > listedFolders {
					a.note(command, "the folders above are the first "+FormatCount(listedFolders)+" registered",
						step{"to list every automatic registration", a.commandLine(programName+" find", storage+":", "--query", "automatic:true")})
				}
				if automatic.RemovedCount > listedFolders {
					a.note(command, "the folders above are the first "+FormatCount(listedFolders)+" unregistered",
						step{"to have the next analysis name up to 1,000", "add -o json"})
				}
			}
			return nil
		})
	}

	return command
}

// analyzeInventory starts or joins the analysis of the storage name, waits until
// it has ended, showing progress as inventory create does, and returns what it
// stored, with its JSON as the server answered it. The error of one that failed
// is returned as the server's refusal.
func (s *session) analyzeInventory(ctx context.Context, name string, request apiv1.AnalyzeInventoryRequest) (*apiv1.InventoryAnalysis, []byte, error) {
	response, err := s.client.AnalyzeInventoryWithResponse(ctx, name, request)
	if err != nil {
		return nil, nil, err
	}
	started, err := answered(response.JSON200, response.Status())
	if err != nil {
		return nil, nil, err
	}
	label := s.storageLabel(ctx, started.Inventory.StorageID)
	var followed *string
	if analysis := started.Inventory.Analysis; analysis != nil {
		followed = &analysis.ID
	}
	ended, body, err := s.waitWork(ctx, started.Inventory, label, polledWork{
		word:     "analyzing",
		analysis: followed,
		of:       func(answer apiv1.Inventory) apiv1.Inventory { return analysisWork(answer, followed) },
		look:     step{"to see its analysis", s.app.commandLine(programName+" inventory show", started.Inventory.ID, "-o", "json")},
	})
	if err != nil {
		return nil, nil, err
	}
	if body == nil {
		// It ended before the server answered.
		var answer struct{ Inventory json.RawMessage }
		if err := json.Unmarshal(response.Body, &answer); err != nil {
			return nil, nil, err
		}
		body = answer.Inventory
	}

	again := step{"to analyze it again", s.app.commandLine(programName+" inventory analyze", label)}
	analysis := ended.Analysis
	switch {
	case analysis == nil:
		return nil, nil, newFailure(apierr.CodeUnavailable, nil, "the server no longer knows how the analysis of "+label+" ended, as after a restart", again)
	case followed == nil || analysis.ID != *followed:
		return nil, nil, newFailure(apierr.CodeUnavailable, nil, "another analysis of "+label+" has started since, and the server no longer knows how this one ended", again)
	case analysis.Status == apiv1.InventoryStatusFailed && analysis.Error != nil:
		return nil, nil, apierr.New(apierr.Code(analysis.Error.Code), analysis.Error.Message, analysis.Error.Details)
	case analysis.Status == apiv1.InventoryStatusCanceled:
		return nil, nil, newFailure(apierr.CodeCanceled, nil, "the analysis of "+label+" was canceled, and nothing was stored", again)
	case analysis.Result == nil:
		return nil, nil, newFailure(apierr.CodeUnavailable, nil, "the server stopped before the analysis of "+label+" ended, and nothing was stored", again)
	}
	var answer struct {
		Analysis struct{ Result json.RawMessage }
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, nil, err
	}
	return analysis.Result, answer.Analysis.Result, nil
}

// analysisWork is the analysis followed of inventory as a listing (polledWork).
// One that the server does not know, or shows another in place of, has ended.
func analysisWork(inventory apiv1.Inventory, followed *string) apiv1.Inventory {
	analysis := inventory.Analysis
	if analysis == nil || followed == nil || analysis.ID != *followed {
		return apiv1.Inventory{Origin: apiv1.InventoryOriginServer, Status: apiv1.InventoryStatusInterrupted}
	}
	return apiv1.Inventory{Origin: apiv1.InventoryOriginServer, Status: analysis.Status, AttemptStartedAt: &analysis.StartedAt, Progress: analysis.Progress}
}

// writeInventoryAnalysis writes what inventory analyze stored, the storage named
// as it was typed.
func writeInventoryAnalysis(writer io.Writer, storage string, build apiv1.InventoryAnalysis) error {
	// Registered paths are counted as status counts them, the automatic
	// registrations apart.
	paths := plural(build.PathCount-build.AutomaticPathCount, "registered path")
	if build.AutomaticPathCount > 0 {
		paths += " and " + plural(build.AutomaticPathCount, "automatic registration")
	}
	_, err := fmt.Fprintf(writer, "Analyzed %s into %s of %s from %s in %.1f s\n",
		plural(build.FileCount, "object"), paths, printable(storage), build.InventoryID, build.ElapsedSeconds)
	if err != nil {
		return err
	}

	size := "Bytes: " + formatBytes(build.SizeBytes)
	if build.UnsizedFiles > 0 {
		size += ", " + FormatCount(build.UnsizedFiles) + " without a length"
	}
	if _, err := fmt.Fprintln(writer, size); err != nil {
		return err
	}
	if build.Coverage == apiv1.CoverageTruncated {
		if _, err := fmt.Fprintln(writer, "Coverage: truncated"); err != nil {
			return err
		}
	}
	if build.CappedPathCount > 0 {
		if _, err := fmt.Fprintf(writer, "Extension lists cut short: %s\n", plural(build.CappedPathCount, "path")); err != nil {
			return err
		}
	}
	patterns := build.Patterns
	line := fmt.Sprintf("Patterns: %s from a whole sample, %s from a full read, %s estimated from samples of up to %s names plus the largest files",
		plural(patterns.WholeSamplePathCount, "path"), FormatCount(patterns.FullReadPathCount), FormatCount(patterns.EstimatedPathCount), FormatCount(patterns.SampleLimit))
	if patterns.NoKnownPatternsPathCount > 0 {
		line += fmt.Sprintf("; %s had no known patterns yet, which the next analysis with --pattern-counts known counts", FormatCount(patterns.NoKnownPatternsPathCount))
	}
	if build.ReadCount == 2 {
		line += "; the inventory was read twice"
	}
	if _, err := fmt.Fprintln(writer, line); err != nil {
		return err
	}
	// An analysis that found, kept and left out no folder says nothing of them.
	if automatic := build.Automatic; automatic != nil && (automatic.RegisteredCount+automatic.RemovedCount+automatic.KeptCount+automatic.InvalidNameCount > 0 || automatic.Truncated) {
		var rules []string
		if automatic.RegisterMinObjects != nil {
			rules = append(rules, "of at least "+plural(*automatic.RegisterMinObjects, "object"))
		}
		if automatic.RegisterParents {
			rules = append(rules, "above registered paths")
		}
		// An analysis that changed nothing says only what it kept.
		counts := FormatCount(automatic.KeptCount) + " kept"
		if automatic.RegisteredCount > 0 || automatic.RemovedCount > 0 {
			counts = fmt.Sprintf("%s registered, %s unregistered, %s", FormatCount(automatic.RegisteredCount), FormatCount(automatic.RemovedCount), counts)
		}
		line := fmt.Sprintf("Folders %s: %s", strings.Join(rules, " or "), counts)
		if automatic.InvalidNameCount > 0 {
			line += ", " + FormatCount(automatic.InvalidNameCount) + " with names no path can take, left unregistered"
		}
		if automatic.Truncated {
			line += "; the inventory is truncated, so none was registered or unregistered by its objects"
		}
		if _, err := fmt.Fprintln(writer, line); err != nil {
			return err
		}
		if err := writeFolders(writer, "registered", automatic.RegisteredPaths, automatic.RegisteredCount); err != nil {
			return err
		}
		return writeFolders(writer, "unregistered", automatic.RemovedPaths, automatic.RemovedCount)
	}
	return nil
}

// listedFolders is the most folders inventory analyze names of those it
// registered, and of those it unregistered.
const listedFolders = 10

// writeFolders writes a line for each of the first listedFolders of paths,
// which are the first of count folders that did, and one for the number left.
func writeFolders(writer io.Writer, did string, paths []string, count int64) error {
	shown := paths[:min(len(paths), listedFolders)]
	for _, path := range shown {
		if _, err := fmt.Fprintf(writer, "  %-12s  %s\n", did, printable(path)); err != nil {
			return err
		}
	}
	if more := count - int64(len(shown)); more > 0 {
		if _, err := fmt.Fprintf(writer, "  %-12s  and %s more\n", did, FormatCount(more)); err != nil {
			return err
		}
	}
	return nil
}

// registrationLimitSteps are the steps of a refusal at the limit of
// automatic registrations: the command again with the flags given and, as its
// limit, the registrations the analysis would leave; and, with the rule by
// object count on, the flag that has it register fewer folders, whose value no
// answer gives. --pattern-counts, where given, ends the command.
func registrationLimitSteps(h host, storage string, details failureDetails, noParents, noMinObjects bool, minObjects, patternCounts string) []step {
	var given []string
	if noParents {
		given = append(given, "--no-register-parents")
	}
	var counts []string
	if patternCounts != "" {
		counts = []string{"--pattern-counts", patternCounts}
	}
	switch {
	case minObjects != "":
		given = append(given, "--register-min-objects", minObjects)
	case noMinObjects:
		given = append(given, "--no-register-min-objects")
	}
	needed := strconv.FormatInt(details.count("automatic_path_count"), 10)
	steps := []step{{"to allow that many", h.commandLine(programName+" inventory analyze", slices.Concat([]string{storage}, given, []string{"--register-limit", needed}, counts)...)}}
	if !details.isNull("register_min_objects") {
		steps = append(steps, step{"to register fewer folders", "give --register-min-objects more than " + strconv.FormatInt(details.count("register_min_objects"), 10)})
	}
	return steps
}
