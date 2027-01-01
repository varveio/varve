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
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/quantity"
)

// Exit statuses (cli.yaml, *Errors*, *Exit codes*).
const (
	exitDone        = 0
	exitFailure     = 1
	exitUsage       = 2
	exitInterrupted = 130
)

// errReported ends a command whose failure it has already written.
var errReported = errors.New("failure reported")

// usageError is a mistake of the command line itself, found before any
// request was sent: exit 2, with a step that points at the help of the
// command typed. help is that command's path after varve, or empty for
// the command the mistake was found in; root names the root's help.
// field, when set, is the JSON error's details.field, which only a
// member given twice in the FILE of register -f carries; it may be empty.
// steps come before the one that names the help.
type usageError struct {
	sentence string
	help     string
	root     bool
	field    *string
	steps    []step
}

func (e *usageError) Error() string {
	return e.sentence
}

// mistake is a usageError whose step names the command it was found in.
func mistake(sentence string) error {
	return &usageError{sentence: sentence}
}

// mistakef is mistake with a format.
func mistakef(format string, args ...any) error {
	return mistake(fmt.Sprintf(format, args...))
}

// formTakes says what a flag's form takes, with values it reads
// (api/v1/spec/quantities.md).
var formTakes = map[string]string{
	formSize:     quantity.SizeTakes,
	formDuration: quantity.DurationTakes + "; at least 1s",
	formTime:     quantity.TimeTakes + "; 90d alone is now-90d",
}

// quantityMistake is the mistake of a value of --NAME that is no SIZE,
// DURATION or TIME: the sentence of a value of the wrong form and, as a step,
// what the form takes, or why a value of the form is none.
func quantityMistake(name, form, value string) error {
	var err error
	switch form {
	case formSize:
		_, _, err = quantity.ParseSize(value)
	case formDuration, formTime:
		if _, err = quantity.ParseDuration(value); err != nil && form == formTime {
			if _, ok := errors.AsType[quantity.RangeError](err); !ok {
				_, err = quantity.ParseTime(time.Time{}, value)
			}
		}
	}
	takes := formTakes[form]
	if reason, ok := errors.AsType[quantity.RangeError](err); ok {
		takes = reason.Error()
	}

	return &usageError{
		sentence: fmt.Sprintf("--%s needs %s, got %q", name, form, displayWord(value)),
		steps:    []step{{form, takes}},
	}
}

// failureText is a failure as a person reads it: the sentence after
// "error: " and the steps under it.
type failureText struct {
	sentence string
	steps    []step

	// Serve errors can carry already escaped lines from errors.Join.
	printableSentence bool
}

// step is one line under an error, a warning or a note: two spaces, its
// label, ": " and its text. A text that is a command is made by
// commandLine, so a shell reads each word of it as one word.
type step struct {
	label string
	text  string
}

// madeFailure is a failure the command line found in what the record
// holds, such as a target that names nothing: exit 1, printed with its own
// sentence, and in JSON as the error object it carries.
type madeFailure struct {
	err  *apierr.Error
	text failureText
}

func (f *madeFailure) Error() string {
	return f.err.Error()
}

func (f *madeFailure) Unwrap() error {
	return f.err
}

// explained is failure, which an operation answered, printed with text in
// place of the table's: for a command whose sentence or steps need what was
// typed to it, such as storage add's step for STORAGE_CONFLICT. In JSON it
// is the failure as the operation answered it.
func explained(failure *apierr.Error, text failureText) error {
	return &madeFailure{err: failure, text: text}
}

// newFailure makes a madeFailure whose message is its sentence.
func newFailure(code apierr.Code, details map[string]any, sentence string, steps ...step) error {
	if details == nil {
		details = map[string]any{}
	}

	return &madeFailure{
		err:  apierr.New(code, sentence, details),
		text: failureText{sentence: sentence, steps: steps},
	}
}

