// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/varveio/varve/internal/cli/clicontract"
)

// These tests hold the binary's command tree to api/v1/cli.yaml: its
// commands, flags, aliases and kept words, the command lines of its help
// examples, and the candidates of shell completion.

const contractFile = "../../api/v1/cli.yaml"

// cobraAdditions are the commands and flags Cobra adds that cli.yaml does
// not declare. Cobra's help command and its -h, --help switch are not
// here: the contract declares them as the command help and the global
// flag help.
var cobraAdditions = map[string]bool{
	// Completion requests: hidden, attached to the root only while one
	// runs, and called by its alias __completeNoDesc without descriptions.
	"command __complete": true,

	// The root's version switch; cli.yaml names it in version's
	// description and examples, not as a flag.
	"flag varve --version": true,
}

func loadContract(t *testing.T) *clicontract.Contract {
	t.Helper()

	spec, err := clicontract.Load(contractFile)
	if err != nil {
		t.Fatal(err)
	}

	return spec
}

// contractTree is the tree the binary builds, with what Cobra adds when
// it executes: the help command, each command's help switch and the
// root's --version, which Cobra adds only when the build has a version.
func contractTree(stdout io.Writer) *cobra.Command {
	root := New(nil, nil, stdout, io.Discard, BuildInfo{Version: developmentVersion}, Runners{})
	root.InitDefaultHelpCmd()
	root.InitDefaultVersionFlag()
	for _, command := range treeCommands(root) {
		command.InitDefaultHelpFlag()
	}

	return root
}

// treeCommands are root and every command below it, parents first.
func treeCommands(root *cobra.Command) []*cobra.Command {
	commands := []*cobra.Command{root}
	for _, child := range root.Commands() {
		commands = append(commands, treeCommands(child)...)
	}

	return commands
}

// hiddenInTree reports whether command or one of its parents is hidden.
func hiddenInTree(command *cobra.Command) bool {
	for ; command != nil; command = command.Parent() {
		if command.Hidden {
			return true
		}
	}

	return false
}

// checkMismatches fails on each mismatch found.
func checkMismatches(t *testing.T, found []string) {
	t.Helper()

	for _, mismatch := range found {
		t.Error(mismatch)
	}
}

// compareSets words each name in only one of binary and contract.
func compareSets(area, what string, binary, contract []string) []string {
	var found []string
	for _, name := range binary {
		if !slices.Contains(contract, name) {
			found = append(found, area+": "+what+name+" is in the binary, not in cli.yaml")
		}
	}
	for _, name := range contract {
		if !slices.Contains(binary, name) {
			found = append(found, area+": "+what+name+" is in cli.yaml, not in the binary")
		}
	}

	return found
}

func TestContractCommands(t *testing.T) {
	spec := loadContract(t)
	root := contractTree(io.Discard)

	var binaryVisible, binaryHidden []string
	for _, command := range treeCommands(root)[1:] {
		path := commandName(command)
		switch {
		case cobraAdditions["command "+path]:
			// Cobra's own; cli.yaml does not declare it.
		case command.Hidden:
			binaryHidden = append(binaryHidden, path)
		case !hiddenInTree(command):
			binaryVisible = append(binaryVisible, path)
		}
	}

	var contractVisible []string
	for _, c := range spec.Commands {
		if !slices.Contains(spec.Hidden, strings.Fields(c.Name)[0]) {
			contractVisible = append(contractVisible, c.Name)
		}
	}

	found := compareSets("commands", "varve ", binaryVisible, contractVisible)
	found = append(found, compareSets("commands", "hidden varve ", binaryHidden, spec.Hidden)...)
	checkMismatches(t, found)
}

