// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"io"

	"github.com/spf13/cobra"
)

func newSwathCommand(run func([]string, io.Writer, io.Writer)) *cobra.Command {
	return &cobra.Command{
		Hidden: true,
		Use:    "swath [ARGS...]",
		Short:  "Run the Swath command line built into varve",
		Long: `Run the Swath command line built into varve. Every argument after this
command is Swath's own, varve's flags are not read after it, and varve exits
with Swath's exit code. varve does not separate its own flags placed before
this command: they are passed to Swath with the rest, so this command should
directly follow varve. It opens no record and contacts no endpoint: Swath
reads storage and credentials as its own arguments and environment say.`,
		Example: `  varve swath --help
  varve swath list s3://archive -o /data/swath/archive-run
  varve swath resume /data/swath/archive-run`,
		Args:                  cobra.ArbitraryArgs,
		DisableFlagParsing:    true,
		DisableFlagsInUseLine: true,
		RunE: func(command *cobra.Command, args []string) error {
			run(args, command.OutOrStdout(), command.ErrOrStderr())
			return nil
		},
	}
}
