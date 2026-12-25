// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// reportDataWord handles a word with no command or help page before Cobra
// can interpret its trailing arguments as flags.
func reportDataWord(h host, root *cobra.Command, args []string) bool {
	words := args
	if len(args) > 0 && strings.HasPrefix(args[0], "-") {
		// Inspect only the global flags before the command. ParseAll leaves
		// their values untouched for the ordinary command path.
		flags := pflag.NewFlagSet("", pflag.ContinueOnError)
		flags.Usage = func() {}
		flags.AddFlagSet(root.PersistentFlags())
		flags.SetInterspersed(false)
		if err := flags.ParseAll(args, func(*pflag.Flag, string) error { return nil }); err != nil {
			return false
		}
		words = flags.Args()
	}

	prefix := args[:len(args)-len(words)]
	if len(words) > 1 && words[0] == "help" {
		words = words[1:]
	}
	if len(words) == 0 {
		return false
	}
	word := words[0]
	sentence, hint := dataWordText(word)
	if sentence == "" {
		return false
	}

	if err := root.ParseFlags(prefix); err != nil {
		return false
	}
	asJSON := asksJSON(h.env, root, nil)
	if format, given := findOutputFlag(words[1:]); given && root.Flags().ArgsLenAtDash() < 0 {
		asJSON = format == formatJSON
	}
	a := app{host: h}
	a.writeDiagnostic(root.ErrOrStderr(), "error", asJSON, "NOT_A_DATA_TOOL",
		failureText{sentence: sentence, steps: []step{{text: hint}}}, map[string]any{"word": word}, nil)
	return true
}

func dataWordText(word string) (sentence, hint string) {
	switch word {
	case "mv", "move":
		return "varve does not move data at this time: it keeps a record of where data is",
			"move it with a tool such as aws s3 mv, gsutil mv, rclone or rsync, then point the record at the new place: varve relink SRC DST"
	case "cp", "copy", "sync":
		return "varve does not copy data at this time: it keeps a record of where data is",
			"copy it with a tool such as aws s3 cp, gsutil cp, rclone or rsync, then register the copy: varve register TARGET"
	case "put", "upload":
		return "varve does not upload data at this time: it keeps a record of where data is",
			"upload it with a tool such as aws s3 cp, gsutil cp, rclone or rsync, then register where it is: varve register TARGET"
	case "get", "download":
		return "varve does not download data at this time: it keeps a record of where data is",
			"download it with a tool of your own, such as: aws s3 cp, gsutil cp, rclone or rsync"
	case "cat":
		return "varve does not read file contents: it keeps a record of where data is",
			"read the file with a tool of your own; to see what the record has of a registered path: varve show TARGET"
	case "rm", "delete":
		return "varve has no command that deletes data: it keeps a record of where data is",
			"to take a path out of the record, which deletes nothing in storage: varve unregister TARGET"
	case "add":
		return "varve has no command add: a disk or a bucket is added by storage add, and a path in it by register",
			"to add a disk or a bucket: varve storage add PATH|URI; to register a path in it: varve register TARGET"
	default:
		return "", ""
	}
}
