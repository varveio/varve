// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package cli implements the Varve command line over the v1 contract
// (api/v1/cli.yaml). Each command calls its one operation through the
// generated client, in this process or at an endpoint.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/extid"
	"github.com/varveio/varve/internal/observation"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/ui"
)

const programName = "varve"

// Connect opens the client a command calls and returns the function that
// releases what the client holds. It calls note with a sentence the
// command writes as a note, such as one saying it upgraded the record. A
// command connects when it runs, so help and mistakes of the command line
// open nothing.
type Connect func(ctx context.Context, note func(sentence string)) (*apiv1.ClientWithResponses, func() error, error)

// Runners connects foreground commands to the executable's process lifecycle.
type Runners struct {
	Serve func(context.Context, ServeOptions) error
	UI    func(context.Context, io.Writer, ui.Options, bool) error
	Swath func([]string, io.Writer, io.Writer)

	// OpenBucket opens the live observer of a Bucket this command reads itself.
	// The caller closes an observer that is an io.Closer. Without it such a
	// command fails.
	OpenBucket OpenBucket

	// CheckBucket checks a Bucket this command reads itself. Without it such
	// a check fails.
	CheckBucket CheckBucket

	// ArmPatch arms a live observer to write a client refresh patch into dir.
	// When nil, client path refreshes publish observations alone.
	ArmPatch ArmPatch

	// ImportReport converts a provider report on the client via swath.Import.
	// When nil, swath.Import is called directly.
	ImportReport func(context.Context, swath.ImportOptions) (swath.ImportResult, error)
}

// OpenBucket opens the live observer of the Bucket id that binding names. Its
// observations name version.
type OpenBucket func(ctx context.Context, id extid.StorageID, binding storage.BucketRefreshBinding, version string) (observation.MultiSource, error)

// CheckBucket says whether bucket can be read with this process's credentials.
type CheckBucket func(ctx context.Context, bucket storage.BucketRecord) (storage.BucketCheck, error)

// ArmPatch arms observer to write its next walk of path as a refresh patch
// against base into dir.
type ArmPatch func(observer observation.MultiSource, path string, base []byte, baseListsFolder bool, mode storage.CaptureMode, dir string) (written func() ([]byte, error), err error)

// app is what every command of one run shares: the machine it runs on, how
// to open the record, the global flags and the root's --version, and the
// format the command chose.
type app struct {
	host

	read, write Connect
	flags       globals
	version     bool
	format      outputFormat
	screen      screen

	// notedEndpoints are the http endpoints noteCredentialedUse has
	// already written its note for in this run of varve.
	notedEndpoints map[string]bool
	// sentToken is whether connectEndpoint gave this run's client a
	// bearer token, so a 401 says that token was refused.
	sentToken bool

	// readTokenFile is whether the file --token-file names was read.
	readTokenFile bool
	// loopback is whether the endpoint is plain http at a loopback address.
	loopback bool
	// userAgent is the User-Agent of every request to an endpoint.
	userAgent string

	openBucket   OpenBucket
	checkBucket  CheckBucket
	armPatch     ArmPatch
	importReport func(context.Context, swath.ImportOptions) (swath.ImportResult, error)

	// machineVariable is parseMachineVariable, read once a run.
	machineVariable func() (string, error)
}

// hostContextKey carries the host of a root command on its context so Run
// uses the same host when reporting early errors, help, or data words.
type hostContextKey struct{}

// hostOf returns the host attached to root by newRoot, or thisHost when none
// was attached.
func hostOf(root *cobra.Command) host {
	if root != nil && root.Context() != nil {
		if h, ok := root.Context().Value(hostContextKey{}).(host); ok {
			return h
		}
	}
	return thisHost()
}

// Options configures the host dependencies of a root command returned by
// NewWith. Zero fields keep the defaults of this machine.
type Options struct {
	MountLocator storage.MountLocator
}

// New returns the root command. A command that only reads connects with
// read, one that writes with write, so a read never creates a record that
// does not exist.
func New(read, write Connect, stdout, stderr io.Writer, build BuildInfo, runners Runners) *cobra.Command {
	return NewWith(read, write, stdout, stderr, build, runners, Options{})
}

