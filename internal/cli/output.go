// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/apiv1"
)

// outputFormat is a value of -o (api/v1/spec/cli/output-formats.md#formats).
type outputFormat string

const (
	formatTable outputFormat = "table"
	formatWide  outputFormat = "wide"
	formatTSV   outputFormat = "tsv"
	formatJSON  outputFormat = "json"
)

const (
	formatsAnnotation         = "varve-formats"
	singleRecordTSVAnnotation = "varve-single-record-tsv"
)

// Formats that commands take, in the order help lists them.
var (
	oneThingTSVFormats = []outputFormat{formatTable, formatTSV, formatJSON}
	oneThingFormats    = []outputFormat{formatTable, formatJSON}
	listFormats        = []outputFormat{formatTable, formatWide, formatTSV, formatJSON}
)

// setFormats records the formats command takes (its entry's `formats`).
func setFormats(command *cobra.Command, formats []outputFormat) {
	if command.Annotations == nil {
		command.Annotations = map[string]string{}
	}
	words := make([]string, len(formats))
	for i, format := range formats {
		words[i] = string(format)
	}
	command.Annotations[formatsAnnotation] = strings.Join(words, " ")
}

// setSingleRecordTSV admits TSV output and --no-header on one-record commands.
func setSingleRecordTSV(command *cobra.Command) {
	setFormats(command, oneThingTSVFormats)
	command.Annotations[singleRecordTSVAnnotation] = "true"
}

func commandFormats(command *cobra.Command) []outputFormat {
	var formats []outputFormat
	for _, word := range strings.Fields(command.Annotations[formatsAnnotation]) {
		formats = append(formats, outputFormat(word))
	}

	return formats
}

// selectFormat decides the command's format: -o when given, which must be
// one the command takes; otherwise VARVE_OUTPUT when the command takes it;
// otherwise table. It is kept on the app, which runs one command.
func (a *app) selectFormat(command *cobra.Command) error {
	formats := commandFormats(command)
	if command.Flags().Changed("output") {
		given := outputFormat(a.flags.output)
		if !slices.Contains(formats, given) {
			return mistake(programName + " " + commandName(command) + " has no -o " + displayOperand(a.flags.output))
		}
		a.format = given
		return nil
	}

	a.format = defaultOutputFormat(a.env, formats)
	return nil
}

func defaultOutputFormat(env func(string) string, formats []outputFormat) outputFormat {
	if fromEnvironment := outputFormat(env("VARVE_OUTPUT")); slices.Contains(formats, fromEnvironment) {
		return fromEnvironment
	}

	return formatTable
}

// asksJSON chooses the error format even when flag parsing stopped early.
// Before a command is known (command is the root or a group, which take no
// format), VARVE_OUTPUT is read as it is given
// (api/v1/spec/cli/errors.md).
func asksJSON(env func(string) string, command *cobra.Command, args []string) bool {
	if command != nil {
		if flag := command.Flags().Lookup("output"); flag != nil && flag.Changed {
			return flag.Value.String() == string(formatJSON)
		}
	}

	if output, given := findOutputFlag(args); given {
		return output == formatJSON
	}

	if command == nil {
		return false
	}

	formats := commandFormats(command)
	if command.HasSubCommands() && len(formats) == 0 {
		formats = []outputFormat{formatJSON}
	}

	return defaultOutputFormat(env, formats) == formatJSON
}

// findOutputFlag recovers an explicit format from arguments Cobra may
// not have reached. Like flag parsing, it stops at --.
func findOutputFlag(args []string) (outputFormat, bool) {
	var output outputFormat
	var given bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "-o" || arg == "--output":
			if i+1 < len(args) {
				i++
				output, given = outputFormat(args[i]), true
			}
		case strings.HasPrefix(arg, "--output="):
			output, given = outputFormat(strings.TrimPrefix(arg, "--output=")), true
		case strings.HasPrefix(arg, "-o"):
			output, given = outputFormat(strings.TrimPrefix(arg[2:], "=")), true
		}
	}

	return output, given
}

// listOptions are the list flags as given, and the terminal the list is
// printed on: --no-truncate leaves a table its width.
func (a *app) listOptions() listOptions {
	options := listOptions{noHeader: a.flags.noHeader, rowsPrinted: a.screen.rowsPrinted}
	if a.screen.stderr != nil {
		options.counts = colorTerminal{Writer: a.screen.stderr, app: a}
	}
	if !a.flags.noTruncate {
		options.width = a.screen.width
	}

	return options
}

// commandName is the command's path after varve: "show", "storage add".
func commandName(command *cobra.Command) string {
	return strings.TrimPrefix(strings.TrimPrefix(command.CommandPath(), command.Root().Name()), " ")
}

// writeOneTSV writes a single record using the command's selected columns.
func writeOneTSV[T any](a *app, writer io.Writer, columns []column[T], item T) error {
	return writeTSV(writer, a.listOptions(), columns, []T{item})
}

// writePathTSV prints the registered-path projection when the operation
// returned a registration.
func (s *session) writePathTSV(ctx context.Context, writer io.Writer, path *apiv1.Path) error {
	if path == nil {
		return nil
	}

	return writeOneTSV(s.app, writer, s.registeredPathColumns(ctx, listFigures{}), rowOfPath(*path))
}
