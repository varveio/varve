// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

//go:generate go run ./helpgen ../../api/v1/cli.yaml help.gen.go
//go:generate go run ./helpgen -vocabulary ../../api/v1/cli.yaml ../../ui/src/api/vocabulary.gen.ts
//go:generate go run ./helpgen -option-flags ../../api/v1/cli.yaml ../../ui/src/api/optionFlags.gen.ts
//go:generate go run ./helpgen -reference ../../api/v1/cli.yaml ../../api/v1/openapi.yaml ../../docs/reference

// The help pages are made from api/v1/cli.yaml by helpgen (help.gen.go):
// helpPages by command path, helpPagesWindows for the commands whose page
// differs on Windows, helpTopics by name, and rootHelp. Help reads no
// record, contacts no server and does not depend on the terminal or the
// environment.

// installHelp makes --help, -h, a group alone and varve help print the
// contract's pages. Cobra's help callback returns nothing, so Run wraps it
// and carries writeHelp's error to the exit status.
func installHelp(h host, root *cobra.Command) {
	root.SetHelpFunc(func(command *cobra.Command, _ []string) {
		_ = writeHelp(h, command)
	})
	root.SetHelpCommand(newHelpCommand(h))
}

// writeHelp writes the page of command to its output.
func writeHelp(h host, command *cobra.Command) error {
	_, err := fmt.Fprint(command.OutOrStdout(), helpPage(h, commandName(command)))
	return err
}

// helpPage is the page of a command by its path after varve, the root's
// for none.
func helpPage(h host, name string) string {
	if name == "" {
		return rootHelp
	}
	if page, ok := commandHelp(h, name); ok {
		return page
	}

	return rootHelp
}

// commandHelp is the page of the command at name on h's platform.
func commandHelp(h host, name string) (string, bool) {
	if page, ok := helpPagesWindows[name]; ok && h.windows {
		return page, true
	}
	page, ok := helpPages[name]
	return page, ok
}

// refuseEarly reports whether an operand help or completion refuses is
// refused as Cobra checks its arguments, before the pre-run refuses a
// global flag: only when -o json is given and the word prints redacted,
// so the JSON error names the word without what it hides. Any other
// refusal follows the pre-run's, as for every command.
func refuseEarly(command *cobra.Command, word string) bool {
	output := command.Flags().Lookup("output")
	if output == nil || !output.Changed || output.Value.String() != string(formatJSON) {
		return false
	}

	return displayWord(word) != word
}

func newHelpCommand(h host) *cobra.Command {
	return &cobra.Command{
		Use:   "help [COMMAND...|TOPIC]",
		Short: "Show help for a command or a topic",
		Args: func(command *cobra.Command, args []string) error {
			if _, err := helpOrTopic(h, args); err != nil && refuseEarly(command, lastWord(args)) {
				return err
			}
			return nil
		},
		RunE: func(command *cobra.Command, args []string) error {
			page, err := helpOrTopic(h, args)
			if err != nil {
				return err
			}

			_, err = fmt.Fprint(command.OutOrStdout(), page)
			return err
		},
	}
}

// helpOrTopic is the page help prints for its operands: the root's for
// none, else the command's or the topic's they name. It refuses operands
// that name neither.
func helpOrTopic(h host, args []string) (string, error) {
	name := strings.Join(args, " ")
	if name == "" {
		return rootHelp, nil
	}
	if name == patternsAlias {
		name = patternsCommand
	}
	if page, ok := commandHelp(h, name); ok {
		return page, nil
	}
	if page, ok := helpTopics[name]; ok {
		return page, nil
	}

	return "", &usageError{sentence: fmt.Sprintf("%q is not a command or a topic", displayWord(lastWord(args))), root: true}
}

func lastWord(args []string) string {
	return args[len(args)-1]
}

// completionShells are the shells completion prints a script for.
var completionShells = []string{"bash", "zsh", "fish", "powershell"}

// checkShell refuses a word that is not one of completionShells.
func checkShell(word string) error {
	if !slices.Contains(completionShells, word) {
		return mistakef("%q is not a SHELL", displayWord(word))
	}
	return nil
}

func newCompletionCommand() *cobra.Command {
	var noDescriptions bool
	command := &cobra.Command{
		Use:   "completion SHELL",
		Short: "Print a completion script for a shell",
		Args: func(command *cobra.Command, args []string) error {
			if err := operands([]string{"SHELL"}, 0, false)(command, args); err != nil {
				return err
			}
			if err := checkShell(args[0]); err != nil && refuseEarly(command, args[0]) {
				return err
			}
			return nil
		},
		RunE: func(command *cobra.Command, args []string) error {
			if err := checkShell(args[0]); err != nil {
				return err
			}

			root, out := command.Root(), command.OutOrStdout()
			switch args[0] {
			case "bash":
				return root.GenBashCompletionV2(out, !noDescriptions)
			case "zsh":
				if noDescriptions {
					return root.GenZshCompletionNoDesc(out)
				}
				return root.GenZshCompletion(out)
			case "fish":
				return root.GenFishCompletion(out, !noDescriptions)
			default:
				if noDescriptions {
					return root.GenPowerShellCompletion(out)
				}
				return root.GenPowerShellCompletionWithDesc(out)
			}
		},
	}
	command.Flags().BoolVar(&noDescriptions, "no-descriptions", false, "Print a script whose candidates have no description")

	return command
}