// NewWith is New with construction-time host options.
func NewWith(read, write Connect, stdout, stderr io.Writer, build BuildInfo, runners Runners, options Options) *cobra.Command {
	h := thisHost()
	h.locateMount = options.MountLocator
	return newRoot(h, read, write, stdout, stderr, build, runners)
}

// newRoot is New on the machine h.
func newRoot(h host, read, write Connect, stdout, stderr io.Writer, build BuildInfo, runners Runners) *cobra.Command {
	shown := shownVersion(h, build)
	a := &app{host: h, read: read, write: write, format: formatTable, screen: h.readScreen(stdout, stderr), userAgent: userAgent(shown), openBucket: runners.OpenBucket, checkBucket: runners.CheckBucket, armPatch: runners.ArmPatch, importReport: runners.ImportReport}
	version := versionLines(shown)

	root := &cobra.Command{
		Use:           programName,
		Short:         "The Varve command line over the v1 contract",
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          unknownCommandArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if a.version {
				_, err := io.WriteString(command.OutOrStdout(), version)
				return err
			}

			return command.Help()
		},
		PersistentPreRunE: func(command *cobra.Command, args []string) error {
			if command.Name() == cobra.ShellCompRequestCmd {
				hideUntakenGlobals(command.Root(), args)
			}

			return a.prepare(command)
		},
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	if _, ok := terminalWidth(stderr); ok {
		root.SetErr(colorTerminal{Writer: stderr, app: a})
	}
	root.SetContext(context.WithValue(context.Background(), hostContextKey{}, h))
	root.SetFlagErrorFunc(flagMistake)
	root.CompletionOptions.DisableDefaultCmd = true
	a.flags.add(root)
	installHelp(h, root)

	// --version is the root's own switch, not Cobra's, which prints
	// before the pre-run, so prepare refuses a global flag given with it.
	root.Flags().BoolVar(&a.version, "version", false, "version for varve")
	root.AddCommand(a.newLs(), a.newPaths(), a.newShow(), a.newFind(), a.newSearch(), a.newDu(), a.newSummary(), a.newRegister(), a.newEdit(), a.newTag(), a.newUntag(), a.newUnregister(), a.newRelink(), a.newRefresh())
	root.AddCommand(a.newStatus(), a.newVersionCommand(build), newCompletionCommand())
	root.AddCommand(a.newServeCommand(runners.Serve), a.newUICommand(runners.UI), newSwathCommand(runners.Swath))
	root.AddCommand(a.thingCommands()...)

	return root
}

// prepare runs before every command: it refuses a global flag the command
// does not take, checks the form of each flag's value, and chooses the
// format.
func (a *app) prepare(command *cobra.Command) error {
	a.machineVariable = sync.OnceValues(a.parseMachineVariable)
	if err := checkGlobals(command); err != nil {
		return err
	}
	if err := checkForms(a.now, command); err != nil {
		return err
	}

	return a.selectFormat(command)
}