// writeMessage writes an error, a warning or a note with its steps on
// writer: "error: " and the sentence, then each step indented by two
// spaces. Text from the record is escaped here, in the sentence and in
// each step; a command that commandLine quoted is escaped already and is
// left as it is. A withheld step is left out.
func writeMessage(writer io.Writer, kind, sentence string, steps []step) {
	writeMessageText(writer, kind, failureText{sentence: sentence, steps: steps})
}

func writeMessageText(writer io.Writer, kind string, text failureText) {
	text = withoutStoreToken(text)
	if !text.printableSentence {
		text.sentence = printable(text.sentence)
	}
	var out strings.Builder
	// One empty line sets the first note or warning apart from rows
	// printed above it on the same terminal (rowsPrinted).
	if terminal, ok := writer.(colorTerminal); ok && kind != "error" && terminal.app.screen.printed.Swap(false) {
		out.WriteString("\n")
	}
	out.WriteString(colorKind(writer, kind) + ": " + text.sentence + "\n")
	for _, s := range text.steps {
		out.WriteString("  ")
		if s.label != "" {
			out.WriteString(printable(s.label) + ": ")
		}
		out.WriteString(printable(s.text) + "\n")
	}

	_, _ = io.WriteString(writer, out.String())
}

// storeTokenVariable is the variable a Vercel Blob store's token is read from
// unless --vercel-token-env names another.
const storeTokenVariable = "BLOB_READ_WRITE_TOKEN"

// storeTokenStep says where a token that was typed elsewhere belongs.
var storeTokenStep = step{"to give a Vercel Blob store's token", "set " + storeTokenVariable + " in the environment"}

// withoutStoreToken is text with the token of a Vercel Blob store masked in its
// sentence, without the steps that would repeat one or are withheld, and with a
// step first that says where a token belongs when the sentence had one.
func withoutStoreToken(text failureText) failureText {
	sentence := redactStoreToken(text.sentence)
	steps := slices.DeleteFunc(slices.Clone(text.steps), func(s step) bool {
		return s.text == withheld || redactStoreToken(s.label+s.text) != s.label+s.text
	})
	if sentence != text.sentence {
		steps = slices.Insert(steps, 0, storeTokenStep)
	}
	text.sentence, text.steps = sentence, steps

	return text
}

// maskStrings is value, decoded JSON, with each string in it as mask prints it.
func maskStrings(value any, mask func(string) string) any {
	switch value := value.(type) {
	case string:
		return mask(value)
	case map[string]any:
		masked := make(map[string]any, len(value))
		for key, member := range value {
			masked[key] = maskStrings(member, mask)
		}
		return masked
	case []any:
		masked := make([]any, len(value))
		for i, item := range value {
			masked[i] = maskStrings(item, mask)
		}
		return masked
	default:
		return value
	}
}

// wordMask replaces word in a text, in quotes with its escapes or not, by shown.
func wordMask(word, shown string) func(string) string {
	return strings.NewReplacer(strconv.Quote(word), strconv.Quote(shown), word, shown).Replace
}

// hidingTyped is a failure's text and details with each word typed to command, an
// operand, a flag's value or a side of its =, as displayOperand prints it: a command
// that refuses what was typed need not mask it itself. Of a word NAME:SECRET@ the
// operation that failed may repeat what follows NAME: alone, which is hidden where it
// stands in quotes, since unquoted it may be a word of the sentence, unless it was
// typed as a word of its own too.
func hidingTyped(command *cobra.Command, text failureText, details map[string]any) (failureText, map[string]any) {
	if command == nil {
		return text, details
	}

	words := slices.Clone(command.Flags().Args())
	if command.Name() == "search" {
		words = nil // the terms of a query
	}
	command.Flags().Visit(func(flag *pflag.Flag) {
		if flag.Name == "endpoint" || flag.Name == "query" {
			return // redactedEndpoint says how the first prints; the second prints as typed
		}
		words = append(words, flagValues(flag)...)
	})
	text = withoutStoreToken(text)
	for _, word := range words {
		key, value, _ := strings.Cut(word, "=")
		parts, inside := []string{key, value}, strings.ContainsAny(key, ":/")
		if inside {
			parts = []string{word, key} // the = is no separator, as in displayValue
		}
		for _, part := range parts {
			shown := displayOperand(part)
			if inside && shown == part {
				shown = displayPart(word, part)
			}
			if shown == part {
				continue
			}
			hide := []string{strconv.Quote(part), strconv.Quote(shown), part, shown}
			if _, rest, _ := strings.Cut(part, ":"); strings.Contains(rest, "@") && !slices.Contains(words, rest) {
				hide = append(hide, strconv.Quote(rest), strconv.Quote(shown))
			}
			mask := strings.NewReplacer(hide...).Replace
			text.sentence = mask(text.sentence)
			details, _ = maskStrings(details, mask).(map[string]any)
		}
	}

	return text, details
}

