// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package clicontract reads the command line's contract, api/v1/cli.yaml,
// and resolves what each command takes: its own flags with those of
// flags_from less flags_without, and the global flags whose taken_by sets
// hold it. helpgen renders help from it, and the cli package's parity test
// compares the binary's command tree with it.
package clicontract

import (
	"fmt"
	"os"
	"slices"
	"sort"

	"go.yaml.in/yaml/v3"
)

// Contract is the part of cli.yaml that names commands, flags and words.
type Contract struct {
	Description   string            `yaml:"description"`
	GlobalFlags   []Flag            `yaml:"global_flags"`
	Commands      []Command         `yaml:"commands"`
	Hidden        []string          `yaml:"hidden"`
	Reserved      Reserved          `yaml:"reserved"`
	Aliases       []string          `yaml:"aliases"`
	Groups        []Group           `yaml:"groups"`
	StartHere     []StartLine       `yaml:"start_here"`
	RootHelp      string            `yaml:"root_help"`
	Topics        map[string]string `yaml:"topics"`
	Vocabulary    map[string]Word   `yaml:"vocabulary"`
	Environment   []Variable        `yaml:"environment"`
	ExitCodes     []ExitCode        `yaml:"exit_codes"`
	OutputFormats []OutputFormat    `yaml:"output_formats"`
	Errors        []Error           `yaml:"errors"`

	// TopicNames are the keys of Topics in the order the contract writes
	// them.
	TopicNames []string `yaml:"-"`

	byName map[string]Command
}

// Flag is a flag of a command or a global flag. A flag with no Value is a
// switch.
type Flag struct {
	Name         string `yaml:"name"`
	Short        string `yaml:"short"`
	Value        string `yaml:"value"`
	Help         string `yaml:"help"`
	Sends        string `yaml:"sends"`
	Repeatable   bool   `yaml:"repeatable"`
	Required     bool   `yaml:"required"`
	Experimental bool   `yaml:"experimental"`
	TakenBy      Sets   `yaml:"taken_by"`

	// Env is the variable the flag wins over, For the form of operand it
	// belongs to, and Needs the flag it is given with.
	Env   string `yaml:"env"`
	For   string `yaml:"for"`
	Needs string `yaml:"needs"`

	// OneOf are the values the flag takes, when they are a closed list.
	OneOf []string `yaml:"one_of"`

	// RequiresCapabilities are the names of Record.features a server
	// lists when it has what the flag reaches.
	RequiresCapabilities []string `yaml:"requires_capabilities"`
}

// Sets are the sets of commands a global flag is taken by: `all`, or a
// list of `operation`, `prints`, `list`, `row` and `ui` (cli.yaml, `sets`).
type Sets []string

// UnmarshalYAML reads the scalar `all` as the one set all, and a sequence
// as its sets.
func (s *Sets) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*s = Sets{node.Value}

		return nil
	}

	var sets []string
	if err := node.Decode(&sets); err != nil {
		return err
	}
	*s = sets

	return nil
}

// Argument is an operand of a command.
type Argument struct {
	Name       string `yaml:"name"`
	Optional   bool   `yaml:"optional"`
	Repeatable bool   `yaml:"repeatable"`
	Help       string `yaml:"help"`
	Sends      string `yaml:"sends"`
}

// Command is a command by its path after varve, such as `storage add`.
// Commands are the names of a group's children. A top-level command is
// listed on the root page under its Group unless it is Unlisted.
type Command struct {
	Name         string     `yaml:"name"`
	Group        string     `yaml:"group"`
	Unlisted     bool       `yaml:"unlisted"`
	Summary      string     `yaml:"summary"`
	Description  string     `yaml:"description"`
	Usage        string     `yaml:"usage"`
	UsageAlso    []string   `yaml:"usage_also"`
	Operation    string     `yaml:"operation"`
	Formats      []string   `yaml:"formats"`
	Commands     []string   `yaml:"commands"`
	Examples     []string   `yaml:"examples"`
	Flags        []Flag     `yaml:"flags"`
	FlagsFrom    string     `yaml:"flags_from"`
	FlagsWithout []string   `yaml:"flags_without"`
	Arguments    []Argument `yaml:"arguments"`

	// DescriptionWindows, when set, is the description help prints on
	// Windows in place of Description.
	DescriptionWindows string `yaml:"description_windows"`

	// OperationWhen says which operation each form of the command calls.
	OperationWhen []string `yaml:"operation_when"`

	// Excludes are the pairs of flags that cannot be given together, and
	// NeedsOneOf the flags of which at least one must be: a list of names,
	// or a sentence such as `any flag of its own`.
	Excludes   [][]string `yaml:"excludes"`
	NeedsOneOf yaml.Node  `yaml:"needs_one_of"`

	// Lines, Prints and Columns say what the command prints, and
	// ExitOneWhen when it exits 1 although its operation answered.
	Lines       []string  `yaml:"lines"`
	Prints      []string  `yaml:"prints"`
	Columns     yaml.Node `yaml:"columns"`
	ExitOneWhen string    `yaml:"exit_1_when"`

	// RequiresCapabilities are the names of Record.features a server
	// lists when it has what the command reaches.
	RequiresCapabilities []string `yaml:"requires_capabilities"`
}

