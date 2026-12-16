// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"io"

	"github.com/spf13/cobra"
	"github.com/varveio/varve/internal/loopback"
	"github.com/varveio/varve/internal/ui"
)

func (a *app) newUICommand(run func(context.Context, io.Writer, ui.Options, bool) error) *cobra.Command {
	var uiOptions ui.Options
	var siteFile string
	command := &cobra.Command{
		Use:   "ui",
		Short: "Open the record in a browser",
		Args:  operands(nil, 0, false),
		RunE: func(command *cobra.Command, _ []string) error {
			// An empty value means "use the default" internally, so a supplied empty
			// --listen is rejected rather than silently taking the default and its fallback.
			if command.Flags().Changed("listen") && uiOptions.ListenAddress == "" {
				return mistake("UI listen address must be host:port")
			}
			// The site file is read here, before a record is opened or a port
			// is bound: a file the server refuses starts nothing.
			if !command.Flags().Changed("site") {
				siteFile = a.env.get("VARVE_SITE")
			} else if siteFile == "" {
				return mistake("--site needs FILE")
			}
			if siteFile != "" {
				site, err := ui.LoadSite(siteFile)
				if err != nil {
					return mistake(err.Error())
				}
				uiOptions.Site = site
			}
			if err := uiOptions.Validate(); err != nil {
				return mistake(err.Error())
			}
			// Resolve localhost once, before any record is opened, so the
			// listener binds the numeric address that was checked.
			resolved, err := uiOptions.Resolve(command.Context())
			if errors.Is(err, loopback.ErrNotThisMachine) {
				return mistake(err.Error())
			}
			if err != nil {
				return a.reportRunnerFailure(command, err)
			}

			if a.endpointValue(command) != "" {
				if resolved.ReadOnly {
					return mistake("--read-only serves the local record and cannot be used with a server endpoint")
				}
				return a.runRemoteUI(command, resolved)
			}
			if err := run(command.Context(), command.ErrOrStderr(), resolved, a.flags.verbose); err != nil {
				return a.reportRunnerFailure(command, err)
			}
			return nil
		},
	}
	addSet(command, setUI)
	command.Flags().StringVar(&uiOptions.ListenAddress, "listen", "", "UI listen address (host:port; port 0 selects a free port) (default 127.0.0.1:7400, or a free loopback port when it is taken)")
	command.Flags().StringArrayVar(&uiOptions.AllowedHosts, "allowed-host", nil, "extra HOST[:PORT] the UI answers for (repeatable)")
	command.Flags().StringVar(&uiOptions.BasePath, "base-path", "", "serve the UI under this /PREFIX, for a proxy that passes the path through")
	command.Flags().BoolVar(&uiOptions.NoOpen, "no-open", false, "print the launch URL without opening a browser")
	command.Flags().BoolVar(&uiOptions.ReadOnly, "read-only", false, "serve the local record read-only")
	stringFlag(command, &siteFile, "site", "", "FILE", "read the notice, the footer, the page title and description, and the read-only presentation from this JSON file")
	command.Flags().BoolVar(&uiOptions.NoAuth, "insecure-no-auth", false, "disable UI launch and session authentication")

	return command
}
