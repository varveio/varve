// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// globals are the values of the flags every command shares (cli.yaml,
// `global_flags`). They are flags of the root, so they may stand before
// the command's name or after it; a command that does not take one
// refuses it (checkGlobals).
type globals struct {
	verbose        bool
	noColor        bool
	endpoint       string
	tokenFile      string
	allowHTTPHosts []string
	output         string
	noHeader       bool
	noTruncate     bool
}

// The sets of commands a global flag is taken by (cli.yaml, `sets`), kept
// on each command as an annotation.
const (
	setsAnnotation = "varve-sets"
	setOperation   = "operation"
	setUI          = "ui"
)

// Annotations kept on a flag: the word its value is read as, and the
// words of its one_of.
const (
	formAnnotation  = "varve-form"
	oneOfAnnotation = "varve-one-of"
)

func (g *globals) add(root *cobra.Command) {
	flags := root.PersistentFlags()
	flags.BoolVarP(&g.verbose, "verbose", "v", false, "Trace each target and each request to the Varve API on standard error, in every format. Provider requests are outside this trace")
	flags.BoolVar(&g.noColor, "no-color", false, "Never use color")
	flags.Var(&emptySticks{value: &g.endpoint}, "endpoint", "Use the server at URL instead of the record on this machine")
	flags.Var(&emptySticks{value: &g.tokenFile}, "token-file", "Read the server's token from FILE")
	flags.StringArrayVar(&g.allowHTTPHosts, "allow-http-host", nil, "Let a plain http:// endpoint name HOST, which is not loopback")
	flags.StringVarP(&g.output, "output", "o", "", "How to print the result: FORMATS")
	flags.BoolVar(&g.noHeader, "no-header", false, "Leave out the header row")
	flags.BoolVar(&g.noTruncate, "no-truncate", false, "Never cut a long path to fit the terminal")

	setForm(flags.Lookup("endpoint"), "URL")
	setForm(flags.Lookup("token-file"), "FILE")
	setForm(flags.Lookup("allow-http-host"), "HOST")
	setForm(flags.Lookup("output"), "FORMAT")
}

// emptySticks is the value of --endpoint and --token-file: once an
// occurrence is empty the value stays empty, so a later occurrence does
// not hide it from checkForms, which refuses it.
type emptySticks struct {
	value *string
	empty bool
}

func (s *emptySticks) String() string {
	return *s.value
}

func (s *emptySticks) Set(text string) error {
	s.empty = s.empty || text == ""
	if s.empty {
		text = ""
	}
	*s.value = text

	return nil
}

func (s *emptySticks) Type() string {
	return "string"
}

// takes reports whether command takes the global flag name.
func takesGlobal(command *cobra.Command, name string) bool {
	sets := strings.Fields(command.Annotations[setsAnnotation])
	switch name {
	case "endpoint", "token-file", "allow-http-host":
		return slices.Contains(sets, setOperation) || slices.Contains(sets, setUI)
	case "output":
		return len(commandFormats(command)) > 0
	case "no-header":
		return slices.Contains(commandFormats(command), formatTSV)
	case "no-truncate":
		return slices.Contains(commandFormats(command), formatWide)
	default:
		return true
	}
}

// takenGlobal reports whether flag is not a global flag or is one command
// takes. Cobra records the flags it parses in the command's merged set,
// which holds the root's persistent flags themselves.
func takenGlobal(command *cobra.Command, flag *pflag.Flag) bool {
	return command.Root().PersistentFlags().Lookup(flag.Name) != flag || takesGlobal(command, flag.Name)
}

// checkGlobals refuses a global flag the command does not take, as a flag
// it does not know. It visits the command's merged set, where Cobra
// records the flags it parses, not the root's persistent set.
func checkGlobals(command *cobra.Command) error {
	var refused error
	command.Flags().Visit(func(flag *pflag.Flag) {
		if refused == nil && !takenGlobal(command, flag) {
			refused = mistake("unknown flag --" + flag.Name)
		}
	})

	return refused
}

// hideUntakenGlobals hides each global flag the command a completion
// request completes does not take, so the request does not offer it.
// words are the request's operands: the command line, ending in the word
// being completed. Before a command's name, every global is offered.
func hideUntakenGlobals(root *cobra.Command, words []string) {
	if len(words) == 0 {
		return
	}
	command, _, err := root.Find(words[:len(words)-1])
	if err != nil || command == root {
		return
	}

	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if !takesGlobal(command, flag.Name) {
			flag.Hidden = true
		}
	})
}

// operationCommand marks command as one that calls an operation, so it
// takes --endpoint, --token-file and --allow-http-host.
func operationCommand(command *cobra.Command) {
	addSet(command, setOperation)
}

func addSet(command *cobra.Command, set string) {
	if command.Annotations == nil {
		command.Annotations = map[string]string{}
	}
	command.Annotations[setsAnnotation] = strings.TrimSpace(command.Annotations[setsAnnotation] + " " + set)
}

// setForm records the word a flag's value is read as, for its mistakes.
func setForm(flag *pflag.Flag, form string) {
	if flag.Annotations == nil {
		flag.Annotations = map[string][]string{}
	}
	flag.Annotations[formAnnotation] = []string{form}
}

// environment is how the command line reads a variable. It is os.Getenv
// outside tests.
type environment func(string) string

func (e environment) get(name string) string {
	if e == nil {
		return os.Getenv(name)
	}

	return e(name)
}

// endpointValue is --endpoint, or VARVE_ENDPOINT when it is not given.
func (a *app) endpointValue(command *cobra.Command) string {
	if command.Flags().Changed("endpoint") {
		return a.flags.endpoint
	}

	return a.env.get("VARVE_ENDPOINT")
}

// verbose reports whether --verbose lines are printed on standard error.
func (a *app) verbose() bool {
	return a.flags.verbose
}
