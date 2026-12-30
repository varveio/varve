// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command varve exposes the local open-source Varve CLI.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"sync"
	"syscall"

	"github.com/spf13/cobra"
	swath "github.com/varveio/swath/command"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/buildinfo"
	"github.com/varveio/varve/internal/cli"
	"github.com/varveio/varve/internal/listingread"
	"github.com/varveio/varve/internal/loopback"
	"github.com/varveio/varve/internal/server"
	"github.com/varveio/varve/internal/service"
	"github.com/varveio/varve/internal/storage"
	"github.com/varveio/varve/internal/swathlist"
	browserui "github.com/varveio/varve/internal/ui"
)

var (
	version   = "0.4.0-dev"
	commit    = "unknown"
	buildDate = "unknown"
)

func main() {
	os.Exit(runMain(os.Args[1:], service.Options{}))
}

func runMain(args []string, options service.Options) int {
	if swathlist.IsChild(args) {
		return swathlist.RunChild(os.Stdin, os.Stdout, os.Stderr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	status := cli.Run(ctx, newRootWith(os.Stdout, os.Stderr, stop, options), args)
	stop()
	return status
}

func newRoot(stdout, stderr io.Writer, stop context.CancelFunc) *cobra.Command {
	return newRootWith(stdout, stderr, stop, service.Options{})
}

func newRootWith(stdout, stderr io.Writer, stop context.CancelFunc, options service.Options) *cobra.Command {
	build := cli.BuildInfo(releaseStamp())
	runners := cli.Runners{
		Serve: func(ctx context.Context, serveOpts cli.ServeOptions) error {
			return serveWith(ctx, serveOpts, options)
		},
		UI: func(ctx context.Context, stderr io.Writer, uiOpts browserui.Options, verbose bool) error {
			return runUIWith(ctx, stderr, uiOpts, verbose, options)
		},
		Swath:       swathRunner(stop),
		OpenBucket:  listingread.OpenLiveBucket,
		CheckBucket: listingread.CheckLiveBucket,
		ArmPatch:    listingread.ArmPatch,
	}
	return cli.NewWith(readLocalWith(options), connectLocalWith(options), stdout, stderr, build, runners, cli.Options{MountLocator: options.MountLocator})
}

func releaseStamp() server.BuildStamp {
	return server.BuildStamp{Version: version, Commit: commit, Date: buildDate}
}

// settledStamp is releaseStamp with what it leaves unknown filled from
// the executable's build (buildinfo.Stamp.Settled), read once: the build a
// server built here reports.
var settledStamp = sync.OnceValue(func() server.BuildStamp {
	info, _ := debug.ReadBuildInfo()
	return server.BuildStamp(buildinfo.Stamp(releaseStamp()).Settled(info))
})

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

func runUIWith(ctx context.Context, stderr io.Writer, options browserui.Options, verbose bool, serviceOptions service.Options) error {
	home, err := service.ResolveHome()
	if err != nil {
		return err
	}
	var logger *slog.Logger
	if verbose {
		logger = slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	// Bind before the record is opened, so that a start refused for its
	// address leaves the record as it was.
	listener, err := browserui.Listen(ctx, stderr, options)
	if err != nil {
		return err
	}
	record, err := openServerWith(ctx, home, options.ReadOnly, logger, serviceOptions)
	if err != nil {
		_ = listener.Close()
		return err
	}
	record.ServeOwner()
	if from, to, ok := record.Upgraded(); ok {
		fmt.Fprintf(stderr, "varve: %s\n", upgradedSentence(from, to))
	}

	if verbose {
		fmt.Fprintf(stderr, "varve: local database %s\n", cli.PrintablePath(home.DatabasePath()))
	}

	runErr := record.Run(ctx, listener.Run)
	return errors.Join(runErr, record.Close())
}

// openServerWith opens the record of home for a long-running server, read-only
// when readOnly is set.
func openServerWith(ctx context.Context, home service.Home, readOnly bool, logger *slog.Logger, options service.Options) (*service.Server, error) {
	if readOnly {
		return service.OpenReadOnlyServer(ctx, home, settledStamp(), logger)
	}
	return service.OpenStampedServerWith(ctx, home, settledStamp(), logger, options)
}

// serve runs the owner-only socket and, with --listen, the loopback TCP
// listener over one opened record, both serving the v1 handler. The listen
// address is validated before anything else. A server that can write binds
// both listeners before it opens the record, so that a start refused for
// either leaves the record as it was. A read-only server, which changes no
// record, opens it first, so that a start refused for the record creates
// nothing, not even the socket's folder.
func serve(ctx context.Context, options cli.ServeOptions) error {
	return serveWith(ctx, options, service.Options{})
}

func serveWith(ctx context.Context, options cli.ServeOptions, serviceOptions service.Options) error {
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
	var record *service.Server
	if options.ReadOnly {
		record, err = openServerWith(ctx, home, true, options.Logger, serviceOptions)
		if err != nil {
			return newLocalStartupError("open local database", err)
		}
	}
	serveSocket, closeSocket, bound, err := bindServeListeners(socketPath, listenConfig)
	if err != nil {
		if record != nil {
			_ = record.Close()
		}
		return err
	}
	defer closeSocket()
	if record == nil {
		record, err = openServerWith(ctx, home, false, options.Logger, serviceOptions)
		if err != nil {
			if bound != nil {
				_ = bound.Close()
			}
			return newLocalStartupError("open local database", err)
		}
	}
	record.ServeClients(storage.BucketReader(options.DefaultBucketReader), options.AllowImportFrom)
	if from, to, ok := record.Upgraded(); ok {
		fmt.Fprintf(options.Stderr, "varve: %s\n", upgradedSentence(from, to))
	}

	// The socket goes before the record is closed, which can wait for
	// listings to settle, so that a server started meanwhile finds no stale
	// socket in its place.
	serveErr := runBoundListeners(ctx, record, home, options.ReadOnly, socketPath, serveSocket, bound, options.Stderr)
	closeSocket()
	closeErr := record.Close()
	if serveErr != nil {
		return serveErr
	}

	if closeErr != nil {
		return apierr.Wrap(apierr.CodeUnavailable, "settle inventory listings", nil, closeErr)
	}

	return nil
}

// bindServeListeners binds the socket and, when config is not nil, the TCP
// address. On success the caller closes the socket and, unless it is given
// a token, the address. A socket whose path no client can connect to is
// refused when it is the server's only address.
func bindServeListeners(socketPath string, config *loopback.Config) (serveSocket func(context.Context, http.Handler) error, closeSocket func(), bound *loopback.Bound, err error) {
	if config == nil {
		if err := service.CheckSocketPath(socketPath); err != nil {
			return nil, nil, nil, openSocketError(socketPath, err)
		}
	}
	serveSocket, closeSocket, err = service.OpenSocket(socketPath)
	if err != nil {
		return nil, nil, nil, openSocketError(socketPath, err)
	}
	if config != nil {
		bound, err = config.Bind()
		if err != nil {
			closeSocket()
			return nil, nil, nil, newLocalStartupError("listen on loopback", err)
		}
	}

	return serveSocket, closeSocket, bound, nil
}

// readOnlyTokenFolder is where a read-only server's TCP listener keeps its
// token: beside the Unix socket, in the folder that binding the socket
// checked is this account's alone. A named pipe has no folder, so on
// Windows it is the system's temporary folder (empty).
func readOnlyTokenFolder(socketPath string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return filepath.Dir(socketPath)
}

// runBoundListeners gives the bound TCP address, when bound is not nil,
// its token, and serves record on the socket and on it. The TCP listener of
// a read-only server has a token of its own, kept outside home and removed
// when it stops (loopback.Bound.ListenWithNewToken), so it never writes in
// home nor accepts the token of a server that writes. The token of any
// other is kept in home, which a new record's server has only once the
// record is open.
func runBoundListeners(ctx context.Context, record *service.Server, home service.Home, readOnly bool, socketPath string, serveSocket func(context.Context, http.Handler) error, bound *loopback.Bound, stderr io.Writer) (err error) {
	var listener *loopback.Listener
	switch {
	case bound != nil && readOnly:
		listener, err = bound.ListenWithNewToken(readOnlyTokenFolder(socketPath))
	case bound != nil:
		listener, err = bound.Listen(string(home))
	}
	if err != nil {
		return newLocalStartupError("listen on loopback", err)
	}
	if listener != nil && readOnly {
		defer func() {
			if removeErr := listener.RemoveTokenFile(); removeErr != nil {
				err = errors.Join(err, newLocalStartupError("stop loopback listener", removeErr))
			}
		}()
	}

	fmt.Fprintf(stderr, "varve: listening on %s\n", cli.PrintablePath(socketPath))
	if listener != nil {
		fmt.Fprintf(stderr, "varve: listening on http://%s; token in %s\n", listener.Address(), cli.PrintablePath(listener.TokenPath()))
	}
	return record.Run(ctx, func(ctx context.Context, api http.Handler) error {
		runSocket := func(ctx context.Context) error {
			return socketError(socketPath, serveSocket(ctx, api))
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

// openSocketError reports a socket that could not be bound. A folder that
// is not this account's alone and a path too long to bind are
// refusals that say what to do.
func openSocketError(socketPath string, err error) error {
	var folder *service.SocketFolderError
	if errors.As(err, &folder) {
		return socketFolderRefusal(folder)
	}

	var long *service.SocketPathTooLongError
	if errors.As(err, &long) {
		if long.NameLimit > 0 {
			name := filepath.Base(long.Path)
			return &cli.StartRefusal{
				Sentence: fmt.Sprintf("socket name %s is %d bytes, longer than the %d this system can bind in %s", name, len(name), long.NameLimit, filepath.Dir(long.Path)),
				Steps:    []cli.StartStep{{Label: "to use a shorter name", Text: fmt.Sprintf("give --socket a path whose name is at most %d bytes", long.NameLimit)}},
			}
		}

		return &cli.StartRefusal{
			Sentence: fmt.Sprintf("socket path %s is %d bytes, longer than the %d a Unix socket path can be on this system", long.Path, len(long.Path), long.Limit),
			Steps:    []cli.StartStep{{Label: "to use a shorter path", Text: fmt.Sprintf("give --socket a path of at most %d bytes", long.Limit)}},
		}
	}

	return socketError(socketPath, err)
}

// socketFolderRefusal says what is wrong with a socket folder and how to
// serve anyway: in another folder of the user's own, or, for a folder that
// is not the default socket's, by leaving out --socket.
func socketFolderRefusal(folder *service.SocketFolderError) *cli.StartRefusal {
	refusal := &cli.StartRefusal{}
	switch {
	case folder.Link == folder.Folder:
		refusal.Sentence = fmt.Sprintf("socket folder %s is a symbolic link; varve serve needs a folder of your own, not a link", folder.Folder)
	case folder.Link != "":
		refusal.Sentence = fmt.Sprintf("socket folder %s is inside %s, which is a symbolic link; varve serve needs a folder whose parent is not a link", folder.Folder, folder.Link)
	case folder.OpenToOthers():
		refusal.Sentence = fmt.Sprintf("socket folder %s can be opened by other accounts; varve serve needs one only you can open", folder.Folder)
		refusal.Steps = append(refusal.Steps, cli.StartStep{Label: "to close it to others", Command: []string{"chmod 700", folder.Folder}})
	default:
		refusal.Sentence = fmt.Sprintf("socket folder %s is not a folder of your own; varve serve needs one only you can open", folder.Folder)
	}
	if !folder.OpenToOthers() {
		refusal.Steps = append(refusal.Steps, cli.StartStep{Label: "to use another folder", Text: "give --socket a path in a folder of your own that only you can open"})
	}
	if filepath.Clean(folder.Folder) != filepath.Dir(service.SocketPath()) {
		refusal.Steps = append(refusal.Steps, cli.StartStep{Label: "to use the default socket", Text: "leave out --socket"})
	}

	return refusal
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

// newLocalStartupError reports a server that could not start. A refusal
// that is already Varve's own sentence, such as a read-only server's of a
// home with no record, is reported as it is, as varve ui reports it; any
// other cause follows message, quoted.
func newLocalStartupError(message string, cause error) error {
	var refusal *apierr.Error
	if errors.As(cause, &refusal) {
		return cause
	}
	portable := apierr.Wrap(apierr.CodeUnavailable, message, nil, cause)

	return fmt.Errorf("%w: %s", portable, strconv.QuoteToGraphic(cause.Error()))
}