func TestContractAliasesAndKeptWords(t *testing.T) {
	spec := loadContract(t)
	root := contractTree(io.Discard)

	var aliases []string
	for _, command := range treeCommands(root) {
		if !cobraAdditions["command "+commandName(command)] {
			aliases = append(aliases, command.Aliases...)
		}
	}
	found := compareSets("aliases", "the alias ", aliases, spec.Aliases)

	for _, command := range treeCommands(root) {
		words := append([]string{command.Name()}, command.Aliases...)
		for _, word := range words {
			if slices.Contains(spec.Reserved.Commands, word) {
				found = append(found, "aliases: the kept word "+word+" names varve "+commandName(command))
			}
		}

		command.Flags().VisitAll(func(flag *pflag.Flag) {
			if _, kept := spec.Reserved.ShortFlags[flag.Shorthand]; kept {
				found = append(found, "aliases: "+flagPath(commandName(command), flag.Name)+" takes the kept letter -"+flag.Shorthand)
			}
		})
	}

	checkMismatches(t, found)
}

// flagShape is what a flag's parsing depends on.
type flagShape struct {
	short      string
	value      bool
	repeatable bool
}

func (s flagShape) String() string {
	words := []string{"a switch"}
	if s.value {
		words[0] = "a value"
	}
	if s.short != "" {
		words = append(words, "-"+s.short)
	}
	if s.repeatable {
		words = append(words, "repeatable")
	}

	return strings.Join(words, ", ")
}

func binaryShape(flag *pflag.Flag) flagShape {
	_, repeatable := flag.Value.(pflag.SliceValue)

	return flagShape{short: flag.Shorthand, value: flag.NoOptDefVal == "", repeatable: repeatable}
}

func contractShape(flag clicontract.Flag) flagShape {
	return flagShape{short: flag.Short, value: flag.Value != "", repeatable: flag.Repeatable}
}

// binaryFlags are the flags command parses that dispatch does not refuse:
// its own, and the root's persistent flags it takes (takesGlobal).
func binaryFlags(command *cobra.Command) map[string]flagShape {
	globals := command.Root().PersistentFlags()
	flags := map[string]flagShape{}
	command.Flags().VisitAll(func(flag *pflag.Flag) {
		if globals.Lookup(flag.Name) != nil && !takesGlobal(command, flag.Name) {
			return
		}
		if cobraAdditions["flag "+flagPath(commandName(command), flag.Name)] {
			return
		}
		flags[flag.Name] = binaryShape(flag)
	})

	return flags
}

// contractFlags are the flags cli.yaml gives c: its own, those of its
// flags_from less flags_without, and the globals of its taken_by sets.
func contractFlags(spec *clicontract.Contract, c clicontract.Command) map[string]flagShape {
	flags := map[string]flagShape{}
	for _, flag := range append(spec.CommandFlags(c), spec.Globals(c)...) {
		flags[flag.Name] = contractShape(flag)
	}

	return flags
}

// flagPath is a flag on the command at path, such as `varve ls --all`.
func flagPath(path, name string) string {
	return strings.TrimSpace("varve "+path) + " --" + name
}

func compareFlags(area, command string, binary, contract map[string]flagShape) []string {
	var names []string
	for name := range binary {
		names = append(names, name)
	}
	for name := range contract {
		if _, ok := binary[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	var found []string
	for _, name := range names {
		have, inBinary := binary[name]
		want, inContract := contract[name]
		flag := area + ": " + flagPath(command, name)
		switch {
		case !inContract:
			found = append(found, flag+" is in the binary, not in cli.yaml")
		case !inBinary:
			found = append(found, flag+" is in cli.yaml, not in the binary")
		case have != want:
			found = append(found, flag+" is "+have.String()+" in the binary, "+want.String()+" in cli.yaml")
		}
	}

	return found
}

func TestContractFormats(t *testing.T) {
	spec := loadContract(t)
	binary := make(map[string][]string)
	for _, command := range treeCommands(contractTree(io.Discard)) {
		for _, format := range commandFormats(command) {
			name := commandName(command)
			binary[name] = append(binary[name], string(format))
		}
	}

	for _, command := range spec.Commands {
		if len(command.Formats) == 0 {
			continue
		}
		if got := binary[command.Name]; !slices.Equal(got, command.Formats) {
			t.Errorf("varve %s -o formats = %v, want %v", command.Name, got, command.Formats)
		}
	}
}

func TestContractFlags(t *testing.T) {
	spec := loadContract(t)
	root := contractTree(io.Discard)

	var found []string
	for _, command := range treeCommands(root) {
		if hiddenInTree(command) {
			continue
		}
		path := commandName(command)
		c, ok := spec.Command(path)
		if !ok && command != root {
			continue // TestContractCommands reports it
		}
		found = append(found, compareFlags("flags", path, binaryFlags(command), contractFlags(spec, c))...)
	}

	binaryGlobals := map[string]flagShape{"help": binaryShape(root.Flags().Lookup("help"))}
	root.PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		binaryGlobals[flag.Name] = binaryShape(flag)
	})
	contractGlobals := map[string]flagShape{}
	for _, flag := range spec.GlobalFlags {
		contractGlobals[flag.Name] = contractShape(flag)
	}
	found = append(found, compareFlags("flags", "(global)", binaryGlobals, contractGlobals)...)

	checkMismatches(t, found)
}

