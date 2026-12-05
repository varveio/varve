// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command varve is the Varve CLI.
//
// du for S3, GCS, Azure, and local disks, with prefix costs and tag rollups. Read-only, one Go binary.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/spf13/cobra"
	swath "github.com/varveio/swath/command"
	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/loopback"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/swathlist"
	browserui "github.com/varveio/varve/internal/ui"
)

var (
	version   = "0.1.0-dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func main() {
	if swathlist.IsChild(os.Args[1:]) {
		os.Exit(swathlist.RunChild(os.Stdin, os.Stdout, os.Stderr))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	status := cli.Run(ctx, newRoot(os.Stdout, os.Stderr, stop), os.Args[1:])
	stop()
	os.Exit(status)
}

func newRoot(stdout, stderr io.Writer, stop context.CancelFunc) *cobra.Command {
	build := cli.BuildInfo(releaseStamp())
	runners := cli.Runners{Serve: serve, UI: runUI, Swath: swathRunner(stop)}
	return cli.New(readLocal, connectLocal, stdout, stderr, build, runners)
}

func releaseStamp() server.BuildStamp {
	return server.BuildStamp{Version: version, Commit: commit, Date: buildDate}
}

// swathRunner runs the built-in swath command line for a person (varve
// swath ARGS…, hidden) and ends the process as the swath binary does. swath
// owns the process's signals from here: varve's notify registration is
// released first (stopVarveSignals) and Main gets a background context, so
// a signal stops the run through swath's own handler, which records the
// outcome and then dies by that signal. An inventory's listing never runs
// through it: it runs in a listing child (swathlist.RunChild).
func swathRunner(stopVarveSignals context.CancelFunc) func([]string, io.Writer, io.Writer) {
	return func(args []string, stdout, stderr io.Writer) {
		stopVarveSignals()
		swath.Exit(swath.Main(context.Background(), "varve", args, stdout, stderr))
	}
}

func runUI(ctx context.Context, stderr io.Writer, options browserui.Options, verbose bool) error {
	home, err := service.ResolveHome()
	if err != nil {
		return err
	}
	record, err := service.OpenStampedServer(ctx, home, releaseStamp(), nil)
	if err != nil {
		return err
	}

	if verbose {
		fmt.Fprintf(stderr, "varve: local database %s\n", cli.PrintablePath(home.DatabasePath()))
	}

	runErr := record.Run(ctx, func(ctx context.Context, api http.Handler) error {
		return browserui.Run(ctx, api, stderr, options)
	})
	return errors.Join(runErr, record.Close())
}

// serve runs the owner-only socket and, with --listen, the loopback TCP
// listener over one opened record, both serving the v1 handler. The
// listen address is validated before the record is opened and before either
// listener is bound.
func serve(ctx context.Context, options cli.ServeOptions) error {
	socketPath := options.Socket
	if socketPath == "" {
		socketPath = service.SocketPath()
	}

	var listenConfig *loopback.Config
	if options.Listen != "" {
		config, err := loopback.NewConfig(ctx, options.Listen, options.Authorities)
		if err != nil {
			return &cli.UsageError{Err: err}
		}
		listenConfig = &config
	}

	home, err := service.ResolveHome()
	if err != nil {
		return newLocalStartupError("resolve local database", err)
	}
	record, err := service.OpenStampedServer(ctx, home, releaseStamp(), options.Logger)
	if err != nil {
		return newLocalStartupError("open local database", err)
	}

	serveErr := runBoundListeners(ctx, record, home, socketPath, listenConfig, options.Stderr)
	closeErr := record.Close()
	if serveErr != nil {
		return serveErr
	}

	if closeErr != nil {
		return apierr.Wrap(apierr.CodeUnavailable, "settle inventory listings", nil, closeErr)
	}

	return nil
}

// socketOpener is the local server's listener capability.
type socketOpener interface {
	OpenSocket(string) (serve func(context.Context) error, close func(), err error)
}

func runBoundListeners(ctx context.Context, record *service.Server, home service.Home, socketPath string, config *loopback.Config, stderr io.Writer) error {
	opener, ok := any(record).(socketOpener)
	if !ok {
		return socketError(socketPath, service.Serve(ctx, socketPath, record.Handler()))
	}
	serveSocket, closeSocket, err := opener.OpenSocket(socketPath)
	if err != nil {
		return socketError(socketPath, err)
	}
	defer closeSocket()

	var listener *loopback.Listener
	if config != nil {
		listener, err = config.Listen(string(home))
		if err != nil {
			return newLocalStartupError("listen on loopback", err)
		}
	}

	fmt.Fprintf(stderr, "varve: listening on %s\n", cli.PrintablePath(socketPath))
	if listener != nil {
		fmt.Fprintf(stderr, "varve: listening on http://%s; token in %s\n", listener.Address(), cli.PrintablePath(listener.TokenPath()))
	}
	return record.Run(ctx, func(ctx context.Context, api http.Handler) error {
		runSocket := func(ctx context.Context) error {
			return socketError(socketPath, serveSocket(ctx))
		}
		return serveListeners(ctx, runSocket, listener, api)
	})
}

// serveListeners serves api on the socket and, when it is not nil, the TCP
// listener until ctx ends or either fails; a failure of one stops the other.
func serveListeners(ctx context.Context, serveSocket func(context.Context) error, listener *loopback.Listener, api http.Handler) error {
	if listener == nil {
		return serveSocket(ctx)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	socketDone := make(chan error, 1)
	listenerDone := make(chan error, 1)
	go func() {
		socketDone <- serveSocket(ctx)
	}()
	go func() {
		listenerDone <- listener.Serve(ctx, api)
	}()

	var socketErr, listenerErr error
	select {
	case socketErr = <-socketDone:
		cancel()
		listenerErr = <-listenerDone
	case listenerErr = <-listenerDone:
		cancel()
		socketErr = <-socketDone
	}
	if listenerErr != nil {
		listenerErr = serviceError("serve loopback listener", map[string]any{"address": listener.Address().String()}, listenerErr)
	}

	return errors.Join(socketErr, listenerErr)
}

func socketError(socketPath string, err error) error {
	if err == nil {
		return nil
	}

	return serviceError("serve local API", map[string]any{"socket": socketPath}, err)
}

// serviceError keeps the portable code and details and shows the cause, such
// as a socket path the system cannot bind, after the message.
func serviceError(message string, details map[string]any, cause error) error {
	portable := apierr.Wrap(apierr.CodeUnavailable, message, details, cause)

	return fmt.Errorf("%w: %s", portable, strconv.QuoteToGraphic(cause.Error()))
}

func newLocalStartupError(message string, cause error) error {
	portable := apierr.Wrap(apierr.CodeUnavailable, message, nil, cause)

	return fmt.Errorf("%w: %s", portable, strconv.QuoteToGraphic(cause.Error()))
}