// warn writes a warning on standard error unless the format is json or
// tsv.
func (a *app) warn(command *cobra.Command, sentence string, steps ...step) {
	if a.format == formatJSON || a.format == formatTSV {
		return
	}
	a.writeDiagnostic(command.ErrOrStderr(), "warning", false, "", failureText{sentence: sentence, steps: a.connected(command, steps)}, nil, nil)
}

// note writes a note on standard error unless the format is json or tsv.
func (a *app) note(command *cobra.Command, sentence string, steps ...step) {
	if a.format == formatJSON || a.format == formatTSV {
		return
	}
	steps = a.connected(command, steps)
	writeMessage(command.ErrOrStderr(), "note", sentence, steps)
}

// writeErrorJSON writes the contract's error object on writer.
func writeErrorJSON(writer io.Writer, code apierr.Code, message string, details map[string]any, requestID *string) {
	details, _ = maskStrings(details, redactStoreToken).(map[string]any)
	if details == nil {
		details = map[string]any{}
	}
	body, err := json.MarshalIndent(apiv1.Error{Error: apiv1.ErrorBody{
		Code:      apiv1.ErrorCode(code),
		Message:   redactStoreToken(message),
		Details:   details,
		RequestID: requestID,
	}}, "", "  ")
	if err != nil {
		body = []byte(`{"error": {"code": "INTERNAL", "message": "the error could not be written", "details": {}, "request_id": null}}`)
	}

	_, _ = fmt.Fprintf(writer, "%s\n", body)
}

// reportUsage writes a mistake of the command line: in JSON as the error
// object with INVALID_REQUEST, its details holding field when it is set,
// otherwise as the sentence, steps and the step that names the command's
// help.
func (a *app) reportUsage(stderr io.Writer, asJSON bool, help, sentence string, field *string, steps ...step) {
	if asJSON {
		var details map[string]any
		if field != nil {
			details = map[string]any{"field": *field}
		}
		a.writeDiagnostic(stderr, "error", true, apierr.CodeInvalidRequest, failureText{sentence: sentence}, details, nil)
		return
	}

	see := programName + " --help"
	if help != "" {
		see = programName + " " + help + " --help"
	}
	a.writeDiagnostic(stderr, "error", false, apierr.CodeInvalidRequest, failureText{sentence: sentence, steps: append(slices.Clone(steps), step{"see", see})}, nil, nil)
}

// temporaryFolder is a failure in the temporary folder the process was
// given, not in the record's home, which VARVE_HOME cannot fix.
type temporaryFolder interface {
	TemporaryFolder() bool
}