// Run executes root with args and returns the process's exit status
// (cli.yaml, *Exit codes*): 0 when done, 1 when the command failed, 2 for a
// mistake of the command line, and 130 when it was interrupted, except a
// server, whose interrupt is its normal end (servesUntilInterrupted).
func Run(ctx context.Context, root *cobra.Command, args []string) int {
	savedCtx := root.Context()
	h := hostOf(root)
	defer root.SetContext(savedCtx)

	if reportDataWord(h, root, args) {
		return exitUsage
	}

	root.SetArgs(args)

	// Cobra handles help before validating operands and before the
	// pre-run. Check the remaining words of a command group, and refuse a
	// global flag the command does not take, before its help page prints.
	showHelp := root.HelpFunc()
	var helpErr error
	root.SetHelpFunc(func(command *cobra.Command, args []string) {
		if command == root || command.HasSubCommands() {
			helpErr = unknownCommandArgs(command, command.Flags().Args())
			if helpErr != nil {
				return
			}
		}
		helpErr = checkGlobals(command)
		if helpErr != nil {
			return
		}
		helpErr = writeHelp(h, command)
	})
	command, err := root.ExecuteContextC(ctx)
	root.SetHelpFunc(showHelp)
	if err == nil {
		err = helpErr
	}

	if err == nil {
		return exitDone
	}
	if ctx.Err() != nil && !servesUntilInterrupted(command) {
		return exitInterrupted
	}
	if errors.Is(err, errReported) {
		return exitFailure
	}

	a := app{host: h}
	var usage *usageError
	var runnerUsage *UsageError
	var made *madeFailure
	switch {
	case errors.As(err, &usage):
		help := usage.help
		if help == "" && !usage.root && command != nil {
			help = commandName(command)
		}
		text, _ := hidingTyped(command, failureText{sentence: usage.sentence, steps: usage.steps}, nil)
		a.reportUsage(root.ErrOrStderr(), asksJSON(h.env, command, args), help, text.sentence, usage.field, text.steps...)
		return exitUsage
	case errors.As(err, &runnerUsage):
		text, _ := hidingTyped(command, failureText{sentence: runnerUsage.Error()}, nil)
		a.reportUsage(root.ErrOrStderr(), false, commandName(command), text.sentence, nil)
		return exitUsage
	case errors.As(err, &made):
		text, details := hidingTyped(command, made.text, made.err.Details())
		a.writeDiagnostic(root.ErrOrStderr(), "error", asksJSON(h.env, command, args), made.err.Code(), text, details, made.err.RequestID())
		return exitFailure
	default:
		a.writeDiagnostic(root.ErrOrStderr(), "error", false, apierr.CodeInternal, failureText{sentence: err.Error()}, nil, nil)
		return exitFailure
	}
}

// servesUntilInterrupted reports whether command is a server, serve or
// ui, which an interrupt ends as its normal end (cli.yaml, *Exit codes*):
// its exit is then what it returns, 0 when it shut down cleanly and 1
// when its shutdown failed, never 130.
func servesUntilInterrupted(command *cobra.Command) bool {
	if command == nil {
		return false
	}

	name := commandName(command)
	return name == "serve" || name == "ui"
}

// unknownCommandArgs refuses an operand of a command that only groups
// others: the word is not a command.
func unknownCommandArgs(command *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}

	return &usageError{sentence: fmt.Sprintf("unknown command %q", displayWord(args[0])), help: commandName(command)}
}

// flagMistake words a flag the parser refused as cli.yaml does. A global
// flag the command does not take is refused as unknown before its value
// is read. A value the parser refused is printed as displayOperand prints it,
// also where the parser's cause repeats it.
func flagMistake(command *cobra.Command, err error) error {
	if flag := valueFlag(err); flag != nil && !takenGlobal(command, flag) {
		return mistake("unknown flag --" + flag.Name)
	}

	text := err.Error()
	var invalid *pflag.InvalidValueError
	if errors.As(err, &invalid) {
		value := invalid.GetValue()
		text = strings.ReplaceAll(text, fmt.Sprintf("%q", value), fmt.Sprintf("%q", displayOperand(value)))
	}

	switch {
	case strings.HasPrefix(text, "unknown flag: "):
		return mistake("unknown flag " + shownFlag(strings.TrimPrefix(text, "unknown flag: ")))
	case strings.HasPrefix(text, "unknown shorthand flag: "):
		short, _, _ := strings.Cut(strings.TrimPrefix(text, "unknown shorthand flag: "), " in ")
		return mistake("unknown flag -" + strings.Trim(short, "'"))
	case strings.HasPrefix(text, "flag needs an argument: "):
		name := strings.TrimPrefix(text, "flag needs an argument: ")
		var flag *pflag.Flag
		if strings.HasPrefix(name, "--") {
			flag = command.Flags().Lookup(strings.TrimPrefix(name, "--"))
		} else {
			short, _, _ := strings.Cut(strings.Trim(name, "'"), "'")
			flag = command.Flags().ShorthandLookup(short)
		}
		if flag == nil {
			return mistake(text)
		}
		return mistakef("--%s needs %s", flag.Name, flagForm(flag))
	default:
		return mistake(text)
	}
}

