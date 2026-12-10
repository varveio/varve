// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/varveio/varve/internal/buildinfo"
)

// BuildInfo identifies the executable built by the release target.
type BuildInfo = buildinfo.Stamp

var readBuildInfo = debug.ReadBuildInfo

const developmentVersion = buildinfo.DevelopmentVersion

const homeURL = "https://varve.io"

// versionJSON is version's JSON (api/v1/spec/cli/output-formats.md#json-is-the-wire-shape): it has no
// operation.
type versionJSON struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	BuiltAt string `json:"built_at"`
}

var versionColumns = []column[versionJSON]{
	{
		tsvNames: []string{"version", "commit", "built_at"},
		tsv: func(item versionJSON) []string {
			return []string{tsvValue(item.Version), tsvValue(item.Commit), tsvValue(item.BuiltAt)}
		},
	},
}

func (a *app) newVersionCommand(build BuildInfo) *cobra.Command {
	command := &cobra.Command{
		Use:   "version",
		Short: "Print the version of this varve",
		Args:  operands(nil, 0, false),
		RunE: func(command *cobra.Command, _ []string) error {
			info, _ := readBuildInfo()
			build := build.Settled(info)
			out := command.OutOrStdout()
			item := versionJSON{Version: build.Version, Commit: build.Commit, BuiltAt: build.Date}
			switch a.format {
			case formatJSON:
				return writeValueJSON(out, item)
			case formatTSV:
				return writeOneTSV(a, out, versionColumns, item)
			}

			_, err := fmt.Fprintf(out, "varve %s\ncommit: %s\nbuilt: %s\n%s\n", printable(build.Version), printable(build.Commit), printable(build.Date), homeURL)
			return err
		},
	}
	setFormats(command, oneThingTSVFormats)

	return command
}

// shownVersion is the version varve --version prints: the module version
// Go recorded for an unstamped build, and the stamped one otherwise.
func shownVersion(build BuildInfo) string {
	if info, ok := readBuildInfo(); ok {
		return build.ModuleVersion(info)
	}

	return build.Version
}

// versionLines is what varve --version prints: version's first line,
// then the website.
func versionLines(version string) string {
	return "varve " + printable(version) + "\n" + homeURL + "\n"
}