// globalValue is a value of the form each value global flag reads.
func globalValue(c clicontract.Command, flag clicontract.Flag) []string {
	switch flag.Name {
	case "endpoint":
		return []string{"--endpoint", "http://127.0.0.1:1"}
	case "output":
		if len(c.Formats) == 0 {
			return []string{"--output", "json"}
		}
		return []string{"--output", c.Formats[0]}
	}
	if flag.Value == "" {
		return []string{"--" + flag.Name}
	}

	return []string{"--" + flag.Name, "x"}
}

// operandValue is a value for a required operand: x, except a shell for
// completion, so the flag's refusal is the line's only mistake.
func operandValue(c clicontract.Command, argument clicontract.Argument) string {
	if c.Name == "completion" && argument.Name == "SHELL" {
		return "bash"
	}

	return "x"
}

// TestContractTakenBy prepares each command with each restricted global
// flag it takes, and requires the flag's refusal as an unknown flag, a
// mistake of the command line (exit 2), on each command outside its
// taken_by sets. Neither runs the command.
func TestContractTakenBy(t *testing.T) {
	spec := loadContract(t)

	for _, c := range spec.Commands {
		if slices.Contains(spec.Hidden, strings.Fields(c.Name)[0]) {
			continue
		}
		args := strings.Fields(c.Name)
		for _, argument := range c.Arguments {
			if !argument.Optional {
				args = append(args, operandValue(c, argument))
			}
		}

		for _, flag := range spec.GlobalFlags {
			if slices.Equal(flag.TakenBy, clicontract.Sets{"all"}) {
				continue
			}
			takes := c.Takes(flag)
			if flag.Name == "no-header" {
				if want := slices.Contains(c.Formats, "tsv"); takes != want {
					t.Errorf("contract: %s takes --no-header = %t, want %t from its formats", c.Name, takes, want)
				}
			}
			line := append(slices.Clone(args), globalValue(c, flag)...)
			err := prepareLine(line)
			if takes {
				if err != nil {
					t.Errorf("varve %s: %v", strings.Join(line, " "), err)
				}
				continue
			}

			var usage *usageError
			switch {
			case errors.As(err, &usage) && usage.sentence == "unknown flag --"+flag.Name:
				// Refused, as cli.yaml says.
			default:
				t.Errorf("varve %s: %q (%T), want unknown flag --%s", strings.Join(line, " "), errorText(err), err, flag.Name)
			}
		}
	}
}

// errorText is err's text, empty for none.
func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

// prepareLine resolves a command line against the tree as dispatch does
// up to running the command: it finds the command, parses its flags,
// validates its operands and required flags, prepares it, and checks the
// target of varve help.
func prepareLine(words []string) error {
	root := contractTree(io.Discard)
	command, rest, err := root.Find(words)
	if err != nil {
		return err
	}
	if command.DisableFlagParsing {
		return nil
	}

	if err := command.ParseFlags(rest); err != nil {
		return err
	}
	if help, _ := command.Flags().GetBool("help"); help {
		return nil
	}
	if version, _ := command.Flags().GetBool("version"); version && command == root {
		return nil
	}

	args := command.Flags().Args()
	if err := command.ValidateArgs(args); err != nil {
		return err
	}
	if err := command.ValidateRequiredFlags(); err != nil {
		return err
	}
	if err := command.ValidateFlagGroups(); err != nil {
		return err
	}

	if err := root.PersistentPreRunE(command, args); err != nil {
		return err
	}

	return checkHelpTarget(root, command, args)
}