// shownFlag is the name of a flag that does not exist, up to the first character
// that an address has and a name does not: one typed without the space before it
// may hold a secret.
func shownFlag(name string) string {
	if end := strings.IndexAny(name, ":/@?#"); end >= 0 {
		return name[:end] + "[redacted]"
	}
	return name
}

// valueFlag is the flag whose value err refuses: one given no value or a
// value of the wrong form.
func valueFlag(err error) *pflag.Flag {
	var required *pflag.ValueRequiredError
	if errors.As(err, &required) {
		return required.GetFlag()
	}

	var invalid *pflag.InvalidValueError
	if errors.As(err, &invalid) {
		return invalid.GetFlag()
	}

	return nil
}

// operands checks the count of a command's operands, named as its entry's
// `arguments` names them. A name ending in "..." may be repeated, and
// stands for one or more; optional ones follow the required ones.
func operands(required []string, optional int, repeatable bool) cobra.PositionalArgs {
	return func(command *cobra.Command, args []string) error {
		if len(args) < len(required) {
			return mistakef(programName+" %s needs %s", commandName(command), required[len(args)])
		}

		most := len(required) + optional
		if repeatable || len(args) <= most {
			return nil
		}
		if optional > 0 {
			return mistakef(programName+" %s takes at most %s, got %d", commandName(command), operandCount(most), len(args))
		}
		return mistakef(programName+" %s takes %s, got %d", commandName(command), operandCount(most), len(args))
	}
}

func operandCount(count int) string {
	if count == 1 {
		return "1 operand"
	}

	return fmt.Sprintf("%d operands", count)
}

// access is how a command opens the record.
type access int

const (
	// readRecord opens the record to read it: a missing home stays
	// missing.
	readRecord access = iota
	// writeRecord opens the record to write it, creating it when there is
	// none.
	writeRecord
)

// session is one connection a command works in: its client, and what it
// learned of the record, so that a failure can print a storage by slug.
type session struct {
	app      *app
	command  *cobra.Command
	client   *apiv1.ClientWithResponses
	endpoint string

	// limit is the command's own time limit, 0 for none (app.run).
	limit time.Duration

	storages map[string]apiv1.Storage
	machines map[string]apiv1.Machine
	record   *apiv1.Record
	// recordBody is getRecord's answer as the server sent it.
	recordBody []byte
	// machineBodies are getMachine's answers as the server sent them, by machine
	// ID.
	machineBodies   map[string][]byte
	target          *resolved
	link            accountLink
	storageProtocol string // selected by the storage write for error guidance

	// typedLocal is the path on this machine the target resolved last was
	// typed as, before the path map, empty when it was typed in another
	// form: a receipt says when nothing is there (noteNothingThere).
	typedLocal string

	// markAutomatic is --include-automatic of ls: an automatic registration
	// is marked REGISTERED (session.marked).
	markAutomatic bool

	// exact is --exact of a write: a Bucket path without its final slash
	// is taken as typed, and its receipt has no note of it (noteFolder).
	exact bool

	// keyHeld says that the read before a write (writeTarget) found the
	// object at the key: its receipt has no note of a folder (noteFolder).
	keyHeld bool

	// keyWords are the words of the Bucket keys typed without their final
	// slash that resolved, by the key's storage ID and path: a step that
	// names the key's folder retypes the word (folderStep).
	keyWords map[[2]string]string

	// folderAfter is the step naming the folder of a key a patch of
	// removals found nothing at, nil for none (removedFromFolder).
	folderAfter *step

	// typedWords are the words of the targets that resolved, each once:
	// a refusal after them names the storage a bare word could have
	// meant (colonSteps).
	typedWords []string

	// filesystems are the record's Filesystems once read
	// (recordFilesystems).
	filesystems *[]apiv1.Storage

	// ownMachine is the record's own machine as status learns it without a
	// second getRecord (recordMachine); nil where it was not learned so.
	ownMachine *apiv1.MachineID

	// named and namedErr are the answer of namedMachine once namedRead.
	named     *namedMachine
	namedErr  error
	namedRead bool
}