// report writes a failed command's error on standard error and returns
// errReported, or the error itself when it is a mistake of the command
// line, which Run writes, or errReported, which a command returns after
// printing an answer that reports what was not done (exit 1). A failure whose operation answered prints its
// sentence and steps by the table of errors (describe); one the command
// line made prints its own. Either has one step more when the target was
// typed as a bare word that is a storage's slug or ID (colonSteps).
func (s *session) report(ctx context.Context, err error) error {
	var usage *usageError
	if errors.As(err, &usage) || errors.Is(err, errReported) {
		return err
	}
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return err
	}

	stderr := s.command.ErrOrStderr()
	var made *madeFailure
	var failure *apierr.Error
	var timedOut bool
	homePermission := s.client == nil && s.endpoint == "" && accessRefused(err)
	switch {
	case errors.As(err, &made):
		failure = made.err
	case errors.As(err, &failure):
	case homePermission:
		// Home resolution can fail while inspecting the folder before SQLite opens.
		failure = apierr.Wrap(apierr.CodeUnavailable, err.Error(), nil, err)
	case errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil:
		// The command's own time limit ended the call: the caller gave
		// up, which the server answers as CANCELED when it sees it.
		failure = apierr.Wrap(apierr.CodeCanceled, "the request was canceled", nil, err)
		timedOut = s.limit > 0
	default:
		failure = apierr.Wrap(apierr.CodeInternal, unansweredSentence(err), nil, err)
	}

	details := failure.Details()
	if s.app.format == formatJSON {
		text, details := hidingTyped(s.command, failureText{sentence: failure.Message()}, details)
		s.app.writeDiagnostic(stderr, "error", true, failure.Code(), text, details, failure.RequestID())
		return errReported
	}

	text := failureText{}
	switch {
	case made != nil:
		text = made.text
	case timedOut:
		text = s.timeLimitText()
	default:
		text = s.describeWithDetails(ctx, failure, failureDetails(details))
		var temporary temporaryFolder
		recordFolder := homePermission && !(errors.As(err, &temporary) && temporary.TemporaryFolder())
		if recordFolder && failure.Code() == apierr.CodeUnavailable {
			text.steps = append(text.steps, step{"to use another record folder", "set VARVE_HOME to a writable directory"})
		}
	}
	text.steps = append(slices.Clone(text.steps), s.colonSteps(ctx)...)
	text.steps = s.app.connected(s.command, text.steps)
	text, details = hidingTyped(s.command, text, details)
	s.app.writeDiagnostic(stderr, "error", false, failure.Code(), text, details, failure.RequestID())

	return errReported
}

// unansweredSentence is the sentence of err, a failure that no operation
// answered. When the server's answer did not decode as the operation's
// answer, every one of which is a JSON object, it says so in JSON's terms:
// the decoder's own text names the client's Go types, which an error the
// CLI prints never shows. Any other error keeps its own text.
func unansweredSentence(err error) string {
	var typeErr *json.UnmarshalTypeError
	var syntaxErr *json.SyntaxError
	switch {
	case errors.As(err, &typeErr) && typeErr.Field != "":
		return fmt.Sprintf("the server's answer has a JSON %s at %s, which is not what the operation answers there", typeErr.Value, typeErr.Field)
	case errors.As(err, &typeErr):
		// The decoder names no member both for the answer itself and for a
		// value that a type reads by its own rule, such as a time.
		return fmt.Sprintf("the server's answer has a JSON %s where the operation answers something else", typeErr.Value)
	case errors.As(err, &syntaxErr):
		return "the server's answer is not JSON"
	}

	return err.Error()
}

// timeLimitText is CANCELED for a call that the command's own time limit
// ended (api/v1/spec/cli/errors-inventories.md, *The time limit
// sentence*): what stopped and when.
func (s *session) timeLimitText() failureText {
	return failureText{sentence: fmt.Sprintf("%s stopped at its time limit of %s", s.command.CommandPath(), s.limit)}
}

// writeDiagnostic writes the failure in the requested output format.
func (a *app) writeDiagnostic(stderr io.Writer, kind string, asJSON bool, code apierr.Code, text failureText, details map[string]any, requestID *string) {
	if asJSON {
		writeErrorJSON(stderr, code, text.sentence, details, requestID)
		return
	}

	writeMessageText(stderr, kind, text)
}