// checkHelpTarget refuses the operands of varve help that name no help
// page or topic, as the help command does when it runs. It accepts any
// other command's operands.
func checkHelpTarget(root, command *cobra.Command, args []string) error {
	if command.Parent() != root || command.Name() != "help" {
		return nil
	}

	name := strings.Join(args, " ")
	if _, ok := helpPages[name]; ok || name == "" {
		return nil
	}
	if _, ok := helpTopics[name]; ok {
		return nil
	}

	return fmt.Errorf("%q is not a command or a topic", name)
}

// exampleWords splits a help example into words as sh does for the
// single quotes the examples use, and refuses any other shell syntax.
func exampleWords(line string) ([]string, bool) {
	if strings.ContainsAny(line, "\"\\$`|;&<>*?(){}") {
		return nil, false
	}

	var words []string
	var word strings.Builder
	inWord, quoted := false, false
	for _, r := range line {
		switch {
		case r == '\'':
			quoted = !quoted
			inWord = true
		case r == ' ' && !quoted:
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if quoted {
		return nil, false
	}
	if inWord {
		words = append(words, word.String())
	}

	return words, true
}

func TestContractExamples(t *testing.T) {
	spec := loadContract(t)

	var found []string
	read := 0
	for _, c := range spec.Commands {
		for _, example := range c.Examples {
			read++
			words, ok := exampleWords(example)
			if !ok || len(words) == 0 || words[0] != "varve" {
				found = append(found, "examples: "+c.Name+": "+example+": not a varve command line this test reads")
				continue
			}
			if err := prepareLine(words[1:]); err != nil {
				found = append(found, "examples: "+c.Name+": "+example+": "+err.Error())
			}
		}
	}

	if read == 0 {
		t.Error("examples: cli.yaml gives no command an example")
	}
	checkMismatches(t, found)
}

// completions are the candidates `varve __completeNoDesc ARGS…` prints,
// without its last line, the directive.
func completions(t *testing.T, args ...string) []string {
	t.Helper()

	var stdout bytes.Buffer
	root := contractTree(&stdout)
	root.SetArgs(append([]string{"__completeNoDesc"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], ":") {
		t.Fatalf("__completeNoDesc %q printed no directive: %q", args, stdout.String())
	}

	return lines[:len(lines)-1]
}

func TestContractCompletions(t *testing.T) {
	spec := loadContract(t)

	storage, _ := spec.Command("storage")
	var found []string
	found = append(found, compareSets("completions", "varve storage ", completions(t, "storage", ""), storage.Commands)...)

	status, _ := spec.Command("status")
	var contractNo []string
	for name := range contractFlags(spec, status) {
		if strings.HasPrefix(name, "no") {
			contractNo = append(contractNo, "--"+name)
		}
	}
	found = append(found, compareSets("completions", "varve status ", completions(t, "status", "--no"), contractNo)...)

	checkMismatches(t, found)
}

func TestServerContractFlags(t *testing.T) {
	// These are the command-specific flags in api/v1/cli.yaml. The
	// generated help only embeds rendered text.
	root := New(nil, nil, io.Discard, io.Discard, BuildInfo{}, Runners{})
	for _, test := range []struct {
		command string
		flags   []string
	}{
		{"serve", []string{"allowed-host", "listen", "read-only", "socket"}},
		{"ui", []string{"allowed-host", "base-path", "insecure-no-auth", "listen", "no-open", "read-only", "site"}},
	} {
		t.Run(test.command, func(t *testing.T) {
			command, _, err := root.Find([]string{test.command})
			if err != nil {
				t.Fatal(err)
			}
			var flags []string
			command.LocalNonPersistentFlags().VisitAll(func(flag *pflag.Flag) {
				flags = append(flags, flag.Name)
			})
			if !slices.Equal(flags, test.flags) {
				t.Errorf("local flags = %v, want %v", flags, test.flags)
			}
		})
	}
}