// run connects, calls do with a session under its own time limit, and
// reports do's failure while the client is still open, so the sentence can
// look up a slug. The time limit is the call's, never the client's; a
// limit of 0 is none, for a command that waits on storage for as long as
// its read or listing takes.
func (a *app) run(command *cobra.Command, mode access, limit time.Duration, do func(context.Context, *session) error) error {
	ctx, cancel := callContext(command.Context(), limit)
	defer cancel()

	s := &session{
		app:           a,
		command:       command,
		limit:         limit,
		endpoint:      a.endpointValue(command),
		storages:      map[string]apiv1.Storage{},
		machines:      map[string]apiv1.Machine{},
		machineBodies: map[string][]byte{},
	}

	client, release, err := a.connect(ctx, command, mode)
	if err != nil {
		return s.report(ctx, err)
	}
	s.client = client

	err = do(ctx, s)
	if err != nil {
		err = s.report(ctx, err)
	}

	return errors.Join(err, release())
}

// callContext is parent under limit, or under no limit when limit is 0.
func callContext(parent context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit == 0 {
		return context.WithCancel(parent)
	}

	return context.WithTimeout(parent, limit)
}

// connect opens the client: at the endpoint when one is given, otherwise
// the record on this machine.
func (a *app) connect(ctx context.Context, command *cobra.Command, mode access) (*apiv1.ClientWithResponses, func() error, error) {
	var (
		client  *apiv1.ClientWithResponses
		release func() error
		err     error
	)
	note := func(sentence string) { a.note(command, sentence) }
	switch {
	case a.endpointValue(command) != "":
		client, release, err = a.connectEndpoint(ctx, command)
	case mode == writeRecord:
		client, release, err = a.write(ctx, note)
	default:
		client, release, err = a.read(ctx, note)
	}
	if err != nil {
		return nil, nil, err
	}

	if a.verbose() {
		a.traceRequests(client, command.ErrOrStderr())
	}

	return client, release, nil
}

// unexpected is the failure of an answer that is neither a 2xx the command
// knows nor an error object.
func unexpected(status string) error {
	return apierr.New(apierr.CodeInternal, "unexpected answer from the server: "+status, nil)
}

// reportRunnerFailure writes the failure of a foreground runner such as
// ui, which has no operation.
func (a *app) reportRunnerFailure(command *cobra.Command, err error) error {
	var failure *apierr.Error
	if errors.As(err, &failure) {
		a.writeDiagnostic(command.ErrOrStderr(), "error", false, failure.Code(), failureText{sentence: failure.Message()}, nil, nil)
		return errReported
	}
	a.writeDiagnostic(command.ErrOrStderr(), "error", false, apierr.CodeInternal, failureText{sentence: err.Error()}, nil, nil)

	return errReported
}

// rules are the relations between a command's flags (its entry's
// `excludes`, `needs` and `needs_one_of`), checked before any request.
type rules struct {
	excludes   [][2]string
	because    map[[2]string]string
	needs      [][2]string
	needsOneOf []string
}

// check refuses flags given together that exclude each other, a flag
// without the one it needs, and no flag at all where one is needed.
func (r rules) check(command *cobra.Command) error {
	given := typedFlags(command.Flags())

	for _, pair := range r.excludes {
		if given(pair[0]) && given(pair[1]) {
			sentence := fmt.Sprintf("--%s and --%s cannot be used together", pair[0], pair[1])
			if reason := r.because[pair]; reason != "" {
				sentence += ": " + reason
			}
			return mistake(sentence)
		}
	}
	for _, pair := range r.needs {
		if given(pair[0]) && !given(pair[1]) {
			return mistakef("--%s needs --%s", pair[0], pair[1])
		}
	}
	if len(r.needsOneOf) > 0 && !slices.ContainsFunc(r.needsOneOf, given) {
		return mistakef(programName+" %s needs something to change", commandName(command))
	}

	return nil
}