// Group is a title of the root page, which top-level commands are listed
// under by its ID.
type Group struct {
	ID    string `yaml:"id"`
	Title string `yaml:"title"`
}

// StartLine is a line of the root page's "Start here": an example and its
// Help, or the summary of the command SummaryOf names.
type StartLine struct {
	Example   string `yaml:"example"`
	Help      string `yaml:"help"`
	SummaryOf string `yaml:"summary_of"`
}

// Word is an entry of the vocabulary the topics define: the Term a topic
// shows and the one Sentence that defines it.
type Word struct {
	Term     string `yaml:"term"`
	Sentence string `yaml:"sentence"`
}

// Variable is a variable of the environment the binary reads. One with a
// Help is a row of the environment topic. Reads is what the reference says
// after it, and Flag the global flag that wins over it.
type Variable struct {
	Name         string `yaml:"name"`
	Help         string `yaml:"help"`
	Reads        string `yaml:"reads"`
	Flag         string `yaml:"flag"`
	Experimental bool   `yaml:"experimental"`
}

// ExitCode is a row of the closed table of exit codes. Help is its row in
// the output topic, and Detail what the reference says after it.
type ExitCode struct {
	Code   int    `yaml:"code"`
	Help   string `yaml:"help"`
	Detail string `yaml:"detail"`
}

// OutputFormat is a value of -o. Help is its row in the output topic, and
// Detail what the reference says after it.
type OutputFormat struct {
	Name   string `yaml:"name"`
	Help   string `yaml:"help"`
	Detail string `yaml:"detail"`
}

// Error is how the command line prints an error code: the sentence after
// `error: ` and the steps under it.
type Error struct {
	Code                 string   `yaml:"code"`
	Sentence             string   `yaml:"sentence"`
	Message              string   `yaml:"message"`
	Steps                []string `yaml:"steps"`
	MadeByTheCommandLine string   `yaml:"made_by_the_command_line"`
}

// DataWord is a row of the words for data: words that are a mistake of the
// command line with this sentence and step.
type DataWord struct {
	Words    []string `yaml:"words"`
	Sentence string   `yaml:"sentence"`
	Step     string   `yaml:"step"`
}

// Reserved are the words and letters kept for later: no command is named
// by one of Commands, and no flag has a letter of ShortFlags or the long
// name it is kept for.
type Reserved struct {
	Commands   []string          `yaml:"commands"`
	ShortFlags map[string]string `yaml:"short_flags"`
	DataWords  []DataWord        `yaml:"data_words"`
}

// Load reads the contract at path. TopicNames come from the keys of the
// topics mapping, through an alias, and must name each topic once.
func Load(path string) (*Contract, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var spec Contract
	if err := yaml.Unmarshal(data, &spec); err != nil {
		return nil, err
	}

	var order struct {
		Topics yaml.Node `yaml:"topics"`
	}
	if err := yaml.Unmarshal(data, &order); err != nil {
		return nil, err
	}

	topics := &order.Topics
	if topics.Kind == yaml.AliasNode {
		topics = topics.Alias
	}
	for i := 0; i < len(topics.Content); i += 2 {
		name := topics.Content[i].Value
		if _, ok := spec.Topics[name]; !ok {
			return nil, fmt.Errorf("topics: key %q is not a topic", name)
		}
		spec.TopicNames = append(spec.TopicNames, name)
	}
	if len(spec.TopicNames) != len(spec.Topics) {
		return nil, fmt.Errorf("topics: have the order of %d of %d topics", len(spec.TopicNames), len(spec.Topics))
	}

	spec.byName = map[string]Command{}
	for _, c := range spec.Commands {
		spec.byName[c.Name] = c
	}

	return &spec, nil
}

// Command is the command at name, its path after varve.
func (spec *Contract) Command(name string) (Command, bool) {
	c, ok := spec.byName[name]

	return c, ok
}

// CommandFlags are c's own flags and those of its flags_from less its
// flags_without, by name.
func (spec *Contract) CommandFlags(c Command) []Flag {
	flags := slices.Clone(c.Flags)
	if c.FlagsFrom != "" {
		for _, f := range spec.byName[c.FlagsFrom].Flags {
			if !slices.Contains(c.FlagsWithout, f.Name) {
				flags = append(flags, f)
			}
		}
	}
	sort.SliceStable(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })

	return flags
}

// Globals are the global flags c takes, by name.
func (spec *Contract) Globals(c Command) []Flag {
	var flags []Flag
	for _, f := range spec.GlobalFlags {
		if c.Takes(f) {
			flags = append(flags, f)
		}
	}
	sort.SliceStable(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })

	return flags
}

// Takes reports whether c takes the global flag f, by its taken_by sets.
// The zero Command is the root, which takes only the flags of all.
func (c Command) Takes(f Flag) bool {
	for _, set := range f.TakenBy {
		switch set {
		case "all":
			return true
		case "operation":
			if c.Operation != "" && c.Operation != "-" {
				return true
			}
		case "prints":
			if len(c.Formats) > 0 {
				return true
			}
		case "list":
			if slices.Contains(c.Formats, "wide") {
				return true
			}
		case "tsv":
			if slices.Contains(c.Formats, "tsv") {
				return true
			}
		case "ui":
			if c.Name == "ui" {
				return true
			}
		}
	}

	return false
}
